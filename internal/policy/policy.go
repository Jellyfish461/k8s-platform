package policy

import (
	"strings"
	"time"
)

const DefaultNamespaceConcurrency = 3

type FreezeWindow struct {
	ID        string    `json:"id"`
	TargetID  string    `json:"target_id,omitempty"`
	Namespace string    `json:"namespace,omitempty"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	Reason    string    `json:"reason,omitempty"`
}

type ChangePolicy struct {
	NamespaceConcurrency int            `json:"namespace_concurrency"`
	FreezeWindows        []FreezeWindow `json:"freeze_windows"`
	UpdatedAt            time.Time      `json:"updated_at"`
}

func (policy ChangePolicy) Concurrency() int {
	if policy.NamespaceConcurrency <= 0 {
		return DefaultNamespaceConcurrency
	}
	return policy.NamespaceConcurrency
}

func ActiveFreeze(policy ChangePolicy, targetID, namespace string, now time.Time) (FreezeWindow, bool) {
	targetID = strings.TrimSpace(targetID)
	namespace = strings.TrimSpace(namespace)
	for _, window := range policy.FreezeWindows {
		if !now.Before(window.StartsAt) && now.Before(window.EndsAt) &&
			matches(window.TargetID, targetID) && matches(window.Namespace, namespace) {
			return window, true
		}
	}
	return FreezeWindow{}, false
}

func matches(configured, actual string) bool {
	configured = strings.TrimSpace(configured)
	return configured == "" || configured == actual
}
