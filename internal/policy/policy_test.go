package policy

import (
	"testing"
	"time"
)

func TestActiveFreezeMatchesTargetAndNamespace(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	value := ChangePolicy{FreezeWindows: []FreezeWindow{
		{TargetID: "tgt-business", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), Reason: "封板"},
		{Namespace: "business", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)},
	}}
	if window, ok := ActiveFreeze(value, "tgt-business", "other", now); !ok || window.Reason != "封板" {
		t.Fatalf("target freeze = %+v, %v", window, ok)
	}
	if _, ok := ActiveFreeze(value, "tgt-other", "business", now); !ok {
		t.Fatal("namespace freeze should match")
	}
	if _, ok := ActiveFreeze(value, "tgt-other", "other", now); ok {
		t.Fatal("unrelated write should not be frozen")
	}
	if _, ok := ActiveFreeze(value, "tgt-business", "business", now.Add(2*time.Hour)); ok {
		t.Fatal("expired window should not match")
	}
}
