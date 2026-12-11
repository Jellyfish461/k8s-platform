package bootstrap

import (
	"context"
	"fmt"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/eventmanager"
	"k8s-platform/internal/inspection"
)

type StartupDependencies struct {
	Convergence  *convergence.Service
	EventManager *eventmanager.Manager
	Scheduler    *inspection.Scheduler
}

type StartupPolicies struct {
	SealIdleIncidents bool
	ReplayEvents      bool
	RunInspections    bool
}

type StartupPlan []string

func PlanStartup(dependencies StartupDependencies, policies StartupPolicies) (StartupPlan, error) {
	plan := make(StartupPlan, 0, 3)
	if policies.SealIdleIncidents {
		if dependencies.Convergence == nil {
			return nil, fmt.Errorf("seal-idle policy requires convergence service")
		}
		plan = append(plan, "seal-idle-incidents")
	}
	if policies.ReplayEvents {
		if dependencies.EventManager == nil {
			return nil, fmt.Errorf("event-replay policy requires event manager")
		}
		plan = append(plan, "replay-events")
	}
	if policies.RunInspections {
		if dependencies.Scheduler == nil {
			return nil, fmt.Errorf("inspection policy requires scheduler")
		}
		plan = append(plan, "run-inspections")
	}
	return plan, nil
}

func ExecuteStartup(ctx context.Context, dependencies StartupDependencies, policies StartupPolicies) (StartupPlan, error) {
	plan, err := PlanStartup(dependencies, policies)
	if err != nil {
		return nil, err
	}
	for _, step := range plan {
		switch step {
		case "seal-idle-incidents":
			go dependencies.Convergence.RunSealer(ctx)
		case "replay-events":
			go dependencies.EventManager.Run(ctx)
		case "run-inspections":
			dependencies.Scheduler.Start(ctx)
		}
	}
	return plan, nil
}
