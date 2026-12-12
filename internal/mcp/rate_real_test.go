package mcp

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/testsupport"
)

func TestRedisRateLimiterAgainstRealRedis(t *testing.T) {
	client := testsupport.Redis(t)
	limiter := NewRedisRateLimiter(client)
	ctx := context.Background()
	for call := 0; call < 2; call++ {
		allowed, _, err := limiter.Allow(ctx, "agent:redis-real-a", 2)
		if err != nil || !allowed {
			t.Fatalf("call %d allowed=%v err=%v", call, allowed, err)
		}
	}
	allowed, retryAfter, err := limiter.Allow(ctx, "agent:redis-real-a", 2)
	if allowed || err != nil || retryAfter < 1 {
		t.Fatalf("third call allowed=%v retry=%d err=%v", allowed, retryAfter, err)
	}
}

func TestRateLimitFailureFailsOpen(t *testing.T) {
	server := &Server{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		opts: Options{
			RateLimiter:   NewRedisRateLimiter(closedRedisClient()),
			RateLimitRPM:  1,
			SessionSigner: nil,
		},
	}
	principal := principal{Initiator: operations.AgentInitiator("redis-failure"), Mode: auth.SessionModeChat}
	allowed, retryAfter := server.allowToolCall(context.Background(), principal)
	if !allowed || retryAfter != 0 {
		t.Fatalf("rate limiter failure allowed=%v retry=%d, want true/0", allowed, retryAfter)
	}
}

func closedRedisClient() *redis.Client {
	return redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 100 * time.Millisecond,
		ReadTimeout: 100 * time.Millisecond,
		MaxRetries:  -1,
	})
}
