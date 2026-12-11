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
	collector := &fakeCollector{
		checks:  []store.TargetCheck{{Key: "nginx_t", Status: "ok"}},
		details: map[string]any{},
		delay:   100 * time.Millisecond,
	}
	registry := NewRegistry(collector)
	ingestor := &fakeIngestor{}
	first := newTestScheduler(t, repo, registry, ingestor, client)
	second := newTestScheduler(t, repo, registry, ingestor, client)

	firstDone := make(chan error, 1)
	go func() {
		_, _, runErr := first.RunOnce(context.Background(), time.Now().UTC())
		firstDone <- runErr
	}()
	time.Sleep(20 * time.Millisecond)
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
