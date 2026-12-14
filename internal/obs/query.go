package obs

import (
	"fmt"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

type MetricTemplate struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Unit        string `json:"unit"`
	Description string `json:"description"`
}

func MetricTemplates() []MetricTemplate {
	return []MetricTemplate{
		{Key: "restarts", Label: "重启次数", Unit: "count", Description: "指定时间窗内工作负载容器的重启增量"},
		{Key: "cpu", Label: "CPU 使用率", Unit: "cores", Description: "Pod 容器 CPU 使用核数"},
		{Key: "memory", Label: "内存工作集", Unit: "bytes", Description: "Pod 容器内存工作集"},
		{Key: "kafka_lag", Label: "Kafka 消费延迟", Unit: "messages", Description: "消费组累计 lag"},
		{Key: "redis_memory", Label: "Redis 内存", Unit: "bytes", Description: "Redis 实例已用内存"},
		{Key: "mysql_slow_queries", Label: "MySQL 慢查询", Unit: "count", Description: "时间窗内慢查询增量"},
		{Key: "nginx_requests", Label: "Nginx 请求速率", Unit: "req/s", Description: "Nginx 每秒请求数"},
	}
}

func incidentWindow(incident store.Incident, from, to *time.Time) (time.Time, time.Time, error) {
	defaultFrom := incident.OpenedAt.Add(-IncidentWindowPad)
	defaultTo := incident.OpenedAt.Add(IncidentWindowPad)
	if incident.LastSignalAt.After(defaultTo) {
		defaultTo = incident.LastSignalAt.Add(IncidentWindowPad)
	}
	resultFrom := defaultFrom
	resultTo := defaultTo
	if from != nil {
		resultFrom = from.UTC()
	}
	if to != nil {
		resultTo = to.UTC()
	}
	if resultFrom.After(resultTo) {
		return time.Time{}, time.Time{}, InvalidQuery("from 不能晚于 to")
	}
	return resultFrom.UTC(), resultTo.UTC(), nil
}

func incidentLogQuery(incident store.Incident, pod, container string) (string, error) {
	if strings.TrimSpace(incident.Namespace) == "" {
		return "", InvalidQuery("故障缺少 namespace，无法构造日志作用域")
	}
	matchers := []string{"namespace=" + quoteLabel(incident.Namespace)}
	pod = strings.TrimSpace(pod)
	if workload := strings.TrimSpace(incident.Workload); workload != "" && pod == "" {
		matchers = append(matchers, "app="+quoteLabel(workload))
	}
	if pod != "" {
		matchers = append(matchers, "pod=~"+quoteLabel(pod))
	}
	if container = strings.TrimSpace(container); container != "" {
		matchers = append(matchers, "container="+quoteLabel(container))
	}
	return "{" + strings.Join(matchers, ",") + "}", nil
}

func incidentMetricQuery(incident store.Incident, pods []string, key string) (string, string, string, error) {
	key = strings.TrimSpace(key)
	if strings.TrimSpace(incident.Namespace) == "" {
		return "", "", "", InvalidQuery("故障缺少 namespace，无法构造指标作用域")
	}
	selector := "namespace=" + quoteLabel(incident.Namespace)
	if workload := strings.TrimSpace(incident.Workload); workload != "" && len(pods) == 0 {
		selector += ",app=" + quoteLabel(workload)
	}
	if len(pods) > 0 {
		selector += ",pod=~" + quoteLabel(strings.Join(pods, "|"))
	}
	switch key {
	case "restarts":
		return fmt.Sprintf("sum by (pod) (increase(kube_pod_container_status_restarts_total{%s}[5m]))", selector), "重启次数", "count", nil
	case "cpu":
		return fmt.Sprintf("sum by (pod) (rate(container_cpu_usage_seconds_total{%s,image!=\"\"}[2m]))", selector), "CPU 使用率", "cores", nil
	case "memory":
		return fmt.Sprintf("sum by (pod) (container_memory_working_set_bytes{%s,image!=\"\"})", selector), "内存工作集", "bytes", nil
	case "kafka_lag":
		return fmt.Sprintf("sum(kafka_consumergroup_lag{%s})", selector), "Kafka 消费延迟", "messages", nil
	case "redis_memory":
		return fmt.Sprintf("sum(redis_memory_used_bytes{%s})", selector), "Redis 内存", "bytes", nil
	case "mysql_slow_queries":
		return fmt.Sprintf("sum(increase(mysql_status_slow_queries{%s}[5m]))", selector), "MySQL 慢查询", "count", nil
	case "nginx_requests":
		return fmt.Sprintf("sum(rate(nginx_http_requests_total{%s}[2m]))", selector), "Nginx 请求速率", "req/s", nil
	default:
		return "", "", "", InvalidQuery("不支持的指标键 " + key)
	}
}

func incidentPods(detail store.IncidentDetail) []string {
	pods := make([]string, 0)
	seen := map[string]struct{}{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		pods = append(pods, value)
	}
	for _, signal := range detail.Signals {
		add(signal.Pod)
		add(signal.Labels["pod"])
	}
	return pods
}
