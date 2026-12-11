package convergence

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/testsupport"
)

func TestRedisWindowStoreRoundTrip(t *testing.T) {
	client := testsupport.Redis(t)
	store := NewRedisWindowStore(client)
	ctx := context.Background()

	fingerprint := FingerprintWindow{
		SignalID:    "sig-redis-real",
		IncidentID:  "inc-redis-real",
		WindowStart: time.Now().UTC().Truncate(time.Second),
		Count:       3,
	}
	if err := store.PutFingerprint(ctx, "fp-redis-real", fingerprint, time.Minute); err != nil {
		t.Fatalf("put fingerprint window: %v", err)
	}
	got, found, err := store.GetFingerprint(ctx, "fp-redis-real")
	if err != nil || !found || got != fingerprint {
		t.Fatalf("get fingerprint window found=%v got=%+v err=%v", found, got, err)
	}
	if err := store.DeleteFingerprint(ctx, "fp-redis-real"); err != nil {
		t.Fatalf("delete fingerprint window: %v", err)
	}

	group := GroupWindow{IncidentID: "inc-redis-real", LastSignalAt: fingerprint.WindowStart}
	if err := store.PutGroup(ctx, "group-redis-real", group, time.Minute); err != nil {
		t.Fatalf("put group window: %v", err)
	}
	gotGroup, found, err := store.GetGroup(ctx, "group-redis-real")
	if err != nil || !found || gotGroup != group {
		t.Fatalf("get group window found=%v got=%+v err=%v", found, gotGroup, err)
	}
	if err := store.DeleteGroup(ctx, "group-redis-real"); err != nil {
		t.Fatalf("delete group window: %v", err)
	}
}
