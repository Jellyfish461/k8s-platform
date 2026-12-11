package inspection

import (
	"context"
	"fmt"

	"k8s-platform/internal/middleware"
	"k8s-platform/internal/store"
)

type Collector interface {
	Collect(ctx context.Context, target store.Target) ([]store.TargetCheck, map[string]any, error)
}

type CheckFunc func(
	target store.Target,
	cfg Config,
	threshold store.InspectionThreshold,
	raw []store.TargetCheck,
	details map[string]any,
	collectErr error,
) ([]store.InspectionCheck, error)

type Registry struct {
	collector Collector
	checks    map[string]CheckFunc
}

func NewRegistry(collector Collector) *Registry {
	registry := &Registry{collector: collector, checks: make(map[string]CheckFunc)}
	for target, check := range map[string]CheckFunc{
		"redis": redisChecks,
		"kafka": kafkaChecks,
		"mysql": mysqlChecks,
		"nginx": nginxChecks,
	} {
		registry.Register(target, check)
	}
	return registry
}

func (r *Registry) Register(targetType string, check CheckFunc) {
	if targetType == "" || check == nil {
		return
	}
	r.checks[targetType] = check
}

func (r *Registry) Types() []string {
	types := make([]string, 0, len(r.checks))
	for target := range r.checks {
		types = append(types, target)
	}
	return types
}

func (r *Registry) Evaluate(ctx context.Context, target store.Target, cfg Config) ([]store.InspectionCheck, error) {
	check, ok := r.checks[target.Type]
	if !ok {
		return nil, fmt.Errorf("no inspection checks registered for %s", target.Type)
	}
	if r.collector == nil {
		return check(target, cfg, cfg.Threshold(target.Type), nil, nil, middleware.ErrNotConfigured)
	}
	rawChecks, details, err := r.collector.Collect(ctx, target)
	return check(target, cfg, cfg.Threshold(target.Type), rawChecks, details, err)
}

func redisChecks(
	_ store.Target,
	cfg Config,
	_ store.InspectionThreshold,
	raw []store.TargetCheck,
	details map[string]any,
	collectErr error,
) ([]store.InspectionCheck, error) {
	values := rawValues(raw, "used_memory", "maxmemory", "connected_clients")
	used, maximum, connections := values["used_memory"], values["maxmemory"], values["connected_clients"]

	ratio := float64(0)
	if maximum > 0 {
		ratio = used / maximum * 100
	}
	memoryThreshold := cfg.Threshold("redis.memory_used_ratio")
	memoryStatus, memorySummary := thresholdDecision(ratio, memoryThreshold, "%", "内存使用率")
	memoryDetail := fmt.Sprintf("used_memory %.0f bytes, maxmemory %.0f bytes", used, maximum)
	if collectErr != nil {
		memoryStatus, memorySummary, memoryDetail = collectorFailure(collectErr)
	}

	connectionThreshold := cfg.Threshold("redis.connected_clients")
	connectionStatus, connectionSummary := thresholdDecision(connections, connectionThreshold, "个", "客户端连接数")
	connectionDetail := fmt.Sprintf("connected_clients %.0f", connections)
	if collectErr != nil {
		connectionStatus, connectionSummary, connectionDetail = collectorFailure(collectErr)
	}

	return []store.InspectionCheck{
		inspectionCheck("redis.memory_used_ratio", "Redis 内存使用率", "redis_memory_used_ratio", memoryStatus, memorySummary, memoryDetail, &ratio, &memoryThreshold.Crit, "%", details),
		inspectionCheck("redis.connected_clients", "Redis 连接数", "redis_connected_clients", connectionStatus, connectionSummary, connectionDetail, &connections, &connectionThreshold.Crit, "个", nil),
	}, nil
}

func kafkaChecks(
	_ store.Target,
	cfg Config,
	_ store.InspectionThreshold,
	raw []store.TargetCheck,
	details map[string]any,
	collectErr error,
) ([]store.InspectionCheck, error) {
	lag := rawValue(raw, "consumer_group_lag")
	threshold := cfg.Threshold("kafka.consumer_group_lag")
	status, summary := thresholdDecision(lag, threshold, "条", "消费组总延迟")
	detail := fmt.Sprintf("total_lag %.0f", lag)
	if collectErr != nil {
		status, summary, detail = collectorFailure(collectErr)
	}
	underReplicated := rawValue(raw, "under_replicated_partitions")
	replicaThreshold := cfg.Threshold("kafka.under_replicated_partitions")
	replicaStatus, replicaSummary := thresholdDecision(underReplicated, replicaThreshold, "个", "未同步副本分区")
	replicaDetail := fmt.Sprintf("under_replicated_partitions %.0f", underReplicated)
	if collectErr != nil {
		replicaStatus, replicaSummary, replicaDetail = collectorFailure(collectErr)
	}
	return []store.InspectionCheck{
		inspectionCheck("kafka.consumer_group_lag", "Kafka 消费延迟", "kafka_consumer_group_lag", status, summary, detail, &lag, &threshold.Crit, "条", details),
		inspectionCheck(
			"kafka.under_replicated_partitions", "Kafka 未同步副本分区", "kafka_under_replicated_partitions",
			replicaStatus, replicaSummary, replicaDetail, &underReplicated, &replicaThreshold.Crit, "个", details,
		),
	}, nil
}

