package middleware

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"k8s-platform/internal/store"
)

type RedisCollector struct {
	dialer func(ctx context.Context, target store.Target, password string) (redis.UniversalClient, error)
}

func NewRedisCollector() *RedisCollector {
	return &RedisCollector{dialer: defaultRedisDialer}
}

func (c *RedisCollector) Name() string {
	return "redis"
}

func (c *RedisCollector) Collect(ctx context.Context, target store.Target, credentials Credentials) ([]store.TargetCheck, map[string]any, error) {
	password, err := credentialKey(credentials, "redis-password")
	if err != nil {
		return nil, nil, err
	}
	client, err := c.dialer(ctx, target, password)
	if err != nil {
		return nil, nil, fmt.Errorf("create Redis client: %w", err)
	}
	defer func() { _ = client.Close() }()

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := client.Ping(pingCtx).Err(); err != nil {
		return nil, nil, fmt.Errorf("Redis PING failed: %w", err)
	}

	infoCtx, cancelInfo := context.WithTimeout(ctx, 5*time.Second)
	defer cancelInfo()
	info, err := client.Info(infoCtx, "memory", "clients", "stats").Result()
	if err != nil {
		return nil, nil, fmt.Errorf("Redis INFO failed: %w", redactError(err, credentials))
	}
	fields := parseRedisInfo(info)
	checks := []store.TargetCheck{
		redisCheck("ping", "PING", fields, "ok", "Redis 可达"),
		redisCheck("used_memory", "内存使用", fields, "bytes", ""),
		redisCheck("maxmemory", "最大内存", fields, "bytes", ""),
		redisCheck("connected_clients", "客户端连接数", fields, "", ""),
		redisCheck("evicted_keys", "驱逐键数", fields, "", ""),
	}
	details := map[string]any{
		"maxmemory_policy":           fields["maxmemory_policy"],
		"total_connections_received": atoi(fields["total_connections_received"]),
	}
	return checks, details, nil
}

func defaultRedisDialer(_ context.Context, target store.Target, password string) (redis.UniversalClient, error) {
	return redis.NewClient(&redis.Options{
		Network:      "tcp",
		Addr:         targetEndpoint(target),
		Password:     password,
		DialTimeout:  5 * time.Second,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
	}), nil
}

func redisCheck(key, label string, fields map[string]string, unit, message string) store.TargetCheck {
	return store.TargetCheck{
		Key:     key,
		Label:   label,
		Status:  "ok",
		Value:   float64(atoi(fields[key])),
		Unit:    unit,
		Message: message,
	}
}

func parseRedisInfo(raw string) map[string]string {
	fields := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, ":")
		if found {
			fields[key] = strings.TrimSpace(value)
		}
	}
	return fields
}

func atoi(value string) int64 {
	parsed, _ := strconv.ParseInt(value, 10, 64)
	return parsed
}

func targetEndpoint(target store.Target) string {
	address := strings.TrimSpace(target.Address)
	if strings.Contains(address, ":") && !strings.HasPrefix(address, "[") {
		address = "[" + address + "]"
	}
	return address + ":" + strconv.Itoa(target.Port)
}

func credentialKey(credentials Credentials, key string) (string, error) {
	if len(credentials) == 0 {
		return "", fmt.Errorf("secret key %s is required", key)
	}
	value, ok := credentials[key]
	if !ok || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("secret key %s is required", key)
	}
	return value, nil
}
