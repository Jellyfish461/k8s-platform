package api

import (
	"sync"
	"time"
)

const (
	loginFailureLimit     = 5
	loginFailureWindow    = 15 * time.Minute
	registerAttemptLimit  = 10
	registerAttemptWindow = time.Hour
)

type limiterEntry struct {
	failures int
	resetAt  time.Time
}

// attemptLimiter is a small in-memory failure counter. The platform runs as a
// single API instance behind the web proxy, so process-local state is enough;
// move this to Redis before running multiple replicas.
type attemptLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	now     func() time.Time
	entries map[string]limiterEntry
}

func newAttemptLimiter(limit int, window time.Duration) *attemptLimiter {
	return &attemptLimiter{
		limit:   limit,
		window:  window,
		now:     time.Now,
		entries: make(map[string]limiterEntry),
	}
}

func (l *attemptLimiter) retryAfter(keys ...string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var until time.Time
	for _, key := range keys {
		entry, ok := l.entries[key]
		if !ok || !entry.resetAt.After(now) {
			continue
		}
		if entry.failures >= l.limit && entry.resetAt.After(until) {
			until = entry.resetAt
		}
	}
	if until.IsZero() {
		return 0
	}
	return until.Sub(now)
}

func (l *attemptLimiter) fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, key := range keys {
		entry := l.entries[key]
		if !entry.resetAt.After(now) {
			entry = limiterEntry{resetAt: now.Add(l.window)}
		}
		entry.failures++
		l.entries[key] = entry
	}
	if len(l.entries) > 4096 {
		for key, entry := range l.entries {
			if !entry.resetAt.After(now) {
				delete(l.entries, key)
			}
		}
	}
}

func (l *attemptLimiter) clear(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		delete(l.entries, key)
	}
}
