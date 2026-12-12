package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type RateLimiter interface {
	Allow(ctx context.Context, key string, limit int) (bool, int, error)
}

type localRateLimiter struct {
	mu     sync.Mutex
	states map[string]*rateState
	now    func() time.Time
}

type rateState struct {
	windowStart time.Time
	count       int
}

func newLocalRateLimiter() *localRateLimiter {
	return &localRateLimiter{states: make(map[string]*rateState), now: time.Now}
}

func (l *localRateLimiter) Allow(_ context.Context, key string, limit int) (bool, int, error) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state, exists := l.states[key]
	if !exists || now.Sub(state.windowStart) >= time.Minute {
		l.states[key] = &rateState{windowStart: now, count: 1}
		return true, 0, nil
	}
	if state.count >= limit {
		return false, int((time.Minute - now.Sub(state.windowStart)).Seconds()), nil
	}
	state.count++
	return true, 0, nil
}

type RedisRateLimiter struct {
	client redis.UniversalClient
	now    func() time.Time
	script *redis.Script
}

func NewRedisRateLimiter(client redis.UniversalClient) *RedisRateLimiter {
	return &RedisRateLimiter{
		client: client,
		now:    time.Now,
		script: redis.NewScript(`
local value = redis.call('INCR', KEYS[1])
if value == 1 then
  redis.call('EXPIRE', KEYS[1], 120)
end
return value
`),
	}
}

func (l *RedisRateLimiter) Allow(ctx context.Context, key string, limit int) (bool, int, error) {
	window := l.now().UTC().Unix() / 60
	redisKey := fmt.Sprintf("k8s-platform:mcp:rate:%s:%d", key, window)
	value, err := l.script.Run(ctx, l.client, []string{redisKey}).Int()
	if err != nil {
		return false, 0, err
	}
	if value <= limit {
		return true, 0, nil
	}
	return false, int(60 - l.now().UTC().Unix()%60), nil
}

func (s *Server) allowToolCall(ctx context.Context, current principal) (bool, int) {
	allowed, retryAfter, err := s.opts.RateLimiter.Allow(ctx, current.Initiator.String(), s.opts.RateLimitRPM)
	if err != nil {
		s.log.Error("mcp rate limiter failed", "client", current.Initiator.String(), "error", err)
		return true, 0
	}
	return allowed, retryAfter
}

func (s *Server) rejectRateLimited(w http.ResponseWriter, id json.RawMessage, retryAfter int) {
	if retryAfter < 1 {
		retryAfter = 1
	}
	w.Header().Set("Retry-After", "60")
	writeRPCErrorData(w, id, -32029, "MCP 请求超过客户端限流", map[string]any{
		"code":                "rate_limited",
		"retry_after_seconds": retryAfter,
		"limit_per_minute":    s.opts.RateLimitRPM,
	})
}
