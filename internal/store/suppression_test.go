package store

import "testing"

func TestPlanSignalSuppressionsValidatesSnapshot(t *testing.T) {
	signals := []Signal{
		{ID: "sig-node", Kind: "alert", Name: "KubeNodeNotReady", Node: "worker1", Severity: "warning", Status: "active"},
		{ID: "sig-pod", Kind: "alert", Name: "KubePodNotReady", Node: "worker1", Severity: "critical", Status: "active"},
		{ID: "sig-child", Kind: "alert", Name: "KubePodNotReady", Node: "worker1", Severity: "critical", Status: "active"},
		{ID: "sig-resolved", Kind: "alert", Name: "KubeNodeNotReady", Node: "worker1", Status: "resolved"},
		{ID: "sig-suppressed", Kind: "alert", Name: "KubeNodeNotReady", Node: "worker1", Status: "active", Suppressed: true},
	}
	updates := []SignalSuppression{
		{SignalID: "sig-pod", SuppressedBy: "sig-node", Reason: "  node down  "},
		{SignalID: "sig-child", SuppressedBy: "sig-pod", Reason: "chain"},
		{SignalID: "sig-pod", SuppressedBy: "sig-node", Reason: "duplicate"},
		{SignalID: "sig-pod", SuppressedBy: "sig-resolved"},
		{SignalID: "sig-child", SuppressedBy: "sig-suppressed"},
		{SignalID: "sig-node", SuppressedBy: "sig-node"},
	}

	planned := planSignalSuppressions(signals, updates)
	if len(planned) != 1 {
		t.Fatalf("planned = %+v, want one suppression", planned)
	}
	if planned[0].SignalID != "sig-pod" || planned[0].SuppressedBy != "sig-node" {
		t.Fatalf("unexpected suppression: %+v", planned[0])
	}
	if planned[0].Reason != "node down" {
		t.Fatalf("reason = %q, want trimmed reason", planned[0].Reason)
	}
}

func TestPlanSignalSuppressionsStopsCycles(t *testing.T) {
	signals := []Signal{
		{ID: "sig-a", Status: "active"},
		{ID: "sig-b", Status: "active"},
	}
	planned := planSignalSuppressions(signals, []SignalSuppression{
		{SignalID: "sig-a", SuppressedBy: "sig-b"},
		{SignalID: "sig-b", SuppressedBy: "sig-a"},
	})
	if len(planned) != 0 {
		t.Fatalf("planned = %+v, want no cycle suppression", planned)
	}
}

func TestSeverityAfterSuppressionIgnoresSuppressedAndResolvedSignals(t *testing.T) {
	signals := []Signal{
		{ID: "sig-node", Severity: "warning", Status: "active"},
		{ID: "sig-pod", Severity: "critical", Status: "active", Suppressed: true},
		{ID: "sig-old", Severity: "critical", Status: "resolved"},
	}
	if got := severityAfterSuppression(signals, "critical", testMaxSeverity); got != "warning" {
		t.Fatalf("severity = %q, want warning", got)
	}
}

func TestSeverityAfterSuppressionKeepsCurrentWhenAllSignalsHidden(t *testing.T) {
	signals := []Signal{
		{ID: "sig-pod", Severity: "critical", Status: "active", Suppressed: true},
		{ID: "sig-old", Severity: "critical", Status: "resolved"},
	}
	if got := severityAfterSuppression(signals, "critical", testMaxSeverity); got != "critical" {
		t.Fatalf("severity = %q, want current severity", got)
	}
}

func testMaxSeverity(values ...string) string {
	rank := map[string]int{"critical": 3, "warning": 2, "info": 1}
	best := ""
	bestRank := 0
	for _, value := range values {
		if rank[value] > bestRank {
			best = value
			bestRank = rank[value]
		}
	}
	return best
}
