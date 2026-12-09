package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/store"
)

type alertmanagerPayload struct {
	Version           string              `json:"version"`
	Status            string              `json:"status"`
	Receiver          string              `json:"receiver"`
	GroupKey          string              `json:"groupKey"`
	CommonLabels      map[string]string   `json:"commonLabels"`
	CommonAnnotations map[string]string   `json:"commonAnnotations"`
	Alerts            []alertmanagerAlert `json:"alerts"`
}

type alertmanagerAlert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     string            `json:"startsAt"`
	EndsAt       string            `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL"`
	Fingerprint  string            `json:"fingerprint"`
}

func (s *server) alertmanagerWebhook(c *gin.Context) {
	var payload alertmanagerPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "Alertmanager payload 格式不正确")
		return
	}
	if len(payload.Alerts) == 0 {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "alerts": 0, "incidents": []string{}, "resolved": 0})
		return
	}

	incidentIDs := make([]string, 0, len(payload.Alerts))
	resolved := 0
	cfg := s.convergenceConfig()
	for _, alert := range payload.Alerts {
		input := alertInput(alert, cfg)
		result, err := s.ingestAlert(c.Request.Context(), input)
		if err != nil {
			writeError(c, http.StatusInternalServerError, "ingest_failed", "告警写入失败")
			return
		}
		if result.Resolved {
			resolved++
			continue
		}
		if result.Incident != nil {
			incidentIDs = append(incidentIDs, result.Incident.ID)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"alerts":    len(payload.Alerts),
		"incidents": incidentIDs,
		"resolved":  resolved,
	})
}

func (s *server) convergenceConfig() convergence.Config {
	if s.converger != nil {
		return s.converger.Config()
	}
	return convergence.DefaultConfig()
}

func (s *server) ingestAlert(ctx context.Context, alert store.AlertInput) (store.AlertIngest, error) {
	if s.converger != nil {
		return s.converger.IngestAlert(ctx, alert)
	}
	return s.repo.IngestAlert(ctx, alert)
}

func alertInput(alert alertmanagerAlert, cfg convergence.Config) store.AlertInput {
	labels := alert.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	annotations := alert.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}

	name := strings.TrimSpace(labels["alertname"])
	if name == "" {
		name = "Alert"
	}
	severity := cfg.NormalizeSeverity(labels["severity"])
	summary := strings.TrimSpace(annotations["summary"])
	message := strings.TrimSpace(annotations["description"])
	if message == "" {
		message = summary
	}
	if message == "" {
		message = name
	}
	if summary == "" {
		summary = name
	}

	namespace := strings.TrimSpace(labels["namespace"])
	workload := firstLabel(labels, "workload", "app.kubernetes.io/name", "app", "service", "job")
	node := firstLabel(labels, "node", "kubernetes_node", "instance")
	pod := strings.TrimSpace(labels["pod"])
	targetID := firstLabel(labels, "target_id", "cluster_id")

	status := strings.ToLower(strings.TrimSpace(alert.Status))
	if status != "resolved" {
		status = "firing"
	}
	fingerprint := strings.TrimSpace(alert.Fingerprint)
	if fingerprint == "" {
		fingerprint = fallbackFingerprint(labels)
	}

	return store.AlertInput{
		Fingerprint: fingerprint,
		Name:        name,
		Message:     message,
		Summary:     summary,
		Severity:    severity,
		Status:      status,
		GroupKey:    convergence.GroupKey(namespace, workload, node, name),
		Namespace:   namespace,
		Workload:    workload,
		Node:        node,
		Pod:         pod,
		TargetID:    targetID,
		Labels:      labels,
		Annotations: annotations,
		StartsAt:    parseAlertTime(alert.StartsAt),
		EndsAt:      parseAlertTime(alert.EndsAt),
		RawRef:      alert.GeneratorURL,
	}
}

func (s *server) listIncidents(c *gin.Context) {
	page, pageSize := pagination(c)
	from, err := queryTime(c, "from")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "from 必须是 RFC3339 时间")
		return
	}
	to, err := queryTime(c, "to")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "to 必须是 RFC3339 时间")
		return
	}

	statuses := queryList(c, "status")
	if !validValues(statuses, "open", "diagnosed", "closed") {
		writeError(c, http.StatusBadRequest, "invalid_request", "status 取值不合法")
		return
	}
	severities := queryList(c, "severity")
	if !validValues(severities, "critical", "warning", "info") {
		writeError(c, http.StatusBadRequest, "invalid_request", "severity 取值不合法")
		return
	}
	signalKinds := queryList(c, "signal_kind")
	if !validValues(signalKinds, "alert", "event", "finding") {
		writeError(c, http.StatusBadRequest, "invalid_request", "signal_kind 取值不合法")
		return
	}
	sources := queryList(c, "source")
	if !validValues(sources, "alertmanager", "kubernetes", "inspection") {
		writeError(c, http.StatusBadRequest, "invalid_request", "source 取值不合法")
		return
	}

	result, err := s.repo.ListIncidents(c.Request.Context(), store.IncidentFilter{
		Page:          page,
		PageSize:      pageSize,
		From:          from,
		To:            to,
		Statuses:      statuses,
		Severities:    severities,
		Namespaces:    queryList(c, "namespace"),
		Workloads:     queryList(c, "workload"),
		Nodes:         queryList(c, "node"),
		TargetID:      strings.TrimSpace(c.Query("target_id")),
		SignalKinds:   signalKinds,
		Sources:       sources,
		RootCauseTags: queryList(c, "root_cause_tag"),
		Query:         strings.TrimSpace(c.Query("q")),
		Sort:          strings.TrimSpace(c.Query("sort")),
	})
	if err != nil {
		slog.Error("list incidents", "error", err)
		writeError(c, http.StatusInternalServerError, "list_failed", "读取故障列表失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) getIncident(c *gin.Context) {
	detail, err := s.repo.GetIncident(c.Request.Context(), c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "故障不存在")
		return
	}
	if err != nil {
		slog.Error("get incident", "incident", c.Param("id"), "error", err)
		writeError(c, http.StatusInternalServerError, "read_failed", "读取故障详情失败")
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (s *server) getIncidentLogs(c *gin.Context) {
	if s.opts.Observability == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "可观测查询服务未配置")
		return
	}
	from, err := queryTime(c, "from")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "from 必须是 RFC3339 时间")
		return
	}
	to, err := queryTime(c, "to")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "to 必须是 RFC3339 时间")
		return
	}
	result, err := s.opts.Observability.QueryIncidentLogs(c.Request.Context(), c.Param("id"), obs.IncidentLogsRequest{
		From:      from,
		To:        to,
		Limit:     queryInt(c, "limit", 200),
		Pod:       strings.TrimSpace(c.Query("pod")),
		Container: strings.TrimSpace(c.Query("container")),
	})
	writeObservabilityResult(c, result, err)
}

