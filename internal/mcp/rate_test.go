package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

func TestMCPPerClientRateLimit(t *testing.T) {
	_, repo, signer, _ := newTestMCP(t)
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		RateLimitRPM:  2,
	})
	tokenA, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-a", UserID: "user-a", Mode: auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign client a: %v", err)
	}
	tokenB, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-b", UserID: "user-b", Mode: auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign client b: %v", err)
	}

	for call := 1; call <= 2; call++ {
		body := `{"jsonrpc":"2.0","id":` + string(rune('0'+call)) + `,"method":"tools/call","params":{"name":"list_incidents","arguments":{}}}`
		response := performMCP(t, handler, tokenA, body)
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "rate_limited") {
			t.Fatalf("client a call %d response = %d %s", call, response.Code, response.Body.String())
		}
	}

	limited := performMCP(t, handler, tokenA, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_incidents","arguments":{}}}`)
	if limited.Code != http.StatusOK {
		t.Fatalf("rate limit status = %d, body = %s", limited.Code, limited.Body.String())
	}
	var envelope struct {
		Error struct {
			Code int `json:"code"`
			Data struct {
				Code              string `json:"code"`
				RetryAfterSeconds int    `json:"retry_after_seconds"`
				LimitPerMinute    int    `json:"limit_per_minute"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(limited.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode rate limit response: %v", err)
	}
	if envelope.Error.Code != -32029 || envelope.Error.Data.Code != "rate_limited" ||
		envelope.Error.Data.LimitPerMinute != 2 || envelope.Error.Data.RetryAfterSeconds < 1 {
		t.Fatalf("rate limit envelope = %+v", envelope)
	}

	response := performMCP(t, handler, tokenB, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_incidents","arguments":{}}}`)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "rate_limited") {
		t.Fatalf("client b response = %d %s", response.Code, response.Body.String())
	}
	page, err := repo.ListOperations(context.Background(), store.OperationFilter{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("list operations: %v", err)
	}
	if page.Total != 3 {
		t.Fatalf("audited calls = %d, want 3", page.Total)
	}
}

func TestRedisRateLimiterLimitsPerClient(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	limiter := NewRedisRateLimiter(client)
	ctx := context.Background()
	for call := 0; call < 2; call++ {
		allowed, _, err := limiter.Allow(ctx, "agent:conv-a", 2)
		if err != nil || !allowed {
			t.Fatalf("call %d allowed=%v err=%v", call, allowed, err)
		}
	}
	allowed, retryAfter, err := limiter.Allow(ctx, "agent:conv-a", 2)
	if allowed || err != nil || retryAfter < 1 {
		t.Fatalf("third call allowed=%v retry=%d err=%v", allowed, retryAfter, err)
	}
	allowed, _, err = limiter.Allow(ctx, "agent:conv-b", 2)
	if err != nil || !allowed {
		t.Fatalf("client b allowed=%v err=%v", allowed, err)
	}
}
