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

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/incidents"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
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
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	target, err := service.DefaultAlertIngressTarget(c.Request.Context())
	if errors.Is(err, targets.ErrAlertIngressTargetAmbiguous) {
		writeError(c, http.StatusConflict, "target_required", "存在多个 cluster 目标，请使用目标专属告警入站路径")
		return
	}
	if err != nil {
		writeError(c, http.StatusServiceUnavailable, "target_unavailable", "没有可用的 cluster 目标")
		return
	}
	s.ingestAlertmanagerWebhook(c, target.ID)
}

func (s *server) targetAlertmanagerWebhook(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	token := bearerTokenFromRequest(c.Request)
	if token == "" {
		token = strings.TrimSpace(c.GetHeader("X-Alert-Webhook-Token"))
	}
	target, err := service.AuthenticateAlertIngress(c.Request.Context(), c.Param("targetId"), token)
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, targets.ErrInvalidAlertIngress) {
		writeError(c, http.StatusUnauthorized, "invalid_ingress", "告警入站路径或凭据无效")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "ingress_failed", "校验告警入站凭据失败")
		return
	}
	s.ingestAlertmanagerWebhook(c, target.ID)
}

func bearerTokenFromRequest(request *http.Request) string {
	header := strings.TrimSpace(request.Header.Get("Authorization"))
	if len(header) < 7 || !strings.EqualFold(header[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(header[7:])
}

func (s *server) ingestAlertmanagerWebhook(c *gin.Context, targetID string) {
	var payload alertmanagerPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "Alertmanager payload 格式不正确")
		return
	}
	if len(payload.Alerts) == 0 {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "target_id": targetID, "alerts": 0, "incidents": []string{}, "resolved": 0})
		return
	}

	incidentIDs := make([]string, 0, len(payload.Alerts))
	resolved := 0
	cfg := s.convergenceConfig()
	for _, alert := range payload.Alerts {
		input := alertInput(alert, cfg, targetID)
		result, err := s.ingestAlert(c.Request.Context(), input)
		if err != nil {
			slog.Error("ingest alertmanager alert",
				"target", targetID,
				"alert", input.Name,
				"fingerprint", input.Fingerprint,
				"error", err,
			)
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
		"target_id": targetID,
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
		return s.converger.SubmitSignal(ctx, convergence.NewAlertSignal(alert))
	}
	return store.AlertIngest{}, errors.New("convergence service is required")
}

func alertInput(alert alertmanagerAlert, cfg convergence.Config, targetID string) store.AlertInput {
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
	targetID = strings.TrimSpace(targetID)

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
		GroupKey:    convergence.GroupKey(targetID, namespace, workload, node, name),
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
	if !validValues(statuses, incidents.StatusOpen, incidents.StatusDiagnosed, incidents.StatusClosed) {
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
		SeverityOrder: s.convergenceConfig().SeverityOrder,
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
		Conclusion         string `json:"conclusion" binding:"required"`
		DiagnosisConfirmed *bool  `json:"diagnosis_confirmed"`
		DiagnosisNote      string `json:"diagnosis_note"`
		KnowledgeUseful    []struct {
			EntryID string `json:"entry_id"`
			Source  string `json:"source"`
			Useful  bool   `json:"useful"`
		} `json:"knowledge_useful"`
		GenerateCaseDraft bool `json:"generate_case_draft"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请填写关闭结论")
		return
	}
	if strings.TrimSpace(request.Conclusion) == "" {
		writeError(c, http.StatusBadRequest, "invalid_request", "关闭结论不能为空白")
		return
	}
	feedback := make([]store.KnowledgeFeedback, 0, len(request.KnowledgeUseful))
	for _, item := range request.KnowledgeUseful {
		entryID := strings.TrimSpace(item.EntryID)
		source := strings.TrimSpace(item.Source)
		if entryID == "" || (source != "rule" && source != "agent_search") {
			writeError(c, http.StatusBadRequest, "invalid_request", "知识反馈必须包含 entry_id 与 rule/agent_search 来源")
			return
		}
		feedback = append(feedback, store.KnowledgeFeedback{
			EntryID: entryID,
			Source:  source,
			Useful:  item.Useful,
		})
	}
	incident, err := s.repo.CloseIncidentWithFeedback(c.Request.Context(), c.Param("id"), request.Conclusion, store.CloseIncidentFeedback{
		DiagnosisConfirmed: request.DiagnosisConfirmed,
		DiagnosisNote:      request.DiagnosisNote,
		KnowledgeUseful:    feedback,
	})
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
	if err := s.knowledge.IndexClosedIncident(c.Request.Context(), incident.ID); err != nil {
		slog.Error("index closed incident corpus", "incident", incident.ID, "error", err)
	}
	if request.GenerateCaseDraft {
		detail, detailErr := s.repo.GetIncident(c.Request.Context(), incident.ID)
		if detailErr == nil {
			if _, draftErr := s.knowledge.CreateCaseDraft(c.Request.Context(), detail, store.KnowledgeInput{
				CreatedBy: "",
				Scope:     store.ScopeRef{TargetID: incident.TargetID},
			}); draftErr != nil {
				slog.Error("generate incident case draft", "incident", incident.ID, "error", draftErr)
			}
		} else {
			slog.Error("read closed incident for case draft", "incident", incident.ID, "error", detailErr)
		}
	}
	c.JSON(http.StatusOK, incident)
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