func mysqlChecks(
	_ store.Target,
	cfg Config,
	_ store.InspectionThreshold,
	raw []store.TargetCheck,
	details map[string]any,
	collectErr error,
) ([]store.InspectionCheck, error) {
	count := 0.0
	statements, _ := details["top_statements"].([]map[string]any)
	for _, statement := range statements {
		if seconds, _ := statement["avg_seconds"].(float64); seconds >= 1 {
			count++
		}
	}
	threshold := cfg.Threshold("mysql.slow_query_count")
	status, summary := thresholdDecision(count, threshold, "条", "平均耗时超过 1 秒的语句")
	detail := fmt.Sprintf("top_statements %d", len(statements))
	connections := rawValue(raw, "connected_threads")
	connectionThreshold := cfg.Threshold("mysql.connected_threads")
	connectionStatus, connectionSummary := thresholdDecision(connections, connectionThreshold, "个", "当前连接数")
	connectionDetail := fmt.Sprintf("threads_connected %.0f", connections)
	if collectErr != nil {
		status, summary, detail = collectorFailure(collectErr)
		connectionStatus, connectionSummary, connectionDetail = collectorFailure(collectErr)
	}
	return []store.InspectionCheck{
		inspectionCheck("mysql.slow_query_count", "MySQL 慢查询", "mysql_slow_query_count", status, summary, detail, &count, &threshold.Crit, "条", map[string]any{"top_statements": statements}),
		inspectionCheck("mysql.connected_threads", "MySQL 连接数", "mysql_connected_threads", connectionStatus, connectionSummary, connectionDetail, &connections, &connectionThreshold.Crit, "个", details),
	}, nil
}

func nginxChecks(
	_ store.Target,
	_ Config,
	_ store.InspectionThreshold,
	raw []store.TargetCheck,
	details map[string]any,
	collectErr error,
) ([]store.InspectionCheck, error) {
	observed := rawValue(raw, "nginx_t")
	status := rawStatus(raw, "nginx_t")
	summary := rawMessage(raw, "nginx_t")
	detail := "nginx 配置校验完成"
	if collectErr != nil {
		status, summary, detail = collectorFailure(collectErr)
		observed = 0
	}
	zero := float64(0)
	return []store.InspectionCheck{
		inspectionCheck("nginx.config", "Nginx 配置校验", "nginx_config_test", status, summary, detail, &observed, &zero, "", map[string]any{"nginx_t": details["nginx_t"]}),
	}, nil
}

func inspectionCheck(
	key, name, metric, status, summary, detail string,
	observed, threshold *float64,
	unit string,
	details map[string]any,
) store.InspectionCheck {
	return store.InspectionCheck{
		Key:       key,
		Name:      name,
		Status:    status,
		Summary:   summary,
		Detail:    detail,
		Metric:    metric,
		Observed:  observed,
		Threshold: threshold,
		Unit:      unit,
		Details:   details,
	}
}

func rawValue(raw []store.TargetCheck, key string) float64 {
	for _, check := range raw {
		if check.Key == key {
			return check.Value
		}
	}
	return 0
}

func rawValues(raw []store.TargetCheck, keys ...string) map[string]float64 {
	values := make(map[string]float64, len(keys))
	for _, key := range keys {
		values[key] = rawValue(raw, key)
	}
	return values
}

func rawStatus(raw []store.TargetCheck, key string) string {
	for _, check := range raw {
		if check.Key == key {
			return check.Status
		}
	}
	return "crit"
}

func rawMessage(raw []store.TargetCheck, key string) string {
	for _, check := range raw {
		if check.Key == key && check.Message != "" {
			return check.Message
		}
	}
	return "nginx -t 执行失败"
}

func thresholdDecision(observed float64, threshold store.InspectionThreshold, unit, label string) (string, string) {
	value := formatObserved(observed, unit)
	switch {
	case observed >= threshold.Crit && threshold.Crit > 0:
		return "crit", fmt.Sprintf("%s %s，达到 crit 阈值 %.0f", label, value, threshold.Crit)
	case observed >= threshold.Warn && threshold.Warn > 0:
		return "warn", fmt.Sprintf("%s %s，超过 warn 阈值 %.0f", label, value, threshold.Warn)
	default:
		return "ok", fmt.Sprintf("%s %s", label, value)
	}
}

func formatObserved(value float64, unit string) string {
	if unit == "%" {
		return fmt.Sprintf("%.1f%%", value)
	}
	return fmt.Sprintf("%.0f%s", value, unit)
}

func collectorFailure(err error) (string, string, string) {
	message := "采集失败"
	if err != nil {
		message = err.Error()
	}
	return "crit", message, message
}
