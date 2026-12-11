package api

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAttemptLimiterBlocksUntilWindowExpires(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newAttemptLimiter(2, time.Minute)
	limiter.now = func() time.Time { return now }

	if retry := limiter.retryAfter("account"); retry != 0 {
		t.Fatalf("fresh limiter retryAfter = %v, want 0", retry)
	}
	limiter.fail("account")
	limiter.fail("account")
	if retry := limiter.retryAfter("account"); retry <= 0 {
		t.Fatalf("limiter retryAfter = %v, want > 0", retry)
	}

	now = now.Add(time.Minute + time.Second)
	if retry := limiter.retryAfter("account"); retry != 0 {
		t.Fatalf("expired retryAfter = %v, want 0", retry)
	}
}

func TestLoginLocksOutAfterRepeatedFailures(t *testing.T) {
	router, _ := newRegistrationServer(t, true)

	created := performRequest(router, http.MethodPost, "/api/v1/auth/register", "",
		`{"email":"lockout@example.invalid","password":"long-enough-password"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", created.Code, created.Body.String())
	}

	for attempt := 0; attempt < loginFailureLimit; attempt++ {
		failed := performRequest(router, http.MethodPost, "/api/v1/auth/login", "",
			`{"email":"lockout@example.invalid","password":"wrong-password"}`)
		if failed.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, body = %s", attempt, failed.Code, failed.Body.String())
		}
	}

	blocked := performRequest(router, http.MethodPost, "/api/v1/auth/login", "",
		`{"email":"lockout@example.invalid","password":"long-enough-password"}`)
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("locked login status = %d, body = %s", blocked.Code, blocked.Body.String())
	}
	if blocked.Header().Get("Retry-After") == "" {
		t.Fatal("locked login is missing Retry-After")
	}
	if !strings.Contains(blocked.Body.String(), "too_many_attempts") {
		t.Fatalf("locked login body = %s", blocked.Body.String())
	}
}
