package obs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

const (
	DefaultTimeout     = 10 * time.Second
	MaxLogEntries      = 500
	MaxMetricPoints    = 1000
	DefaultLogLimit    = 200
	IncidentWindowPad  = 30 * time.Minute
	defaultMetricStep  = 30 * time.Second
	responseLimitBytes = 16 << 20
)

var (
	ErrNotFound        = store.ErrNotFound
	ErrInvalidQuery    = errors.New("invalid query")
	ErrUnavailable     = errors.New("observability service unavailable")
	errNoObservability = errors.New("目标未配置可观测地址")
)

type QueryError struct {
	Kind    string
	Message string
}

func (e *QueryError) Error() string {
	return e.Message
}

func InvalidQuery(message string) error {
	return &QueryError{Kind: "invalid_query", Message: message}
}

func Unavailable(message string) error {
	return &QueryError{Kind: "service_unavailable", Message: message}
}

type TargetProvider interface {
	GetTarget(ctx context.Context, id string) (store.Target, error)
	ListTargets(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error)
}

type IncidentProvider interface {
	GetIncident(ctx context.Context, id string) (store.IncidentDetail, error)
}

type Service struct {
	targets   TargetProvider
	incidents IncidentProvider
	client    *http.Client
	timeout   time.Duration
}

type Option func(*Service)

func WithTimeout(timeout time.Duration) Option {
	return func(s *Service) {
		if timeout > 0 {
			s.timeout = timeout
			s.client.Timeout = timeout
		}
	}
}

func WithHTTPClient(client *http.Client) Option {
	return func(s *Service) {
		if client != nil {
			s.client = client
			if s.timeout > 0 {
				s.client.Timeout = s.timeout
			}
		}
	}
}

func NewService(targets TargetProvider, incidents IncidentProvider, options ...Option) *Service {
	service := &Service{
		targets:   targets,
		incidents: incidents,
		client:    &http.Client{Timeout: DefaultTimeout},
		timeout:   DefaultTimeout,
	}
	for _, option := range options {
		option(service)
	}
	return service
}

type LogEntry struct {
	Timestamp time.Time         `json:"timestamp"`
	Pod       string            `json:"pod"`
	Namespace string            `json:"namespace"`
	Container string            `json:"container,omitempty"`
	Line      string            `json:"line"`
	Labels    map[string]string `json:"labels,omitempty"`
}

type LogsResult struct {
	Query     string     `json:"query"`
	From      time.Time  `json:"from"`
	To        time.Time  `json:"to"`
	Limit     int        `json:"limit"`
	Truncated bool       `json:"truncated"`
	Entries   []LogEntry `json:"entries"`
	Message   string     `json:"message,omitempty"`
}

type MetricPoint struct {
	Timestamp time.Time `json:"timestamp"`
	Value     float64   `json:"value"`
}

type MetricSeries struct {
	Key    string            `json:"key"`
	Label  string            `json:"label"`
	Unit   string            `json:"unit"`
	Points []MetricPoint     `json:"points"`
	Labels map[string]string `json:"labels,omitempty"`
}

type MetricsResult struct {
	From      time.Time      `json:"from"`
	To        time.Time      `json:"to"`
	Step      string         `json:"step"`
	Truncated bool           `json:"truncated"`
	Series    []MetricSeries `json:"series"`
	Message   string         `json:"message,omitempty"`
}

type IncidentLogsRequest struct {
	From      *time.Time
	To        *time.Time
	Limit     int
	Pod       string
	Container string
}

type IncidentMetricsRequest struct {
	From    *time.Time
	To      *time.Time
	Step    time.Duration
	Metrics []string
}

