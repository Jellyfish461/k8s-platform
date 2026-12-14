package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestDependencyChainAttachesDownstreamSignalToUpstreamIncidentOverHTTP(t *testing.T) {
	harness, mysqlTarget, start := setupDependencyHarness(t)
	upstream := postAlertFixture(t, harness.router, alertFixture{
		Name: "MySQLSlowQueries", Fingerprint: "fp-mysql-slow", Severity: "warning",
		Namespace: "middleware", Workload: "mysql", Summary: "MySQL 慢查询",
		StartsAt: start,
	})
	if len(upstream.Incidents) != 1 {
		t.Fatalf("upstream webhook incidents = %+v", upstream)
	}
	upstreamID := upstream.Incidents[0]

	harness.clock.Advance(time.Minute)
	downstream := postAlertFixture(t, harness.router, alertFixture{
		Name: "HTTPErrorRateHigh", Fingerprint: "fp-api-errors", Severity: "critical",
		Namespace: "business", Workload: "checkout-api", Summary: "checkout-api 报错",
		StartsAt: start.Add(time.Minute),
	})
	if len(downstream.Incidents) != 1 || downstream.Incidents[0] != upstreamID {
		t.Fatalf("downstream webhook incidents = %+v, want upstream %s", downstream, upstreamID)
	}

	assertDependencyChainIncident(t, harness, upstreamID, "HTTPErrorRateHigh", "order-mysql", mysqlTarget.ID)
}

func TestDependencyChainResolvesActiveMiddlewareTargetIncidentOverHTTP(t *testing.T) {
	harness, mysqlTarget, start := setupDependencyHarness(t)
	ctx := context.Background()
	upstreamIncident, _, err := harness.repo.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "fp-mysql-inspection-slow",
		Kind:        "finding",
		Source:      "inspection",
		Name:        "mysql.slow_query_count",
		Message:     "MySQL 慢查询数超阈值",
		Severity:    "warning",
		Status:      "firing",
		Namespace:   "middleware",
		Workload:    "mysql",
		TargetID:    mysqlTarget.ID,
		Labels:      map[string]string{"target_type": "mysql", "check_item": "mysql.slow_query_count"},
		StartsAt:    start,
	}, "inspection/dependency-mysql", nil, start)
	if err != nil {
		t.Fatalf("create middleware inspection incident: %v", err)
	}

	harness.clock.Advance(time.Minute)
	downstream := postAlertFixture(t, harness.router, alertFixture{
		Name: "HTTPErrorRateHigh", Fingerprint: "fp-api-errors-from-inspection", Severity: "critical",
		Namespace: "business", Workload: "checkout-api", Summary: "checkout-api 报错",
		StartsAt: start.Add(time.Minute),
	})
	if len(downstream.Incidents) != 1 || downstream.Incidents[0] != upstreamIncident.ID {
		t.Fatalf("downstream webhook incidents = %+v, want upstream %s", downstream, upstreamIncident.ID)
	}

	assertDependencyChainIncident(t, harness, upstreamIncident.ID, "HTTPErrorRateHigh", "order-mysql", mysqlTarget.ID)
}

func setupDependencyHarness(t *testing.T) (*testHarness, store.Target, time.Time) {
	t.Helper()
	start := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	harness := newTestHarness(t, time.Hour, start)
	ctx := context.Background()
	mysqlTarget, err := harness.repo.CreateTarget(ctx, store.TargetInput{
		Name: "order-mysql", Kind: "middleware", Type: "mysql",
		Address: "mysql.middleware", Port: 3306, ClusterID: "tgt-business",
		SecretRef: &store.TargetSecretRef{
			Namespace: "middleware", Name: "middleware-credentials", Keys: []string{"mysql-password"},
		},
	})
	if err != nil {
		t.Fatalf("create middleware target: %v", err)
	}
	cluster, err := harness.repo.GetTarget(ctx, "tgt-business")
	if err != nil {
		t.Fatalf("get cluster target: %v", err)
	}
	if _, err := harness.repo.UpdateTarget(ctx, cluster.ID, store.TargetInput{
		Name: cluster.Name, Kind: cluster.Kind, Type: cluster.Type,
		Address: cluster.Address, Port: cluster.Port, SecretRef: cluster.SecretRef,
		KubeconfigPath: cluster.KubeconfigPath, KubeContext: cluster.KubeContext,
		ClusterID: cluster.ClusterID, PrometheusURL: cluster.PrometheusURL, LokiURL: cluster.LokiURL,
		Labels: cluster.Labels,
		Profile: &store.ClusterProfile{
			DependencyEdges: []store.DependencyEdge{{
				Namespace: "business", Workload: "checkout-api",
				UpstreamKind: "middleware", Upstream: mysqlTarget.ID,
			}},
		},
	}); err != nil {
		t.Fatalf("update cluster dependency profile: %v", err)
	}
	return harness, mysqlTarget, start
}

func assertDependencyChainIncident(
	t *testing.T,
	harness *testHarness,
	upstreamID, downstreamName, upstreamName, expectedSuppressedBy string,
) {
	t.Helper()
	detail := fetchIncidentDetail(t, harness.router, upstreamID)
	if len(detail.Signals) != 2 {
		t.Fatalf("upstream incident signals = %+v, want 2", detail.Signals)
	}
	suppressed := false
	for _, signal := range detail.Signals {
		if signal.Name != downstreamName {
			continue
		}
		suppressed = signal.Suppressed
		if signal.SuppressedBy == nil || *signal.SuppressedBy != expectedSuppressedBy {
			t.Fatalf("downstream suppressed_by = %v, want %s", signal.SuppressedBy, expectedSuppressedBy)
		}
		if !strings.Contains(signal.SuppressionReason, upstreamName) {
			t.Fatalf("downstream suppression reason = %q", signal.SuppressionReason)
		}
	}
	if !suppressed {
		t.Fatal("downstream signal was not marked suppressed")
	}

	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	list := performRequest(harness.router, http.MethodGet, "/api/v1/incidents", token, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list incidents status = %d, body = %s", list.Code, list.Body.String())
	}
	var page struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode incident page: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("incident total = %d, want one upstream incident", page.Total)
	}
}
