package suppression_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/suppression"
	"k8s-platform/internal/teststore"
)

func TestDependencySuppressionPersistsOnPostgres(t *testing.T) {
	repository := teststore.Repository(t)
	ctx := context.Background()
	cluster, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "dependency-cluster", Kind: "cluster", KubeconfigPath: "/tmp/dependency-cluster",
	})
	if err != nil {
		t.Fatalf("create cluster: %v", err)
	}
	mysql, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "dependency-order-mysql", Kind: "middleware", Type: "mysql",
		Address: "mysql.middleware", Port: 3306, ClusterID: cluster.ID,
		SecretRef: &store.TargetSecretRef{
			Namespace: "middleware", Name: "mysql-credentials", Keys: []string{"mysql-password"},
		},
	})
	if err != nil {
		t.Fatalf("create middleware: %v", err)
	}
	cluster, err = repository.GetTarget(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("reload cluster: %v", err)
	}
	_, err = repository.UpdateTarget(ctx, cluster.ID, store.TargetInput{
		Name:           cluster.Name,
		Kind:           cluster.Kind,
		Type:           cluster.Type,
		Address:        cluster.Address,
		Port:           cluster.Port,
		SecretRef:      cluster.SecretRef,
		KubeconfigPath: cluster.KubeconfigPath,
		KubeContext:    cluster.KubeContext,
		ClusterID:      cluster.ClusterID,
		PrometheusURL:  cluster.PrometheusURL,
		LokiURL:        cluster.LokiURL,
		Labels:         cluster.Labels,
		Profile: &store.ClusterProfile{
			DependencyEdges: []store.DependencyEdge{{
				Namespace: "business", Workload: "checkout-api",
				UpstreamKind: "middleware", Upstream: mysql.ID,
			}},
		},
	})
	if err != nil {
		t.Fatalf("update cluster profile: %v", err)
	}
	if err := repository.UpdateTargetStatus(ctx, mysql.ID, "degraded", "collector failed", 120, time.Now().UTC()); err != nil {
		t.Fatalf("mark middleware degraded: %v", err)
	}
	incident, signal, err := repository.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "dependency-suppression",
		Kind:        "alert",
		Name:        "HTTPErrorRateHigh",
		Message:     "checkout-api error rate high",
		Severity:    "critical",
		Status:      "firing",
		Namespace:   "business",
		Workload:    "checkout-api",
		TargetID:    cluster.ID,
	}, "dependency-suppression", nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}

	service := suppression.NewService(
		repository,
		repository,
		repository,
		suppression.WithDependencies(repository),
	)
	if err := service.Apply(ctx, incident.ID); err != nil {
		t.Fatalf("apply dependency suppression: %v", err)
	}
	detail, err := repository.GetIncident(ctx, incident.ID)
	if err != nil {
		t.Fatalf("read incident: %v", err)
	}
	if len(detail.Signals) != 1 || detail.Signals[0].ID != signal.ID {
		t.Fatalf("unexpected signals: %+v", detail.Signals)
	}
	suppressed := detail.Signals[0]
	if !suppressed.Suppressed {
		t.Fatalf("downstream signal was not suppressed: %+v", suppressed)
	}
	if suppressed.SuppressedBy == nil || *suppressed.SuppressedBy != mysql.ID {
		t.Fatalf("suppressed_by = %v, want %s", suppressed.SuppressedBy, mysql.ID)
	}
	if !strings.Contains(suppressed.SuppressionReason, "dependency-order-mysql") {
		t.Fatalf("suppression reason = %q", suppressed.SuppressionReason)
	}
}