func (s *Service) QueryMetrics(
	ctx context.Context,
	targetID string,
	query string,
	from time.Time,
	to time.Time,
	step time.Duration,
) (MetricsResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return MetricsResult{}, InvalidQuery("query 必填")
	}
	if from.IsZero() || to.IsZero() {
		return MetricsResult{}, InvalidQuery("start 和 end 必填")
	}
	if from.After(to) {
		return MetricsResult{}, InvalidQuery("start 不能晚于 end")
	}
	if step <= 0 {
		return MetricsResult{}, InvalidQuery("step 必须是正数")
	}
	if int(to.Sub(from)/step)+1 > MaxMetricPoints {
		return MetricsResult{}, InvalidQuery(fmt.Sprintf(
			"时间范围过大：最多返回每个序列 %d 个点，请增大 step 或缩小范围",
			MaxMetricPoints,
		))
	}

	target, err := s.resolveTarget(ctx, targetID)
	if err != nil {
		return MetricsResult{}, err
	}
	if strings.TrimSpace(target.PrometheusURL) == "" {
		return MetricsResult{}, unavailableTarget(target.ID, "Prometheus")
	}

	values := url.Values{}
	values.Set("query", query)
	values.Set("start", strconv.FormatInt(from.Unix(), 10))
	values.Set("end", strconv.FormatInt(to.Unix(), 10))
	values.Set("step", formatPrometheusStep(step))
	payload, err := s.getJSON(ctx, endpoint(target.PrometheusURL, "/api/v1/query_range", values))
	if err != nil {
		return MetricsResult{}, err
	}

	var response prometheusResponse
	if err := json.Unmarshal(payload, &response); err != nil {
		return MetricsResult{}, Unavailable("Prometheus 返回了无法解析的结果")
	}
	if response.Status != "success" {
		return MetricsResult{}, InvalidQuery("Prometheus 拒绝了查询：" + response.Error)
	}

	series := make([]MetricSeries, 0, len(response.Data.Result))
	truncated := false
	for _, item := range response.Data.Result {
		points := make([]MetricPoint, 0, len(item.Values))
		for _, rawValue := range item.Values {
			point, parseErr := prometheusPoint(rawValue)
			if parseErr != nil {
				return MetricsResult{}, Unavailable("Prometheus 返回了无法解析的样本")
			}
			points = append(points, point)
		}
		if len(points) > MaxMetricPoints {
			points = points[:MaxMetricPoints]
			truncated = true
		}
		key := "promql"
		if name := item.Metric["__name__"]; name != "" {
			key = name
		}
		series = append(series, MetricSeries{
			Key:    key,
			Label:  key,
			Unit:   "value",
			Points: points,
			Labels: item.Metric,
		})
	}
	result := MetricsResult{From: from.UTC(), To: to.UTC(), Step: formatPrometheusStep(step), Series: series}
	if truncated {
		result.Truncated = true
		result.Message = fmt.Sprintf("结果已达指标点数上限（每序列 %d 点），已截断。", MaxMetricPoints)
	}
	return result, nil
}

func (s *Service) QueryLogs(
	ctx context.Context,
	targetID string,
	query string,
	from time.Time,
	to time.Time,
	limit int,
	namespace string,
	pod string,
	container string,
) (LogsResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return LogsResult{}, InvalidQuery("query 必填")
	}
	if from.IsZero() || to.IsZero() {
		return LogsResult{}, InvalidQuery("from 和 to 必填")
	}
	if from.After(to) {
		return LogsResult{}, InvalidQuery("from 不能晚于 to")
	}
	limit = normalizeLogLimit(limit)
	scoped, err := ScopedLogQL(query, namespace, pod, container)
	if err != nil {
		return LogsResult{}, err
	}

	target, err := s.resolveTarget(ctx, targetID)
	if err != nil {
		return LogsResult{}, err
	}
	if strings.TrimSpace(target.LokiURL) == "" {
		return LogsResult{}, unavailableTarget(target.ID, "Loki")
	}

	values := url.Values{}
	values.Set("query", scoped)
	values.Set("limit", strconv.Itoa(limit+1))
	values.Set("start", strconv.FormatInt(from.UnixNano(), 10))
	values.Set("end", strconv.FormatInt(to.UnixNano(), 10))
	values.Set("direction", "forward")
	payload, err := s.getJSON(ctx, endpoint(target.LokiURL, "/loki/api/v1/query_range", values))
	if err != nil {
		return LogsResult{}, err
	}

	var response lokiResponse
	if err := json.Unmarshal(payload, &response); err != nil {
		return LogsResult{}, Unavailable("Loki 返回了无法解析的结果")
	}
	if response.Status != "success" {
		return LogsResult{}, InvalidQuery("Loki 拒绝了查询：" + response.Error)
	}

	entries := make([]LogEntry, 0, limit)
	truncated := false
	for _, stream := range response.Data.Result {
		for _, rawValue := range stream.Values {
			entry, parseErr := lokiEntry(stream.Stream, rawValue)
			if parseErr != nil {
				return LogsResult{}, Unavailable("Loki 返回了无法解析的日志")
			}
			entries = append(entries, entry)
		}
	}
	if len(entries) > limit {
		entries = entries[:limit]
		truncated = true
	}
	result := LogsResult{
		Query:     scoped,
		From:      from.UTC(),
		To:        to.UTC(),
		Limit:     limit,
		Truncated: truncated,
		Entries:   entries,
	}
	if truncated {
		result.Message = fmt.Sprintf("结果已达日志上限（%d 条），已截断。", MaxLogEntries)
	}
	return result, nil
}