func (s *server) getIncidentMetrics(c *gin.Context) {
	if s.opts.Observability == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "可观测查询服务未配置")
		return
	}
	from, err := queryTime(c, "from")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "from 必须是 RFC3339 时间")
		return
	}
	to, err := queryTime(c, "to")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "to 必须是 RFC3339 时间")
		return
	}
	step, err := queryDuration(c, "step")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "step 必须是 Prometheus duration，例如 30s 或 5m")
		return
	}
	result, err := s.opts.Observability.QueryIncidentMetrics(c.Request.Context(), c.Param("id"), obs.IncidentMetricsRequest{
		From:    from,
		To:      to,
		Step:    step,
		Metrics: queryList(c, "metric"),
	})
	writeObservabilityResult(c, result, err)
}

func writeObservabilityResult[T any](c *gin.Context, result T, err error) {
	var queryError *obs.QueryError
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "故障不存在")
	case errors.As(err, &queryError) && queryError.Kind == "invalid_query":
		writeError(c, http.StatusBadRequest, "invalid_query", err.Error())
	case err != nil:
		slog.Error("incident observability query failed", "error", err)
		writeError(c, http.StatusBadGateway, "observability_unavailable", err.Error())
	default:
		c.JSON(http.StatusOK, result)
	}
}

func (s *server) closeIncident(c *gin.Context) {
	var request struct {
		Conclusion string `json:"conclusion" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请填写关闭结论")
		return
	}
	if strings.TrimSpace(request.Conclusion) == "" {
		writeError(c, http.StatusBadRequest, "invalid_request", "关闭结论不能为空白")
		return
	}
	incident, err := s.repo.CloseIncident(c.Request.Context(), c.Param("id"), request.Conclusion)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "故障不存在")
		return
	case errors.Is(err, store.ErrConflict):
		writeError(c, http.StatusConflict, "invalid_state", "故障已关闭")
		return
	case err != nil:
		writeError(c, http.StatusInternalServerError, "close_failed", "关闭故障失败")
		return
	}
	c.JSON(http.StatusOK, incident)
}

type sessionTokenRequest struct {
	ConversationID string `json:"conversation_id" binding:"required"`
	UserID         string `json:"user_id" binding:"required"`
	Mode           string `json:"mode" binding:"required"`
}

func (s *server) issueSessionToken(c *gin.Context) {
	if s.opts.SessionSigner == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "会话 token 签名器未配置")
		return
	}
	var request sessionTokenRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求内容格式不正确")
		return
	}
	request.ConversationID = strings.TrimSpace(request.ConversationID)
	request.UserID = strings.TrimSpace(request.UserID)
	mode := auth.SessionMode(strings.TrimSpace(request.Mode))
	if !mode.Valid() {
		writeError(c, http.StatusBadRequest, "invalid_request", "mode 只能是 chat 或 diagnose")
		return
	}

	token, expiresAt, err := s.opts.SessionSigner.Sign(auth.SessionIdentity{
		ConversationID: request.ConversationID,
		UserID:         request.UserID,
		Mode:           mode,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "token_failed", "会话 token 签发失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"token":           token,
		"expires_at":      expiresAt.UTC().Format(time.RFC3339),
		"conversation_id": request.ConversationID,
		"user_id":         request.UserID,
		"mode":            string(mode),
	})
}

func queryList(c *gin.Context, key string) []string {
	values := c.QueryArray(key)
	result := make([]string, 0)
	seen := map[string]struct{}{}
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if _, ok := seen[part]; ok {
				continue
			}
			seen[part] = struct{}{}
			result = append(result, part)
		}
	}
	return result
}

func queryTime(c *gin.Context, key string) (*time.Time, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return nil, nil
	}
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, err
	}
	utc := value.UTC()
	return &utc, nil
}

func validValues(values []string, allowed ...string) bool {
	if len(values) == 0 {
		return true
	}
	set := make(map[string]struct{}, len(allowed))
	for _, value := range allowed {
		set[value] = struct{}{}
	}
	for _, value := range values {
		if _, ok := set[value]; !ok {
			return false
		}
	}
	return true
}

func firstLabel(labels map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(labels[key]); value != "" {
			return value
		}
	}
	return ""
}

func fallbackFingerprint(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	for _, key := range keys {
		builder.WriteString(key)
		builder.WriteByte('=')
		builder.WriteString(labels[key])
		builder.WriteByte(0)
	}
	sum := sha256.Sum256([]byte(builder.String()))
	return "alert:" + hex.EncodeToString(sum[:8])
}

func parseAlertTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	value, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	if value.Year() <= 1 {
		return time.Time{}
	}
	return value.UTC()
}
