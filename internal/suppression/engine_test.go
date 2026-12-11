package suppression

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestEvaluateTopologySuppression(t *testing.T) {
	rule := testNodeRule(true)
	base := time.Now().UTC()
	upstream := store.Signal{
		ID:         "sig-node",
		IncidentID: "inc-1",
		Kind:       "alert",
		Name:       "KubeNodeNotReady",
		Node:       "worker1",
		Severity:   "critical",
		Status:     "active",
		FirstSeen:  base,
		LastSeen:   base,
	}
	target := store.Signal{
		ID:         "sig-pod",
		IncidentID: "inc-1",
		Kind:       "alert",
		Name:       "KubePodNotReady",
		Node:       "worker1",
		Severity:   "warning",
		Status:     "active",
		FirstSeen:  base,
		LastSeen:   base,
	}

	tests := []struct {
		name    string
		signals []store.Signal
		rules   []Rule
		want    int
		wantBy  string
	}{
		{
			name:    "matches same node",
			signals: []store.Signal{upstream, target},
			rules:   []Rule{rule},
			want:    1,
			wantBy:  "sig-node",
		},
		{
			name: "does not match another node",
			signals: []store.Signal{
				upstream,
				withSignal(target, func(signal *store.Signal) { signal.Node = "worker2" }),
			},
			rules: []Rule{rule},
			want:  0,
		},
		{
			name: "does not suppress non KubePod alerts",
			signals: []store.Signal{
				upstream,
				withSignal(target, func(signal *store.Signal) { signal.Name = "KubeDeploymentReplicasMismatch" }),
			},
			rules: []Rule{rule},
			want:  0,
		},
		{
			name: "resolved suppressor does not apply",
			signals: []store.Signal{
				withSignal(upstream, func(signal *store.Signal) { signal.Status = "resolved" }),
				target,
			},
			rules: []Rule{rule},
			want:  0,
		},
		{
			name: "suppressed suppressor does not apply",
			signals: []store.Signal{
				withSignal(upstream, func(signal *store.Signal) { signal.Suppressed = true }),
				target,
			},
			rules: []Rule{rule},
			want:  0,
		},
		{
			name: "disabled rule does not apply",
			signals: []store.Signal{
				upstream,
				target,
			},
			rules: []Rule{testNodeRule(false)},
			want:  0,
		},
		{
			name: "node warning event suppresses pod alert",
			signals: []store.Signal{
				{
					ID:         "sig-event",
					IncidentID: "inc-1",
					Kind:       "event",
					Name:       "NodeNotReady",
					Node:       "worker1",
					Labels:     map[string]string{"involved_kind": "Node"},
					Severity:   "critical",
					Status:     "active",
				},
				target,
			},
			rules:  []Rule{rule},
			want:   1,
			wantBy: "sig-event",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decisions := Evaluate(store.IncidentDetail{
				Incident: store.Incident{ID: "inc-1"},
				Signals:  test.signals,
			}, test.rules)
			if len(decisions) != test.want {
				t.Fatalf("decisions = %+v, want %d", decisions, test.want)
			}
			if test.want == 1 {
				if decisions[0].SignalID != "sig-pod" || decisions[0].SuppressedBy != test.wantBy {
					t.Fatalf("unexpected decision: %+v", decisions[0])
				}
				if decisions[0].Reason == "" {
					t.Fatal("expected suppression reason")
				}
			}
		})
	}
}

func TestEvaluateUsesHighestPriorityRule(t *testing.T) {
	low := testNodeRule(true)
	low.ID = "a-low"
	low.Priority = 10
	high := testNodeRule(true)
	high.ID = "z-high"
	high.Priority = 200
	high.Reason = "high priority reason"

	detail := store.IncidentDetail{
		Incident: store.Incident{ID: "inc-1"},
		Signals: []store.Signal{
			{ID: "sig-node", IncidentID: "inc-1", Kind: "alert", Name: "KubeNodeNotReady", Node: "worker1", Status: "active"},
			{ID: "sig-pod", IncidentID: "inc-1", Kind: "alert", Name: "KubePodNotReady", Node: "worker1", Status: "active"},
		},
	}
	decisions := Evaluate(detail, []Rule{low, high})
	if len(decisions) != 1 {
		t.Fatalf("decisions = %+v, want 1", decisions)
	}
	if decisions[0].RuleID != "z-high" || decisions[0].Reason != "high priority reason" {
		t.Fatalf("unexpected decision: %+v", decisions[0])
	}
}

func TestBuiltinSuppressionRulesSeedAndMatch(t *testing.T) {
	ruleStore := &fakeRuleStore{}
	count, err := Seed(context.Background(), ruleStore, BuiltinRulesFS())
	if err != nil {
		t.Fatalf("seed builtin suppression rules: %v", err)
	}
	if count != 2 {
		t.Fatalf("seeded rules = %d, want 2", count)
	}
	rules := make([]Rule, 0, len(ruleStore.records))
	for _, record := range ruleStore.records {
		rule, err := RuleFromRecord(record)
		if err != nil {
			t.Fatalf("decode rule %s: %v", record.ID, err)
		}
		rules = append(rules, rule)
	}
	tests := []struct {
		name       string
		upstream   string
		downstream string
		wantBy     string
	}{
		{"not ready", "KubeNodeNotReady", "KubePodNotReady", "sig-upstream"},
		{"disk pressure", "KubeNodeDiskPressure", "KubePodNotReady", "sig-upstream"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			detail := store.IncidentDetail{
				Incident: store.Incident{ID: "inc-1"},
				Signals: []store.Signal{
					{ID: "sig-upstream", IncidentID: "inc-1", Kind: "alert", Name: test.upstream, Node: "worker1", Status: "active"},
					{ID: "sig-downstream", IncidentID: "inc-1", Kind: "alert", Name: test.downstream, Node: "worker1", Status: "active"},
				},
			}
			decisions := Evaluate(detail, rules)
			if len(decisions) != 1 || decisions[0].SignalID != "sig-downstream" || decisions[0].SuppressedBy != test.wantBy {
				t.Fatalf("decisions = %+v", decisions)
			}
		})
	}
}

func testNodeRule(enabled bool) Rule {
	return Rule{
		ID:       "node-notready-suppresses-pod-alerts",
		Name:     "节点 NotReady 抑制 Pod 告警",
		Enabled:  &enabled,
		Priority: 100,
		Trigger: MatchDefinition{
			Any: []MatchDefinition{
				{AlertNames: StringList{"KubeNodeNotReady"}},
				{
					All: []MatchDefinition{
						{EventReasons: StringList{"NodeNotReady"}},
						{Labels: map[string]string{"involved_kind": "Node"}},
					},
				},
			},
		},
		Target: MatchDefinition{
			All: []MatchDefinition{
				{Kinds: StringList{"alert"}},
				{AlertNamePrefixes: StringList{"KubePod"}},
			},
		},
		Scope:  "node",
		Reason: "节点 NotReady 是上游根因",
	}
}

func withSignal(signal store.Signal, mutate func(*store.Signal)) store.Signal {
	mutate(&signal)
	return signal
}