func (s *Service) QueryIncidentLogs(ctx context.Context, incidentID string, request IncidentLogsRequest) (LogsResult, error) {
	detail, err := s.getIncident(ctx, incidentID)
	if err != nil {
		return LogsResult{}, err
	}
	relatedPods := incidentPods(detail)
	scopedPod := strings.TrimSpace(request.Pod)
	if scopedPod == "" && len(relatedPods) > 0 {
		scopedPod = strings.Join(relatedPods, "|")
	}
	from, to, err := incidentWindow(detail.Incident, request.From, request.To)
	if err != nil {
		return LogsResult{}, err
	}
	query, err := incidentLogQuery(detail.Incident, scopedPod, request.Container)
	if err != nil {
		return LogsResult{}, err
	}
	return s.QueryLogs(
		ctx,
		detail.Incident.TargetID,
		query,
		from,
		to,
		request.Limit,
		"",
		"",
		"",
	)
}

func (s *Service) QueryIncidentMetrics(ctx context.Context, incidentID string, request IncidentMetricsRequest) (MetricsResult, error) {
	detail, err := s.getIncident(ctx, incidentID)
	if err != nil {
		return MetricsResult{}, err
	}
	from, to, err := incidentWindow(detail.Incident, request.From, request.To)
	if err != nil {
		return MetricsResult{}, err
	}
	step := request.Step
	if step <= 0 {
		step = defaultMetricStep
	}
	requested := request.Metrics
	if len(requested) == 0 {
		requested = []string{"restarts", "cpu", "memory"}
	}

	result := MetricsResult{From: from.UTC(), To: to.UTC(), Step: formatPrometheusStep(step), Series: []MetricSeries{}}
	for _, key := range requested {
		query, label, unit, err := incidentMetricQuery(detail.Incident, incidentPods(detail), key)
		if err != nil {
			return MetricsResult{}, err
		}
		series, truncated, err := s.queryMetricSeries(ctx, detail.Incident.TargetID, key, label, unit, query, from, to, step)
		if err != nil {
			return MetricsResult{}, err
		}
		if truncated {
			result.Truncated = true
			result.Message = fmt.Sprintf("结果已达指标点数上限（每序列 %d 点），已截断。", MaxMetricPoints)
		}
		result.Series = append(result.Series, series)
	}
	return result, nil
}

func (s *Service) queryMetricSeries(
	ctx context.Context,
	targetID, key, label, unit, query string,
	from, to time.Time,
	step time.Duration,
) (MetricSeries, bool, error) {
	result, err := s.QueryMetrics(ctx, targetID, query, from, to, step)
	if err != nil {
		return MetricSeries{}, false, err
	}
	if len(result.Series) == 0 {
		return MetricSeries{Key: key, Label: label, Unit: unit, Points: []MetricPoint{}}, false, nil
	}
	series := result.Series[0]
	series.Key = key
	series.Label = label
	series.Unit = unit
	return series, result.Truncated, nil
}

func (s *Service) getJSON(ctx context.Context, rawURL string) ([]byte, error) {
	requestCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, InvalidQuery("查询 URL 不合法")
	}
	request.Header.Set("Accept", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		if requestCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return nil, Unavailable(fmt.Sprintf("查询超时（%s）。", s.timeout))
		}
		return nil, Unavailable("可观测服务不可达：" + err.Error())
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, responseLimitBytes+1))
	if err != nil {
		return nil, Unavailable("读取可观测服务响应失败")
	}
	if len(body) > responseLimitBytes {
		return nil, Unavailable("可观测服务响应过大")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnprocessableEntity {
			return nil, InvalidQuery(fmt.Sprintf("查询被拒绝（HTTP %d）：%s", response.StatusCode, strings.TrimSpace(string(body))))
		}
		return nil, Unavailable(fmt.Sprintf("可观测服务返回 HTTP %d", response.StatusCode))
	}
	return body, nil
}

func (s *Service) resolveTarget(ctx context.Context, targetID string) (store.Target, error) {
	if s.targets == nil {
		return store.Target{}, Unavailable("目标服务未配置")
	}
	targetID = strings.TrimSpace(targetID)
	if targetID != "" {
		target, err := s.targets.GetTarget(ctx, targetID)
		if errors.Is(err, store.ErrNotFound) {
			return store.Target{}, InvalidQuery("目标不存在")
		}
		if err != nil {
			return store.Target{}, Unavailable("读取目标失败")
		}
		return target, nil
	}
	page, err := s.targets.ListTargets(ctx, store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 100})
	if err != nil {
		return store.Target{}, Unavailable("读取 cluster 目标失败")
	}
	switch {
	case len(page.Items) == 0:
		return store.Target{}, Unavailable("未配置 cluster 目标")
	case len(page.Items) > 1:
		return store.Target{}, InvalidQuery("存在多个 cluster 目标，请指定 target_id")
	default:
		return page.Items[0], nil
	}
}