func TestDependencySuppressionRejectsCrossClusterMiddlewareTarget(t *testing.T) {
	repository := teststore.Repository(t)
	ctx := context.Background()
	clusterA, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "dependency-cluster-a", Kind: "cluster", KubeconfigPath: "/tmp/dependency-cluster-a",
	})
	if err != nil {
		t.Fatalf("create cluster a: %v", err)
	}
	clusterB, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "dependency-cluster-b", Kind: "cluster", KubeconfigPath: "/tmp/dependency-cluster-b",
	})
	if err != nil {
		t.Fatalf("create cluster b: %v", err)
	}
	mysqlB, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "cluster-b-mysql", Kind: "middleware", Type: "mysql",
		Address: "mysql.middleware", Port: 3306, ClusterID: clusterB.ID,
		SecretRef: &store.TargetSecretRef{
			Namespace: "middleware", Name: "mysql-credentials", Keys: []string{"mysql-password"},
		},
	})
	if err != nil {
		t.Fatalf("create cluster b middleware: %v", err)
	}
	_, err = repository.UpdateTarget(ctx, clusterA.ID, store.TargetInput{
		Name: clusterA.Name, Kind: clusterA.Kind, KubeconfigPath: clusterA.KubeconfigPath,
		Profile: &store.ClusterProfile{
			DependencyEdges: []store.DependencyEdge{{
				Namespace: "business", Workload: "checkout-api",
				UpstreamKind: "middleware", Upstream: mysqlB.ID,
			}},
		},
	})
	if err != nil {
		t.Fatalf("update cluster a profile: %v", err)
	}
	if err := repository.UpdateTargetStatus(ctx, mysqlB.ID, "degraded", "collector failed", 120, time.Now().UTC()); err != nil {
		t.Fatalf("mark cluster b middleware degraded: %v", err)
	}
	incident, signal, err := repository.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "cross-cluster-dependency",
		Kind:        "alert",
		Name:        "HTTPErrorRateHigh",
		Message:     "checkout-api error rate high",
		Severity:    "critical",
		Status:      "firing",
		Namespace:   "business",
		Workload:    "checkout-api",
		TargetID:    clusterA.ID,
	}, "cross-cluster-dependency", nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}

	service := suppression.NewService(
		repository,
		repository,
		repository,
		suppression.WithDependencies(repository),
	)
	if err := service.Apply(ctx, incident.ID); err != nil {
		t.Fatalf("apply dependency suppression: %v", err)
	}
	detail, err := repository.GetIncident(ctx, incident.ID)
	if err != nil {
		t.Fatalf("read incident: %v", err)
	}
	if len(detail.Signals) != 1 || detail.Signals[0].ID != signal.ID {
		t.Fatalf("unexpected signals: %+v", detail.Signals)
	}
	if detail.Signals[0].Suppressed {
		t.Fatalf("cross-cluster middleware suppressed cluster a signal: %+v", detail.Signals[0])
	}
}

func TestResolveDependencyPrefersEdgeWithActiveMiddlewareIncident(t *testing.T) {
	repository := teststore.Repository(t)
	ctx := context.Background()
	cluster, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "multi-edge-cluster", Kind: "cluster", KubeconfigPath: "/tmp/multi-edge-cluster",
	})
	if err != nil {
		t.Fatalf("create cluster: %v", err)
	}
	degraded, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "degraded-mysql", Kind: "middleware", Type: "mysql",
		Address: "mysql-a.middleware", Port: 3306, ClusterID: cluster.ID,
		SecretRef: &store.TargetSecretRef{Namespace: "middleware", Name: "mysql-credentials", Keys: []string{"mysql-password"}},
	})
	if err != nil {
		t.Fatalf("create degraded middleware: %v", err)
	}
	withIncident, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "failing-mysql", Kind: "middleware", Type: "mysql",
		Address: "mysql-b.middleware", Port: 3306, ClusterID: cluster.ID,
		SecretRef: &store.TargetSecretRef{Namespace: "middleware", Name: "mysql-credentials", Keys: []string{"mysql-password"}},
	})
	if err != nil {
		t.Fatalf("create failing middleware: %v", err)
	}
	if err := repository.UpdateTargetStatus(ctx, degraded.ID, "degraded", "collector failed", 120, time.Now().UTC()); err != nil {
		t.Fatalf("mark first middleware degraded: %v", err)
	}
	_, err = repository.UpdateTarget(ctx, cluster.ID, store.TargetInput{
		Name: cluster.Name, Kind: cluster.Kind, KubeconfigPath: cluster.KubeconfigPath,
		Profile: &store.ClusterProfile{DependencyEdges: []store.DependencyEdge{
			{Namespace: "business", Workload: "checkout-api", UpstreamKind: "middleware", Upstream: degraded.ID},
			{Namespace: "business", Workload: "checkout-api", UpstreamKind: "middleware", Upstream: withIncident.ID},
		}},
	})
	if err != nil {
		t.Fatalf("update cluster profile: %v", err)
	}
	incident, _, err := repository.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "middleware-target-incident",
		Kind:        "finding",
		Source:      "inspection",
		Name:        "mysql.slow_query_count",
		Message:     "MySQL 慢查询",
		Severity:    "warning",
		Status:      "firing",
		Namespace:   "middleware",
		Workload:    "mysql",
		TargetID:    withIncident.ID,
	}, "inspection/mysql-slow", nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("create middleware incident: %v", err)
	}

	service := suppression.NewService(
		repository,
		repository,
		repository,
		suppression.WithDependencies(repository),
	)
	match, matched, err := service.ResolveDependency(ctx, cluster.ID, "business", "checkout-api")
	if err != nil {
		t.Fatalf("resolve dependency: %v", err)
	}
	if !matched || match.UpstreamIncident != incident.ID || match.SuppressedBy != withIncident.ID {
		t.Fatalf("dependency match = %+v, matched=%t, want incident %s", match, matched, incident.ID)
	}
}
