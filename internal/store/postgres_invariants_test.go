package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/testsupport"
)

func TestOperationApprovalInvariantsAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := testsupport.Postgres(t)
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	owner, err := repository.CreateUser(ctx, RegisterUserInput{
		Email: "owner@example.invalid", DisplayName: "Owner", PasswordHash: "owner-hash",
	}, auth.RoleAdmin)
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	approver, err := repository.CreateUser(ctx, RegisterUserInput{
		Email: "approver@example.invalid", DisplayName: "Approver", PasswordHash: "approver-hash",
	}, auth.RoleApprover)
	if err != nil {
		t.Fatalf("create approver: %v", err)
	}
	ownerID, approverID := owner.ID, approver.ID
	created, err := repository.CreateOperation(ctx, OperationInput{
		Tool: "restart_workload", Params: []byte(`{}`), Initiator: "user:" + ownerID,
		Status: operations.StatusPendingApproval, Risk: operations.RiskHigh,
		GuardrailStatus: operations.GuardrailPassed, TargetID: "tgt", TargetName: "target",
	})
	if err != nil {
		t.Fatalf("create operation: %v", err)
	}

	if _, err := repository.DecideOperation(ctx, Decision{
		OperationID: created.ID, ApproverID: ownerID, Approve: true,
	}); !errors.Is(err, ErrSelfApproval) {
		t.Fatalf("self approval error = %v, want ErrSelfApproval", err)
	}
	if _, err := repository.DecideOperation(ctx, Decision{
		OperationID: created.ID, ApproverID: approverID, Approve: false,
	}); !errors.Is(err, ErrReasonNeeded) {
		t.Fatalf("missing rejection reason error = %v, want ErrReasonNeeded", err)
	}
	approved, err := repository.DecideOperation(ctx, Decision{
		OperationID: created.ID, ApproverID: approverID, ApproverName: "Approver", Approve: true, Reason: "safe",
	})
	if err != nil || approved.Status != operations.StatusApproved {
		t.Fatalf("approve operation err=%v status=%s", err, approved.Status)
	}
}

func TestConcurrentOperationTransitionHasOneWinner(t *testing.T) {
	ctx := context.Background()
	dsn := testsupport.Postgres(t)
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	created, err := repository.CreateOperation(ctx, OperationInput{
		Tool: "restart_workload", Params: []byte(`{}`), Initiator: "user:00000000-0000-0000-0000-000000000001",
		Status: operations.StatusPendingApproval, Risk: operations.RiskHigh,
		GuardrailStatus: operations.GuardrailPassed, TargetID: "tgt", TargetName: "target",
	})
	if err != nil {
		t.Fatalf("create operation: %v", err)
	}
	const attempts = 8
	results := make(chan error, attempts)
	var start sync.WaitGroup
	start.Add(1)
	for range attempts {
		go func() {
			start.Wait()
			_, err := repository.TransitionOperation(ctx, created.ID, operations.StatusPendingApproval, operations.StatusApproved, nil, nil)
			results <- err
		}()
	}
	start.Done()
	successes, conflicts, failures := 0, 0, 0
	for range attempts {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			failures++
			t.Logf("unexpected transition error: %v", err)
		}
	}
	if successes != 1 || conflicts != attempts-1 || failures != 0 {
		t.Fatalf("transitions success=%d conflict=%d failure=%d", successes, conflicts, failures)
	}
}

func TestIncidentLifecycleAndGroupingAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := testsupport.Postgres(t)
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	alert := AlertInput{
		Fingerprint: "lifecycle-real", Name: "PodCrashLoop", Summary: "Pod crash loops",
		Severity: "warning", Status: "firing", Labels: map[string]string{},
		Namespace: "business", Workload: "api", Node: "k8s-worker1",
	}
	incident, _, err := repository.CreateIncidentWithSignal(ctx, alert, "business/api", nil, base)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	if _, err := repository.CloseIncident(ctx, incident.ID, "operator restored the workload"); err != nil {
		t.Fatalf("manual close incident: %v", err)
	}
	closed, err := repository.GetIncident(ctx, incident.ID)
	if err != nil || closed.Incident.Status != "closed" || closed.Incident.CloseMethod != "manual" {
		t.Fatalf("closed incident detail=%+v err=%v", closed.Incident, err)
	}

	sealedBase := base.Add(-20 * time.Minute)
	sealed, _, err := repository.CreateIncidentWithSignal(ctx, alert, "business/api", nil, sealedBase)
	if err != nil {
		t.Fatalf("create incident to seal: %v", err)
	}
	sealedCount, err := repository.SealIdleIncidents(ctx, sealedBase.Add(11*time.Minute), 10*time.Minute)
	if err != nil || sealedCount != 1 {
		t.Fatalf("seal idle count=%d err=%v", sealedCount, err)
	}
	sealedDetail, err := repository.GetIncident(ctx, sealed.ID)
	if err != nil || sealedDetail.Incident.SealedAt == nil {
		t.Fatalf("sealed incident detail=%+v err=%v", sealedDetail.Incident, err)
	}
}

func TestIncidentGroupDimensionsAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := testsupport.Postgres(t)
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	now := time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		stored AlertInput
		query  AlertInput
	}{
		{"group key", AlertInput{GroupKey: "shared-group", Severity: "warning"}, AlertInput{GroupKey: "shared-group"}},
		{"namespace", AlertInput{Namespace: "business", Severity: "warning"}, AlertInput{Namespace: "business"}},
		{"workload", AlertInput{Workload: "orders", Severity: "warning"}, AlertInput{Workload: "orders"}},
		{"node", AlertInput{Node: "k8s-worker1", Severity: "warning"}, AlertInput{Node: "k8s-worker1"}},
	}
	for index, test := range cases {
		incident, _, err := repository.CreateIncidentWithSignal(ctx, test.stored, test.query.GroupKey, nil, now.Add(time.Duration(index)*time.Minute))
		if err != nil {
			t.Fatalf("%s: create incident: %v", test.name, err)
		}
		joined, err := repository.FindGroupIncident(ctx, test.query, test.query.GroupKey, now.Add(-time.Minute))
		if err != nil || joined.ID != incident.ID {
			t.Fatalf("%s: joined incident=%+v err=%v", test.name, joined, err)
		}
	}
}
