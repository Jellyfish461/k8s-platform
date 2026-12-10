package store

import (
	"context"
	"os"
	"testing"

	"k8s-platform/internal/operations"
)

func TestOperationLifecycleAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("K8S_PLATFORM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("K8S_PLATFORM_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer func() { _ = repository.Close() }()
	if _, err := repository.db.ExecContext(ctx, `DELETE FROM operations WHERE initiator = 'migration-smoke-test'`); err != nil {
		t.Fatalf("clean smoke operations: %v", err)
	}

	created, err := repository.CreateOperation(ctx, OperationInput{
		Tool:            "restart_workload",
		Params:          []byte(`{"namespace":"business","workload":"api"}`),
		Initiator:       "migration-smoke-test",
		Status:          operations.StatusPendingApproval,
		Risk:            operations.RiskHigh,
		GuardrailStatus: operations.GuardrailPassed,
		TargetID:        "tgt-smoke",
		TargetName:      "smoke",
	})
	if err != nil {
		t.Fatalf("create operation: %v", err)
	}
	t.Cleanup(func() {
		_, _ = repository.db.ExecContext(context.Background(), `DELETE FROM operations WHERE initiator = 'migration-smoke-test'`)
	})
	if created.InitiatorKind != "system" || created.GuardrailStatus != operations.GuardrailPassed ||
		created.TargetID != "tgt-smoke" || created.TargetName != "smoke" {
		t.Fatalf("created operation metadata = %+v", created)
	}

	approved, err := repository.TransitionOperation(ctx, created.ID, operations.StatusPendingApproval, operations.StatusApproved, nil, nil)
	if err != nil {
		t.Fatalf("approve operation: %v", err)
	}
	executing, err := repository.TransitionOperation(ctx, approved.ID, operations.StatusApproved, operations.StatusExecuting, nil, nil)
	if err != nil {
		t.Fatalf("start operation: %v", err)
	}
	if executing.StartedAt == nil {
		t.Fatal("execution start timestamp missing")
	}
	finished, err := repository.SetOperationResult(ctx, executing.ID, operations.StatusFailed, OperationResult{
		Summary: "smoke failure", Error: "intentional smoke test", StartedAt: executing.StartedAt,
	})
	if err != nil {
		t.Fatalf("finish operation: %v", err)
	}
	if finished.FinishedAt == nil || finished.Result == nil || finished.Result.Error != "intentional smoke test" {
		t.Fatalf("finished operation = %+v", finished)
	}

	filtered, err := repository.ListOperations(ctx, OperationFilter{
		Tools: []string{"restart_workload"}, Statuses: []string{operations.StatusFailed},
		Initiators: []string{"migration-smoke-test"}, Namespace: "business", Page: 1, PageSize: 10,
	})
	if err != nil {
		t.Fatalf("filter operations: %v", err)
	}
	if filtered.Total != 1 || len(filtered.Items) != 1 || filtered.Items[0].ID != created.ID {
		t.Fatalf("filtered operations = %+v", filtered)
	}
}
