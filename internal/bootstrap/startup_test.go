package bootstrap

import (
	"reflect"
	"testing"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/eventmanager"
	"k8s-platform/internal/inspection"
	"k8s-platform/internal/store"
)

func TestPlanStartupCoversEachPolicy(t *testing.T) {
	dependencies := StartupDependencies{
		Convergence:  convergence.NewService(&store.Postgres{}, convergence.NewRedisWindowStore(nil), convergence.DefaultConfig()),
		EventManager: eventmanager.NewManager(nil, nil, nil),
		Scheduler:    &inspection.Scheduler{},
	}
	tests := []struct {
		name     string
		policies StartupPolicies
		want     StartupPlan
	}{
		{name: "seal idle", policies: StartupPolicies{SealIdleIncidents: true}, want: StartupPlan{"seal-idle-incidents"}},
		{name: "replay events", policies: StartupPolicies{ReplayEvents: true}, want: StartupPlan{"replay-events"}},
		{name: "run inspections", policies: StartupPolicies{RunInspections: true}, want: StartupPlan{"run-inspections"}},
		{name: "all", policies: StartupPolicies{SealIdleIncidents: true, ReplayEvents: true, RunInspections: true}, want: StartupPlan{"seal-idle-incidents", "replay-events", "run-inspections"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan, err := PlanStartup(dependencies, test.policies)
			if err != nil {
				t.Fatalf("plan startup: %v", err)
			}
			if !reflect.DeepEqual(plan, test.want) {
				t.Fatalf("plan = %#v, want %#v", plan, test.want)
			}
		})
	}
}

func TestPlanStartupRejectsMissingDependencies(t *testing.T) {
	for name, policies := range map[string]StartupPolicies{
		"missing convergence": {SealIdleIncidents: true},
		"missing events":      {ReplayEvents: true},
		"missing inspections": {RunInspections: true},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := PlanStartup(StartupDependencies{}, policies); err == nil {
				t.Fatal("expected missing dependency error")
			}
		})
	}
}