func (s *Service) getIncident(ctx context.Context, id string) (store.IncidentDetail, error) {
	if s.incidents == nil {
		return store.IncidentDetail{}, Unavailable("故障服务未配置")
	}
	detail, err := s.incidents.GetIncident(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.IncidentDetail{}, store.ErrNotFound
	}
	if err != nil {
		return store.IncidentDetail{}, Unavailable("读取故障失败")
	}
	return detail, nil
}

func ScopedLogQL(query, namespace, pod, container string) (string, error) {
	namespace = strings.TrimSpace(namespace)
	pod = strings.TrimSpace(pod)
	container = strings.TrimSpace(container)
	if namespace == "" && pod == "" && container == "" {
		return query, nil
	}
	start := strings.Index(query, "{")
	end := strings.LastIndex(query, "}")
	if start != 0 || end <= start {
		return "", InvalidQuery("带 namespace/pod/container 过滤时，LogQL 必须以流选择器开头")
	}
	selector := strings.TrimSpace(query[start+1 : end])
	if selector != "" && strings.Contains(selector, "}") {
		return "", InvalidQuery("LogQL 流选择器不合法")
	}
	constraints := make([]string, 0, 3)
	if namespace != "" {
		constraints = append(constraints, fmt.Sprintf("namespace=%s", quoteLabel(namespace)))
	}
	if pod != "" {
		constraints = append(constraints, fmt.Sprintf("pod=%s", quoteLabel(pod)))
	}
	if container != "" {
		constraints = append(constraints, fmt.Sprintf("container=%s", quoteLabel(container)))
	}
	separator := ""
	if selector != "" && !strings.HasSuffix(selector, ",") {
		separator = ","
	}
	selector += separator + strings.Join(constraints, ",")
	return "{" + selector + "}" + query[end+1:], nil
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

func normalizeLogLimit(limit int) int {
	if limit <= 0 {
		return DefaultLogLimit
	}
	if limit > MaxLogEntries {
		return MaxLogEntries
	}
	return limit
}

func unavailableTarget(targetID, service string) error {
	return Unavailable(fmt.Sprintf("目标 %s 未配置 %s 地址。", targetID, service))
}

func endpoint(base, path string, values url.Values) string {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.Path = strings.TrimSuffix(parsed.Path, "/") + path
	parsed.RawQuery = values.Encode()
	return parsed.String()
}

func formatPrometheusStep(step time.Duration) string {
	if step < time.Second {
		return strconv.FormatInt(int64(step/time.Millisecond), 10) + "ms"
	}
	return strconv.FormatInt(int64(step/time.Second), 10) + "s"
}

func quoteLabel(value string) string {
	escaped := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n").Replace(value)
	return `"` + escaped + `"`
}

func prometheusPoint(values []any) (MetricPoint, error) {
	if len(values) != 2 {
		return MetricPoint{}, errors.New("invalid sample")
	}
	var seconds float64
	switch rawTimestamp := values[0].(type) {
	case string:
		parsed, err := strconv.ParseFloat(rawTimestamp, 64)
		if err != nil {
			return MetricPoint{}, errors.New("invalid timestamp")
		}
		seconds = parsed
	case float64:
		seconds = rawTimestamp
	default:
		return MetricPoint{}, errors.New("invalid timestamp")
	}
	valueText, ok := values[1].(string)
	if !ok {
		return MetricPoint{}, errors.New("invalid value")
	}
	value, err := strconv.ParseFloat(valueText, 64)
	if err != nil {
		return MetricPoint{}, errors.New("invalid value")
	}
	return MetricPoint{
		Timestamp: time.UnixMilli(int64(math.Round(seconds * 1000))).UTC(),
		Value:     value,
	}, nil
}

func lokiEntry(stream map[string]string, values []any) (LogEntry, error) {
	if len(values) < 2 {
		return LogEntry{}, errors.New("invalid log entry")
	}
	nanos, err := strconv.ParseInt(values[0].(string), 10, 64)
	if err != nil {
		return LogEntry{}, errors.New("invalid log timestamp")
	}
	line, ok := values[1].(string)
	if !ok {
		return LogEntry{}, errors.New("invalid log line")
	}
	return LogEntry{
		Timestamp: time.Unix(nanos/1_000_000_000, nanos%1_000_000_000).UTC(),
		Pod:       stream["pod"],
		Namespace: stream["namespace"],
		Container: stream["container"],
		Line:      line,
		Labels:    stream,
	}, nil
}

type prometheusResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Values [][]any           `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

type lokiResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		Result []struct {
			Stream map[string]string `json:"stream"`
			Values [][]any           `json:"values"`
		} `json:"result"`
	} `json:"data"`
}
