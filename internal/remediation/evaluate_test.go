package remediation

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/obs"
	"k8s-platform/internal/store"
)

type fakeMetrics struct {
	value float64
	err   error
}

func (f fakeMetrics) QueryMetrics(context.Context, string, string, time.Time, time.Time, time.Duration) (obs.MetricsResult, error) {
	if f.err != nil {
		return obs.MetricsResult{}, f.err
	}
	return obs.MetricsResult{Series: []obs.MetricSeries{{
		Points: []obs.MetricPoint{{Timestamp: time.Now(), Value: f.value}},
	}}}, nil
}

func TestCatalogContainsRestartAndVerify(t *testing.T) {
	definition, ok := Lookup(RestartAndVerifyID)
	if !ok {
		t.Fatal("restart-and-verify definition missing")
	}
	if definition.Tool != "restart_workload" {
		t.Fatalf("tool = %q", definition.Tool)
	}
	types := map[string]bool{}
	for _, condition := range definition.Postconditions {
		types[condition.Type] = true
	}
	if !types[TypeAlertResolved] || !types[TypeRestartRateZero] {
		t.Fatalf("postconditions = %+v", definition.Postconditions)
	}
	expanded := Expand(definition, map[string]string{
		"alertname": "CheckoutErrors", "namespace": "business", "workload": "checkout-api",
	})
	if expanded.Postconditions[0].AlertName != "CheckoutErrors" ||
		expanded.Postconditions[1].Namespace != "business" ||
		expanded.Postconditions[1].Workload != "checkout-api" {
		t.Fatalf("expanded = %+v", expanded.Postconditions)
	}
}

func TestEvaluateEffectiveUsesResolvedAlertAndZeroRestartRate(t *testing.T) {
	definition, _ := Lookup(RestartAndVerifyID)
	operation := store.Operation{
		Params: []byte(`{"namespace":"business","workload":"checkout-api"}`),
	}
	detail := &store.IncidentDetail{Signals: []store.Signal{{Kind: "alert", Name: "CheckoutErrors", Status: "resolved"}}}
	result := evaluateOnce(context.Background(), Expand(definition, contextValues(operation, detail)), Input{
		Operation: operation, Incident: detail, Metrics: fakeMetrics{value: 0},
	})
	if result.State != StateEffective {
		t.Fatalf("state = %s checks = %+v", result.State, result.Checks)
	}
}

func TestEvaluateIneffectiveWhenAlertStillFiring(t *testing.T) {
	definition, _ := Lookup(RestartAndVerifyID)
	operation := store.Operation{
		Params: []byte(`{"namespace":"business","workload":"checkout-api"}`),
	}
	detail := &store.IncidentDetail{Signals: []store.Signal{{Kind: "alert", Name: "CheckoutErrors", Status: "active"}}}
	result := evaluateOnce(context.Background(), Expand(definition, contextValues(operation, detail)), Input{
		Operation: operation, Incident: detail, Metrics: fakeMetrics{value: 0},
	})
	if result.State != StateIneffective {
		t.Fatalf("state = %s checks = %+v", result.State, result.Checks)
	}
	if !strings.Contains(result.Suggestion, "回滚") {
		t.Fatalf("suggestion = %q", result.Suggestion)
	}
}

func TestEvaluateUnknownWhenMetricsUnavailable(t *testing.T) {
	definition, _ := Lookup(RestartAndVerifyID)
	operation := store.Operation{
		Params: []byte(`{"namespace":"business","workload":"checkout-api"}`),
	}
	detail := &store.IncidentDetail{Signals: []store.Signal{{Kind: "alert", Name: "CheckoutErrors", Status: "resolved"}}}
	result := evaluateOnce(context.Background(), Expand(definition, contextValues(operation, detail)), Input{
		Operation: operation, Incident: detail,
	})
	if result.State != StateUnknown {
		t.Fatalf("state = %s checks = %+v", result.State, result.Checks)
	}
}
