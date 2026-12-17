package inspection

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/testsupport"
)

func TestSchedulerRedisLockAgainstRealRedis(t *testing.T) {
	client := testsupport.Redis(t)
	repo := newFakeInspectionRepository()
	inspector := &fakeInspector{
		started: make(chan struct{}),
		checks:  []store.InspectionCheck{inspectionFinding("nginx.config", "ok", 0)},
		delay:   100 * time.Millisecond,
	}
	ingestor := &fakeIngestor{}
	first := newTestScheduler(t, repo, inspector, ingestor, client)
	second := newTestScheduler(t, repo, inspector, ingestor, client)

	firstDone := make(chan error, 1)
	go func() {
		_, _, runErr := first.RunOnce(context.Background(), time.Now().UTC())
		firstDone <- runErr
	}()
	waitForInspectorStart(t, inspector)
	_, _, secondErr := second.RunOnce(context.Background(), time.Now().UTC())
	if !errors.Is(secondErr, ErrLocked) {
		t.Fatalf("second replica error = %v, want ErrLocked", secondErr)
	}
	if runErr := <-firstDone; runErr != nil {
		t.Fatalf("first replica run: %v", runErr)
	}
	if repo.created != 1 {
		t.Fatalf("reports created = %d, want 1", repo.created)
	}
}
