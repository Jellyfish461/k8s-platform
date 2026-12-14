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
