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

func (collector *RedisCollector) Name() string {
	return "redis"
}

type redisReading struct {
	Reachable        bool
	UsedMemory       int64
	MaxMemory        int64
	ConnectedClients int64
	EvictedKeys      int64
	MaxMemoryPolicy  string
	TotalConnections int64
	MemoryUsedRatio  float64
}

func (collector *RedisCollector) Inspect(
	ctx context.Context,
	target store.Target,
	credentials Credentials,
	thresholds ThresholdResolver,
) ([]store.InspectionCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target, credentials)
	if err != nil {
		return nil, nil, err
	}
	memoryThreshold := thresholds("redis.memory_used_ratio")
	memoryStatus, memorySummary := thresholdDecision(reading.MemoryUsedRatio, memoryThreshold, "%", "内存使用率")
	memoryDetail := fmt.Sprintf("used_memory %d bytes, maxmemory %d bytes", reading.UsedMemory, reading.MaxMemory)
	connectionThreshold := thresholds("redis.connected_clients")
	connectionStatus, connectionSummary := thresholdDecision(float64(reading.ConnectedClients), connectionThreshold, "个", "客户端连接数")
	connectionDetail := fmt.Sprintf("connected_clients %d", reading.ConnectedClients)
	details := map[string]any{
		"maxmemory_policy":           reading.MaxMemoryPolicy,
		"total_connections_received": reading.TotalConnections,
	}
	checks := []store.InspectionCheck{
		inspectionCheck("redis.memory_used_ratio", "Redis 内存使用率", "redis_memory_used_ratio", memoryStatus, memorySummary, memoryDetail, reading.MemoryUsedRatio, memoryThreshold.Crit, "%", details),
		inspectionCheck("redis.connected_clients", "Redis 连接数", "redis_connected_clients", connectionStatus, connectionSummary, connectionDetail, float64(reading.ConnectedClients), connectionThreshold.Crit, "个", nil),
	}
	return checks, details, nil
}

func (collector *RedisCollector) Collect(ctx context.Context, target store.Target, credentials Credentials) ([]store.TargetCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target, credentials)
	if err != nil {
		return nil, nil, err
	}
	fields := map[string]string{
		"used_memory":       strconv.FormatInt(reading.UsedMemory, 10),
		"maxmemory":         strconv.FormatInt(reading.MaxMemory, 10),
		"connected_clients": strconv.FormatInt(reading.ConnectedClients, 10),
		"evicted_keys":      strconv.FormatInt(reading.EvictedKeys, 10),
	}
	checks := []store.TargetCheck{
		redisCheck("ping", "PING", map[string]string{"ping": "1"}, "ok", "Redis 可达"),
		redisCheck("used_memory", "内存使用", fields, "bytes", ""),
		redisCheck("maxmemory", "最大内存", fields, "bytes", ""),
		redisCheck("connected_clients", "客户端连接数", fields, "", ""),
		redisCheck("evicted_keys", "驱逐键数", fields, "", ""),
	}
	details := map[string]any{
		"maxmemory_policy":           reading.MaxMemoryPolicy,
		"total_connections_received": reading.TotalConnections,
	}
	return checks, details, nil
}

func (collector *RedisCollector) read(ctx context.Context, target store.Target, credentials Credentials) (redisReading, error) {
	password, err := credentialKey(credentials, "redis-password")
	if err != nil {
		return redisReading{}, err
	}
	client, err := collector.dialer(ctx, target, password)
	if err != nil {
		return redisReading{}, fmt.Errorf("create Redis client: %w", err)
	}
	defer func() { _ = client.Close() }()

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := client.Ping(pingCtx).Err(); err != nil {
		return redisReading{}, fmt.Errorf("Redis PING failed: %w", err)
	}

	infoCtx, cancelInfo := context.WithTimeout(ctx, 5*time.Second)
	defer cancelInfo()
	info, err := client.Info(infoCtx, "memory", "clients", "stats").Result()
	if err != nil {
		return redisReading{}, fmt.Errorf("Redis INFO failed: %w", redactError(err, credentials))
	}
	fields := parseRedisInfo(info)
	used, maximum := atoi(fields["used_memory"]), atoi(fields["maxmemory"])
	ratio := float64(0)
	if maximum > 0 {
		ratio = float64(used) / float64(maximum) * 100
	}
	return redisReading{
		Reachable:        true,
		UsedMemory:       used,
		MaxMemory:        maximum,
		ConnectedClients: atoi(fields["connected_clients"]),
		EvictedKeys:      atoi(fields["evicted_keys"]),
		MaxMemoryPolicy:  fields["maxmemory_policy"],
		TotalConnections: atoi(fields["total_connections_received"]),
		MemoryUsedRatio:  ratio,
	}, nil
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
