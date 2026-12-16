package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/remediation"
	"k8s-platform/internal/store"
)

type conversationRequest struct {
	Title       string             `json:"title"`
	Mode        string             `json:"mode"`
	PageContext *store.PageContext `json:"page_context"`
	Scope       *store.Scope       `json:"scope"`
}

type createRunRequest struct {
	ConversationID string             `json:"conversation_id"`
	Mode           string             `json:"mode" binding:"required"`
	Prompt         string             `json:"prompt" binding:"required"`
	PageContext    *store.PageContext `json:"page_context"`
	Scope          *store.Scope       `json:"scope"`
	IncidentID     string             `json:"incident_id"`
}

type eventEnvelope struct {
	RunID string          `json:"run_id"`
	Seq   int64           `json:"seq"`
	At    string          `json:"at"`
	Type  string          `json:"type"`
	Data  json.RawMessage `json:"data"`
}

type toolStartedData struct {
	ToolCallID       string          `json:"tool_call_id"`
	Tool             string          `json:"tool"`
	Params           json.RawMessage `json:"params"`
	Status           string          `json:"status"`
	Risk             string          `json:"risk"`
	RequiresApproval bool            `json:"requires_approval"`
}

type toolFinishedData struct {
	ToolCallID       string          `json:"tool_call_id"`
	Tool             string          `json:"tool"`
	Params           json.RawMessage `json:"params"`
	Status           string          `json:"status"`
	Summary          string          `json:"summary"`
	OperationID      string          `json:"operation_id"`
	Error            string          `json:"error"`
	RequiresApproval bool            `json:"requires_approval"`
}

type messageDeltaData struct {
	MessageID string `json:"message_id"`
	Delta     string `json:"delta"`
}

type runStatusData struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type runCompletedData struct {
	Message        *store.Message        `json:"message"`
	Diagnosis      *store.Diagnosis      `json:"diagnosis,omitempty"`
	Contract       json.RawMessage       `json:"contract,omitempty"`
	ResearchOutput *store.ResearchOutput `json:"research_output,omitempty"`
	Research       *store.ResearchNote   `json:"research,omitempty"`
	StepsTaken     json.RawMessage       `json:"steps_taken,omitempty"`
	Summary        string                `json:"summary"`
}

type diagnosisContract struct {
	RootCauses  []store.RootCauseCandidate `json:"root_causes"`
	Remediation []store.Remediation        `json:"remediation"`
	Summary     string                     `json:"summary"`
}

type runAbortedData struct {
	Reason string `json:"reason"`
}

type runFailedData struct {
	Error     string `json:"error"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

type agentEventEnvelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func pageContextForScope(page *store.PageContext, scope store.Scope) *store.PageContext {
	if page == nil {
		return nil
	}
	normalized := *page
	normalized.TargetID = scope.TargetID
	normalized.IncidentID = scope.IncidentID
	return &normalized
}

func applyResolvedScope(request createRunRequest, scope store.Scope) createRunRequest {
	request.IncidentID = scope.IncidentID
	request.Scope = &scope
	request.PageContext = pageContextForScope(request.PageContext, scope)
	return request
}

func (s *server) buildAgentRunContext(ctx context.Context, request createRunRequest) *agentclient.RunContext {
	pageContext := request.PageContext
	if request.Scope != nil {
		pageContext = pageContextForScope(pageContext, *request.Scope)
	}
	runContext := &agentclient.RunContext{
		PageContext: pageContext,
		Scope:       request.Scope,
	}
	runContext.RemediationDefinitions = remediation.Catalog()

	incidents, err := s.repo.ListIncidents(ctx, store.IncidentFilter{Page: 1, PageSize: 100})
	if err == nil {
		namespaceSet := make(map[string]struct{}, len(incidents.Items))
		runContext.Namespaces = make([]string, 0)
		for _, incident := range incidents.Items {
			if incident.Namespace == "" {
				continue
			}
			if _, ok := namespaceSet[incident.Namespace]; ok {
				continue
			}
			namespaceSet[incident.Namespace] = struct{}{}
			runContext.Namespaces = append(runContext.Namespaces, incident.Namespace)
		}
	}

	incidentID := request.IncidentID
	if request.Scope != nil {
		incidentID = request.Scope.IncidentID
	} else if incidentID == "" && pageContext != nil {
		incidentID = pageContext.IncidentID
	}
	var incidentDetail *store.IncidentDetail
	if incidentID != "" {
		detail, err := s.repo.GetIncident(ctx, incidentID)
		if err == nil {
			incidentDetail = &detail
			incidentPrompt := &agentclient.IncidentPrompt{
				ID:            detail.Incident.ID,
				Title:         detail.Incident.Title,
				Status:        detail.Incident.Status,
				Severity:      detail.Incident.Severity,
				Namespace:     detail.Incident.Namespace,
				Workload:      detail.Incident.Workload,
				Node:          detail.Incident.Node,
				TargetName:    detail.Incident.TargetName,
				Summary:       detail.Incident.Summary,
				Signals:       incidentSignalPrompt(detail.Signals),
				RuleDiagnosis: incidentRuleDiagnosisPrompt(detail.Diagnoses),
				Diagnoses:     incidentDiagnosesPrompt(detail.Diagnoses),
				Operations:    incidentOperationsPrompt(detail.Operations),
				Timeline:      incidentTimelinePrompt(detail.Timeline),
				Changes:       s.agentIncidentChanges(ctx, detail, request.Scope),
			}
			if incidentPrompt.RuleDiagnosis != nil && len(incidentPrompt.RuleDiagnosis.KBRefs) > 0 {
				sopBodies, refErr := s.repo.ListKnowledgeEntriesByIDs(ctx, incidentPrompt.RuleDiagnosis.KBRefs)
				if refErr == nil {
					targetID := strings.TrimSpace(detail.Incident.TargetID)
					environment := s.knowledgeEnvironment(ctx, targetID, "")
					sopByRef := make(map[string]store.KnowledgeEntry, len(sopBodies))
					for _, sop := range sopBodies {
						sopByRef[sop.ID] = sop
					}
					incidentPrompt.KnowledgeRefs = make([]agentclient.KnowledgePrompt, 0, len(sopBodies))
					visibleRefs := make([]string, 0, len(sopBodies))
					for _, ref := range incidentPrompt.RuleDiagnosis.KBRefs {
						if sop, found := sopByRef[ref]; found && sop.Scope.Matches(targetID, environment) {
							incidentPrompt.KnowledgeRefs = append(incidentPrompt.KnowledgeRefs, agentclient.KnowledgePrompt{
								Ref:  ref,
								Body: knowledge.TruncatePromptBody(sop.Body),
							})
							visibleRefs = append(visibleRefs, ref)
						}
					}
					_ = s.repo.RecordIncidentKnowledgeRefs(ctx, incidentID, visibleRefs, "rule")
				}
			}
			if len(detail.ResearchNotes) > 0 {
				latest := detail.ResearchNotes[0]
				incidentPrompt.ResearchNotes = []agentclient.ResearchPrompt{{
					ID:       latest.ID,
					Summary:  latest.Summary,
					Findings: latest.Findings,
				}}
			}
			runContext.Incident = incidentPrompt
		}
	}
	targetID := ""
	if request.Scope != nil {
		targetID = strings.TrimSpace(request.Scope.TargetID)
	}
	if targetID == "" && incidentDetail != nil {
		targetID = strings.TrimSpace(incidentDetail.Incident.TargetID)
	}
	if targetID == "" && pageContext != nil {
		targetID = strings.TrimSpace(pageContext.TargetID)
	}
	targets, targetErr := s.opts.Targets.List(ctx, store.TargetFilter{Page: 1, PageSize: 100})
	if targetErr == nil {
		selectedTargets := scopeRelatedTargets(targets.Items, targetID)
		runContext.Targets = make([]agentclient.TargetPrompt, 0, len(selectedTargets))
		for _, target := range selectedTargets {
			prompt := agentclient.TargetPrompt{
				ID:      target.ID,
				Name:    target.Name,
				Kind:    target.Kind,
				Type:    target.Type,
				Status:  target.Status,
				Profile: target.Profile,
			}
			if s.opts.Situational != nil {
				if card, cardErr := s.opts.Situational.Card(ctx, target.ID); cardErr == nil {
					prompt.Card = &card
				}
			}
			runContext.Targets = append(runContext.Targets, prompt)
		}
		incidentTargetID := ""
		if incidentDetail != nil {
			incidentTargetID = strings.TrimSpace(incidentDetail.Incident.TargetID)
		}
		runContext.MetricCatalog = metricTemplatesForTargets(targets.Items, incidentTargetID, targetID)
	}
	return runContext
}

func scopeRelatedTargets(targets []store.Target, currentID string) []store.Target {
	currentID = strings.TrimSpace(currentID)
	if currentID == "" {
		return targets
	}
	var current *store.Target
	for index := range targets {
		if targets[index].ID == currentID {
			current = &targets[index]
			break
		}
	}
	if current == nil {
		return nil
	}
	if current.Kind == "middleware" {
		selected := make([]store.Target, 0, 2)
		clusterID := strings.TrimSpace(current.ClusterID)
		for _, target := range targets {
			if target.ID == clusterID {
				selected = append(selected, target)
				break
			}
		}
		selected = append(selected, *current)
		return selected
	}
	clusterID := current.ID
	selected := make([]store.Target, 0, 4)
	for _, target := range targets {
		if target.ID == clusterID || (target.Kind == "middleware" && target.ClusterID == clusterID) {
			selected = append(selected, target)
		}
	}
	return selected
}

func metricTemplatesForTargets(targets []store.Target, incidentTargetID, scopeTargetID string) []agentclient.MetricTemplate {
	wantedType := ""
	for _, wantedID := range []string{incidentTargetID, scopeTargetID} {
		if strings.TrimSpace(wantedID) == "" {
			continue
		}
		for _, target := range targets {
			if target.ID == wantedID {
				wantedType = strings.ToLower(strings.TrimSpace(target.Type))
				if wantedType == "" && target.Kind == "cluster" {
					wantedType = "cluster"
				}
				break
			}
		}
		if wantedType != "" {
			break
		}
	}
	allowed := map[string]struct{}{}
	switch wantedType {
	case "redis":
		allowed["redis_memory"] = struct{}{}
	case "kafka":
		allowed["kafka_lag"] = struct{}{}
	case "mysql":
		allowed["mysql_slow_queries"] = struct{}{}
	case "nginx":
		allowed["nginx_requests"] = struct{}{}
	case "cluster":
		allowed["restarts"] = struct{}{}
		allowed["cpu"] = struct{}{}
		allowed["memory"] = struct{}{}
	}
	templates := obs.MetricTemplates()
	if len(allowed) == 0 {
		return nil
	}
	result := make([]agentclient.MetricTemplate, 0, len(allowed))
	for _, metric := range templates {
		if _, ok := allowed[metric.Key]; ok {
			result = append(result, agentclient.MetricTemplate(metric))
		}
	}
	return result
}

func (s *server) agentIncidentChanges(
	ctx context.Context,
	detail store.IncidentDetail,
	scope *store.Scope,
) []agentclient.ChangePrompt {
	targetID := strings.TrimSpace(detail.Incident.TargetID)
	if targetID == "" && scope != nil {
		targetID = strings.TrimSpace(scope.TargetID)
	}
	if targetID != "" && s.opts.Targets != nil {
		if target, err := s.opts.Targets.Get(ctx, targetID); err == nil && target.Kind == "middleware" {
			targetID = strings.TrimSpace(target.ClusterID)
		}
	}
	namespace := strings.TrimSpace(detail.Incident.Namespace)
	workload := strings.TrimSpace(detail.Incident.Workload)
	node := strings.TrimSpace(detail.Incident.Node)
	recent := make([]store.ChangeEvent, 0)
	if targetID != "" && (namespace != "" || workload != "" || node != "") {
		now := time.Now().UTC()
		filter := store.ChangeFilter{
			TargetID: targetID,
			From:     now.Add(-time.Hour),
			To:       now,
			Limit:    50,
		}
		if workload != "" {
			filter.Namespace = namespace
			filter.Workload = workload
		} else if node != "" {
			filter.Limit = 500
		} else {
			filter.Namespace = namespace
		}
		if page, err := s.repo.ListChanges(ctx, filter); err == nil {
			for _, change := range page.Items {
				if workload == "" && node != "" &&
					(!strings.EqualFold(strings.TrimSpace(change.ObjectKind), "node") ||
						strings.TrimSpace(change.Name) != node) {
					continue
				}
				recent = append(recent, change)
				if len(recent) == 50 {
					break
				}
			}
		}
	}
	changes := make([]store.ChangeEvent, 0, len(recent)+len(detail.Changes))
	seen := make(map[string]struct{}, len(recent)+len(detail.Changes))
	for _, change := range append(recent, detail.Changes...) {
		if _, exists := seen[change.ID]; exists {
			continue
		}
		seen[change.ID] = struct{}{}
		changes = append(changes, change)
	}
	return incidentChangePrompts(changes)
}

func incidentChangePrompts(changes []store.ChangeEvent) []agentclient.ChangePrompt {
	result := make([]agentclient.ChangePrompt, 0, len(changes))
	for _, change := range changes {
		result = append(result, agentclient.ChangePrompt{
			ID:         change.ID,
			Kind:       change.Kind,
			ObjectKind: change.ObjectKind,
			Namespace:  change.Namespace,
			Name:       change.Name,
			ChangeType: change.ChangeType,
			Summary:    change.Summary,
			Actor:      change.Actor,
			OccurredAt: change.OccurredAt.UTC().Format(time.RFC3339),
			Labels:     change.Labels,
		})
	}
	return result
}

func (s *server) resolveScope(
	ctx context.Context,
	explicit *store.Scope,
	page *store.PageContext,
	conversation *store.Conversation,
	incidentID string,
) (store.Scope, error) {
	var pageTarget, explicitTarget, explicitNamespace string
	if page != nil {
		pageTarget = strings.TrimSpace(page.TargetID)
	}
	if explicit != nil {
		explicitTarget = strings.TrimSpace(explicit.TargetID)
		explicitNamespace = strings.TrimSpace(explicit.Namespace)
	}
	requestedIncidentID := strings.TrimSpace(incidentID)
	if page != nil && strings.TrimSpace(page.IncidentID) != "" {
		requestedIncidentID = strings.TrimSpace(page.IncidentID)
	}
	if explicit != nil && strings.TrimSpace(explicit.IncidentID) != "" {
		requestedIncidentID = strings.TrimSpace(explicit.IncidentID)
	}
	var savedTarget, savedNamespace, savedIncidentID string
	if conversation != nil && conversation.Scope != nil {
		savedTarget = strings.TrimSpace(conversation.Scope.TargetID)
		savedNamespace = strings.TrimSpace(conversation.Scope.Namespace)
		savedIncidentID = strings.TrimSpace(conversation.Scope.IncidentID)
	}
	if requestedIncidentID == "" {
		requestedIncidentID = savedIncidentID
	}
	var incident *store.IncidentDetail
	if requestedIncidentID != "" {
		detail, err := s.repo.GetIncident(ctx, requestedIncidentID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return store.Scope{}, fmt.Errorf("读取故障作用域失败")
		}
		if err == nil {
			incident = &detail
		}
	}
	scope := store.Scope{}
	for _, candidate := range []string{pageTarget, explicitTarget} {
		if candidate != "" {
			scope.TargetID = candidate
			break
		}
	}
	if scope.TargetID == "" && incident != nil {
		scope.TargetID = strings.TrimSpace(incident.Incident.TargetID)
	}
	if scope.TargetID == "" {
		scope.TargetID = savedTarget
	}
	if scope.TargetID == "" && s.opts.Targets != nil {
		clusters, err := s.opts.Targets.List(ctx, store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 2})
		if err == nil && clusters.Total == 1 && len(clusters.Items) == 1 {
			scope.TargetID = clusters.Items[0].ID
		}
	}
	if scope.TargetID != "" && s.opts.Targets != nil {
		target, err := s.opts.Targets.Get(ctx, scope.TargetID)
		if errors.Is(err, store.ErrNotFound) {
			return store.Scope{}, fmt.Errorf("作用域目标不存在")
		}
		if err != nil {
			return store.Scope{}, fmt.Errorf("读取作用域目标失败")
		}
		switch target.Kind {
		case "cluster":
		case "middleware":
			clusterID := strings.TrimSpace(target.ClusterID)
			if clusterID == "" {
				return store.Scope{}, fmt.Errorf("作用域目标未关联 cluster")
			}
			cluster, err := s.opts.Targets.Get(ctx, clusterID)
			if errors.Is(err, store.ErrNotFound) {
				return store.Scope{}, fmt.Errorf("作用域目标所属 cluster 不存在")
			}
			if err != nil {
				return store.Scope{}, fmt.Errorf("读取作用域目标所属 cluster 失败")
			}
			if cluster.Kind != "cluster" {
				return store.Scope{}, fmt.Errorf("作用域目标所属对象不是 cluster")
			}
			scope.TargetID = cluster.ID
		default:
			return store.Scope{}, fmt.Errorf("作用域目标必须是 cluster 或 middleware")
		}
	}
	incidentMatchesTarget := incident != nil &&
		(scope.TargetID == "" ||
			(incident.Incident.TargetID != "" &&
				s.sameScopeTarget(ctx, incident.Incident.TargetID, scope.TargetID)))
	if requestedIncidentID != "" && incidentMatchesTarget {
		scope.IncidentID = requestedIncidentID
	}
	if explicitNamespace != "" && (explicitTarget == "" ||
		s.sameScopeTarget(ctx, explicitTarget, scope.TargetID)) {
		scope.Namespace = explicitNamespace
	}
	if scope.Namespace == "" && incident != nil && scope.IncidentID == requestedIncidentID {
		scope.Namespace = strings.TrimSpace(incident.Incident.Namespace)
	}
	if scope.Namespace == "" && (savedTarget == "" ||
		s.sameScopeTarget(ctx, savedTarget, scope.TargetID)) {
		scope.Namespace = savedNamespace
	}
	return scope, nil
}

func (s *server) sameScopeTarget(
	ctx context.Context,
	targetID string,
	clusterID string,
) bool {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return false
	}
	if targetID == clusterID {
		return true
	}
	if s.opts.Targets == nil {
		return false
	}
	target, err := s.opts.Targets.Get(ctx, targetID)
	if err != nil || target.Kind != "middleware" {
		return false
	}
	return strings.TrimSpace(target.ClusterID) == clusterID
}

func incidentSignalPrompt(signals []store.Signal) []agentclient.SignalPrompt {
	result := make([]agentclient.SignalPrompt, 0, len(signals))
	for _, signal := range signals {
		firstSeen, lastSeen := signal.FirstSeen.Format(time.RFC3339), signal.LastSeen.Format(time.RFC3339)
		result = append(result, agentclient.SignalPrompt{
			Kind:        signal.Kind,
			Name:        signal.Name,
			Message:     signal.Message,
			Severity:    signal.Severity,
			Status:      signal.Status,
			Namespace:   signal.Namespace,
			Workload:    signal.Workload,
			Node:        signal.Node,
			Pod:         signal.Pod,
			Labels:      signal.Labels,
			Annotations: signal.Annotations,
			Count:       signal.Count,
			FirstSeen:   firstSeen,
			LastSeen:    lastSeen,
		})
	}
	return result
}

func incidentDiagnosesPrompt(diagnoses []store.Diagnosis) []agentclient.DiagnosisPrompt {
	result := make([]agentclient.DiagnosisPrompt, 0, len(diagnoses))
	for _, diagnosis := range diagnoses {
		result = append(result, agentclient.DiagnosisPrompt{
			ID:          diagnosis.ID,
			Source:      diagnosis.Source,
			Summary:     diagnosis.Summary,
			RootCauses:  diagnosis.RootCauses,
			Steps:       diagnosis.Steps,
			Remediation: diagnosis.Remediation,
			KBRefs:      diagnosis.KBRefs,
		})
	}
	return result
}

func incidentOperationsPrompt(operations []store.Operation) []agentclient.OperationPrompt {
	result := make([]agentclient.OperationPrompt, 0, len(operations))
	for _, operation := range operations {
		item := agentclient.OperationPrompt{
			ID:     operation.ID,
			Tool:   operation.Tool,
			Status: operation.Status,
			Params: operation.Params,
		}
		if operation.Result != nil {
			item.ResultSummary = operation.Result.Summary
			item.ResultError = operation.Result.Error
		} else if operation.ResultSummary != nil {
			item.ResultSummary = *operation.ResultSummary
		}
		result = append(result, item)
	}
	return result
}

func incidentRuleDiagnosisPrompt(diagnoses []store.Diagnosis) *agentclient.DiagnosisPrompt {
	for _, diagnosis := range diagnoses {
		if diagnosis.Source == "rules" {
			return &agentclient.DiagnosisPrompt{
				ID:          diagnosis.ID,
				Source:      diagnosis.Source,
				Summary:     diagnosis.Summary,
				RootCauses:  diagnosis.RootCauses,
				Steps:       diagnosis.Steps,
				Remediation: diagnosis.Remediation,
				KBRefs:      diagnosis.KBRefs,
			}
		}
	}
	return nil
}

func incidentTimelinePrompt(entries []store.IncidentTimelineEntry) []agentclient.TimelinePrompt {
	result := make([]agentclient.TimelinePrompt, 0, len(entries))
	for _, entry := range entries {
		result = append(result, agentclient.TimelinePrompt{
			At:     entry.At.Format(time.RFC3339),
			Type:   entry.Type,
			Title:  entry.Title,
			Detail: entry.Detail,
			Status: entry.Status,
		})
	}
	return result
}

func (s *server) listConversations(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	page, pageSize := pagination(c)
	result, err := s.repo.ListConversations(c.Request.Context(), identity.UserID, page, pageSize)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取会话列表失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) createConversation(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request conversationRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求内容格式不正确")
		return
	}
	if request.Mode == "" {
		request.Mode = "chat"
	}
	scope, err := s.resolveScope(c.Request.Context(), request.Scope, request.PageContext, nil, "")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	conversation, err := s.repo.CreateConversation(c.Request.Context(), store.ConversationInput{
		UserID:      identity.UserID,
		Title:       request.Title,
		Mode:        request.Mode,
		PageContext: pageContextForScope(request.PageContext, scope),
		Scope:       &scope,
	})
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "无法创建会话")
		return
	}
	c.JSON(http.StatusCreated, conversation)
}

func (s *server) getConversation(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	conversation, err := s.repo.GetConversation(c.Request.Context(), identity.UserID, c.Param("conversationId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "会话不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取会话失败")
		return
	}
	c.JSON(http.StatusOK, conversation)
}

func (s *server) listConversationMessages(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	conversationID := c.Param("conversationId")
	if _, err := s.repo.GetConversation(c.Request.Context(), identity.UserID, conversationID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusNotFound, "not_found", "会话不存在")
			return
		}
		writeError(c, http.StatusInternalServerError, "read_failed", "读取会话失败")
		return
	}
	page, pageSize := pagination(c)
	result, err := s.repo.ListMessages(c.Request.Context(), identity.UserID, conversationID, page, pageSize)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取会话消息失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) startAgentRun(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request createRunRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求内容格式不正确")
		return
	}
	request.Mode = strings.TrimSpace(request.Mode)
	request.Prompt = strings.TrimSpace(request.Prompt)
	request.IncidentID = strings.TrimSpace(request.IncidentID)
	if request.Mode != "chat" && request.Mode != "diagnose" {
		writeError(c, http.StatusBadRequest, "invalid_request", "mode 只能是 chat 或 diagnose")
		return
	}
	if identity.Role == auth.RoleViewer && operations.IsWriteIntent(request.Prompt) {
		writeError(c, http.StatusForbidden, "write_forbidden", "只读角色不能发起处置")
		return
	}
	if request.Mode == "diagnose" && request.IncidentID == "" {
		writeError(c, http.StatusBadRequest, "incident_required", "diagnose 模式必须关联故障")
		return
	}

	conversationID := strings.TrimSpace(request.ConversationID)
	var conversation store.Conversation
	if conversationID == "" {
		scope, scopeErr := s.resolveScope(c.Request.Context(), request.Scope, request.PageContext, nil, request.IncidentID)
		if scopeErr != nil {
			writeError(c, http.StatusBadRequest, "invalid_scope", scopeErr.Error())
			return
		}
		created, err := s.repo.CreateConversation(c.Request.Context(), store.ConversationInput{
			UserID:      identity.UserID,
			Title:       truncateTitle(request.Prompt),
			Mode:        request.Mode,
			PageContext: pageContextForScope(request.PageContext, scope),
			Scope:       &scope,
		})
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_request", "无法创建会话")
			return
		}
		conversation = created
		conversationID = created.ID
	} else {
		loaded, err := s.repo.GetConversation(c.Request.Context(), identity.UserID, conversationID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusNotFound, "not_found", "会话不存在")
			return
		}
		if err != nil {
			writeError(c, http.StatusInternalServerError, "read_failed", "读取会话失败")
			return
		}
		conversation = loaded
	}

	scope, err := s.resolveScope(c.Request.Context(), request.Scope, request.PageContext, &conversation, request.IncidentID)
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	request = applyResolvedScope(request, scope)
	if request.Mode == "diagnose" && request.IncidentID == "" {
		writeError(c, http.StatusBadRequest, "invalid_scope", "故障与目标作用域不一致")
		return
	}
	if conversation.Scope == nil || *conversation.Scope != scope {
		if err := s.repo.UpdateConversationScope(c.Request.Context(), identity.UserID, conversationID, scope); err != nil {
			writeError(c, http.StatusInternalServerError, "scope_failed", "保存会话作用域失败")
			return
		}
	}
	if request.Mode == "diagnose" {
		s.startDiagnosisAgentRun(c, identity, conversationID, request, scope)
		return
	}

	run, err := s.repo.CreateAgentRun(c.Request.Context(), conversationID, identity.UserID, request.Mode, request.IncidentID, request.Prompt)
	if errors.Is(err, store.ErrConflict) {
		writeError(c, http.StatusConflict, "concurrency_limit", "当前 Agent 运行数已满")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "会话不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "run_failed", "创建 Agent 运行失败")
		return
	}

	if _, err := s.repo.AppendMessage(c.Request.Context(), store.MessageInput{
		ConversationID: conversationID,
		RunID:          run.ID,
		Role:           "user",
		Content:        request.Prompt,
		Status:         "complete",
	}); err != nil {
		s.finishFromPlatform(c.Request.Context(), run.ID, "failed", "persist_message_failed", "")
		writeError(c, http.StatusInternalServerError, "run_failed", "保存消息失败")
		return
	}
	s.persistAndPublish(c.Request.Context(), run.ID, "run.status", mustJSON(runStatusData{Status: "running"}))

	history, _ := s.repo.ListConversationHistory(c.Request.Context(), conversationID, 40)
	previous := make([]agentclient.PreviousTurn, 0, len(history))
	for _, message := range history {
		if message.RunID != run.ID && (message.Role == "user" || message.Role == "assistant") {
			previous = append(previous, agentclient.PreviousTurn{Role: message.Role, Content: message.Content})
		}
	}
	sessionToken, sessionExpiresAt, tokenErr := s.opts.SessionSigner.Sign(auth.SessionIdentity{
		ConversationID: conversationID,
		UserID:         identity.UserID,
		Mode:           auth.SessionMode(request.Mode),
		Scope: auth.SessionScope{
			TargetID:   scope.TargetID,
			Namespace:  scope.Namespace,
			IncidentID: scope.IncidentID,
		},
	})
	if tokenErr != nil {
		s.finishFromPlatform(c.Request.Context(), run.ID, "failed", "session_token_failed", "")
		writeError(c, http.StatusInternalServerError, "token_failed", "会话凭据签发失败")
		return
	}

	agentRequest := agentclient.RunRequest{
		RunID:             run.ID,
		ConversationID:    conversationID,
		Mode:              request.Mode,
		Prompt:            request.Prompt,
		UserID:            identity.UserID,
		UserRole:          string(identity.Role),
		IncidentID:        request.IncidentID,
		PageContext:       request.PageContext,
		Scope:             &scope,
		MCPToken:          sessionToken,
		MCPTokenExpiresAt: sessionExpiresAt.UTC().Format(time.RFC3339Nano),
		Previous:          previous,
	}
	request.Scope = &scope
	agentRequest.Context = s.buildAgentRunContext(context.Background(), request)
	if err := s.opts.AgentClient.StartRun(c.Request.Context(), agentRequest); err != nil {
		slog.Warn("start agent run failed", "run", run.ID, "error", err)
		s.finishFromPlatform(c.Request.Context(), run.ID, "failed", err.Error(), "")
		writeError(c, http.StatusBadGateway, "agent_unavailable", "Agent 服务暂不可用")
		return
	}
	go s.followAgentRun(run.ID)
	c.JSON(http.StatusAccepted, run)
}

func (s *server) getAgentRun(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	run, err := s.repo.GetAgentRun(c.Request.Context(), identity.UserID, c.Param("runId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "运行不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取运行失败")
		return
	}
	c.JSON(http.StatusOK, run)
}

func (s *server) abortAgentRun(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	runID := c.Param("runId")
	run, err := s.repo.GetAgentRun(c.Request.Context(), identity.UserID, runID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "运行不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "abort_failed", "中止运行失败")
		return
	}
	if run.Status != "running" && run.Status != "queued" {
		writeError(c, http.StatusConflict, "invalid_state", "运行已结束")
		return
	}
	if run.Status == "queued" {
		if run.ResearchRunID != "" {
			if abortErr := s.opts.AgentClient.AbortRun(c.Request.Context(), run.ResearchRunID); abortErr != nil {
				slog.Warn("abort research run failed", "run", run.ResearchRunID, "error", abortErr)
			}
			s.finishFromPlatform(c.Request.Context(), run.ResearchRunID, "aborted", "", "主运行已中止")
		}
		s.finishFromPlatform(c.Request.Context(), run.ID, "aborted", "", "已由用户中止")
		if updated, getErr := s.repo.GetAgentRunInternal(c.Request.Context(), run.ID); getErr == nil {
			run = updated
		}
		c.JSON(http.StatusAccepted, run)
		return
	}
	if err := s.opts.AgentClient.AbortRun(c.Request.Context(), run.ID); err != nil {
		writeError(c, http.StatusBadGateway, "agent_unavailable", "Agent 服务暂不可用")
		return
	}
	c.JSON(http.StatusAccepted, run)
}

func (s *server) followAgentRun(runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := s.consumeAgentStream(ctx, runID, func(ctx context.Context, eventType string, data []byte) bool {
		s.handleAgentEvent(ctx, runID, eventType, data)
		return true
	}); err != nil {
		s.finishFromPlatform(ctx, runID, "failed", err.Error(), "")
		return
	}
	run, getErr := s.repo.GetAgentRunInternal(context.Background(), runID)
	if getErr == nil && run.Status == "running" {
		s.finishFromPlatform(context.Background(), runID, "failed", "agent event stream ended", "")
	}
}

func (s *server) consumeAgentStream(
	ctx context.Context,
	runID string,
	handle func(ctx context.Context, eventType string, data []byte) bool,
) error {
	stream, err := s.opts.AgentClient.StreamEvents(ctx, runID, "")
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	eventType := ""
	var data strings.Builder
	dispatch := func() bool {
		if eventType == "" || data.Len() == 0 {
			eventType = ""
			data.Reset()
			return true
		}
		payload := []byte(data.String())
		var envelope agentEventEnvelope
		if json.Unmarshal(payload, &envelope) == nil && envelope.Type != "" {
			eventType = envelope.Type
			payload = envelope.Data
		}
		keepReading := handle(ctx, eventType, payload)
		eventType = ""
		data.Reset()
		return keepReading
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if !dispatch() {
				return nil
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if !dispatch() {
		return nil
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return nil
}

func (s *server) handleAgentEvent(ctx context.Context, runID, eventType string, data []byte) {
	switch eventType {
	case "message.delta":
		s.persistAndPublish(ctx, runID, eventType, data)
		return
	case "tool.started":
		var payload toolStartedData
		var params map[string]any
		if json.Unmarshal(data, &payload) == nil {
			if strings.TrimPrefix(payload.Tool, "mcp__platform__") != "submit_diagnosis" {
				_ = s.repo.IncrementRunToolCalls(ctx, runID)
			}
			_ = json.Unmarshal(payload.Params, &params)
			if params == nil {
				params = map[string]any{}
			}
			rawParams, _ := json.Marshal(params)
			_, _ = s.repo.UpsertToolCard(ctx, runID, store.ToolCall{
				ID:               payload.ToolCallID,
				Tool:             strings.TrimPrefix(payload.Tool, "mcp__platform__"),
				Args:             rawParams,
				Status:           payload.Status,
				Risk:             payload.Risk,
				RequiresApproval: payload.RequiresApproval,
			})
		}
	case "tool.finished":
		var payload toolFinishedData
		if err := json.Unmarshal(data, &payload); err == nil {
			var params map[string]any
			_ = json.Unmarshal(payload.Params, &params)
			toolCall := store.ToolCall{
				ID:            payload.ToolCallID,
				OperationID:   payload.OperationID,
				Tool:          strings.TrimPrefix(payload.Tool, "mcp__platform__"),
				Status:        payload.Status,
				ResultSummary: payload.Summary,
				Error:         payload.Error,
			}
			if params == nil {
				params = map[string]any{}
			}
			rawParams, _ := json.Marshal(params)
			toolCall.Args = rawParams
			_, _ = s.repo.UpsertToolCard(ctx, runID, toolCall)
		}
	case "run.completed":
		var payload runCompletedData
		if err := json.Unmarshal(data, &payload); err == nil {
			run, _ := s.repo.GetAgentRunInternal(context.Background(), runID)
			if run.Mode == "diagnose" {
				content := payload.Summary
				if payload.Message != nil && payload.Message.Content != "" {
					content = payload.Message.Content
				}
				diagnosis, diagnosisErr := s.buildAgentDiagnosis(ctx, run, payload.Contract, content)
				if diagnosisErr != nil {
					_, _ = s.repo.AppendMessage(ctx, store.MessageInput{
						ConversationID: run.ConversationID,
						RunID:          runID,
						Role:           "assistant",
						Content:        diagnosisErr.Error(),
						Status:         "failed",
					})
					s.finishFromPlatform(ctx, runID, "failed", "diagnosis_contract_invalid", diagnosisErr.Error())
					return
				}
				saved, err := s.repo.UpsertDiagnosis(ctx, *diagnosis)
				if err != nil {
					s.finishFromPlatform(ctx, runID, "failed", "diagnosis_writeback_failed", "Agent 诊断写回失败")
					return
				}
				_ = s.repo.SetRunDiagnosis(ctx, runID, saved.ID)
				message := &store.Message{Role: "assistant", Content: saved.Summary, Status: "complete"}
				persistedMessage, appendErr := s.repo.AppendMessage(ctx, store.MessageInput{
					ConversationID: run.ConversationID,
					RunID:          runID,
					Role:           message.Role,
					Content:        message.Content,
					Status:         "complete",
					DiagnosisID:    saved.ID,
				})
				if appendErr != nil {
					s.finishFromPlatform(ctx, runID, "failed", "diagnosis_message_write_failed", appendErr.Error())
					return
				}
				_, _ = s.repo.FinishAgentRun(ctx, runID, "completed", "", "")
				s.persistAndPublish(ctx, runID, eventType, mustJSON(runCompletedData{
					Message:    &persistedMessage,
					Diagnosis:  &saved,
					Contract:   payload.Contract,
					StepsTaken: mustJSON(saved.Steps),
					Summary:    saved.Summary,
				}))
				return
			}
			content := payload.Summary
			message := payload.Message
			if message == nil {
				message = &store.Message{Role: "assistant", Content: content, Status: "complete"}
			}
			persistedMessage, appendErr := s.repo.AppendMessage(ctx, store.MessageInput{
				ConversationID: run.ConversationID,
				RunID:          runID,
				Role:           message.Role,
				Content:        message.Content,
				Status:         "complete",
			})
			if appendErr != nil {
				s.finishFromPlatform(ctx, runID, "failed", "message_write_failed", appendErr.Error())
				return
			}
			_, _ = s.repo.FinishAgentRun(ctx, runID, "completed", "", "")
			s.persistAndPublish(ctx, runID, eventType, mustJSON(runCompletedData{
				Message:    &persistedMessage,
				Contract:   payload.Contract,
				StepsTaken: payload.StepsTaken,
				Summary:    content,
			}))
			return
		}
	case "run.aborted":
		var payload runAbortedData
		if err := json.Unmarshal(data, &payload); err == nil {
			run, _ := s.repo.GetAgentRunInternal(context.Background(), runID)
			_, _ = s.repo.AppendMessage(ctx, store.MessageInput{
				ConversationID: run.ConversationID,
				RunID:          runID,
				Role:           "assistant",
				Content:        payload.Reason,
				Status:         "complete",
			})
			_, _ = s.repo.FinishAgentRun(ctx, runID, "aborted", "", payload.Reason)
			s.persistAndPublish(ctx, runID, eventType, data)
			return
		}
	case "run.failed":
		var payload runFailedData
		if err := json.Unmarshal(data, &payload); err == nil {
			s.finishFromPlatform(ctx, runID, "failed", payload.Error, payload.Message)
		}
	}
	if !strings.HasPrefix(eventType, "run.") {
		s.persistAndPublish(ctx, runID, eventType, data)
	}
}

func (s *server) buildAgentDiagnosis(
	ctx context.Context,
	run store.AgentRun,
	rawContract json.RawMessage,
	assistantText string,
) (*store.Diagnosis, error) {
	raw := rawContract
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(assistantText)
	}
	var contract diagnosisContract
	if err := json.Unmarshal(stripJSONFence(raw), &contract); err != nil {
		return nil, errors.New("agent 输出不是合法 JSON")
	}
	if strings.TrimSpace(contract.Summary) == "" || contract.RootCauses == nil || contract.Remediation == nil {
		return nil, errors.New("agent 诊断缺少 root_causes、remediation 或 summary")
	}
	steps, err := s.diagnosisStepsFromRun(ctx, run.ID)
	if err != nil {
		return nil, errors.New("读取本次诊断工具记录失败")
	}
	for index := range contract.RootCauses {
		cause := &contract.RootCauses[index]
		if cause.Cause == "" {
			return nil, errors.New("根因候选缺少 cause")
		}
		if cause.Confidence < 0 || cause.Confidence > 1 {
			return nil, errors.New("根因候选 confidence 必须在 0 到 1 之间")
		}
		if cause.Evidence == nil {
			cause.Evidence = []store.RootCauseEvidence{}
		}
	}
	for index := range contract.Remediation {
		proposal := &contract.Remediation[index]
		if proposal.Description == "" && proposal.Title == "" {
			return nil, errors.New("处置提议缺少 description")
		}
		proposal.Status = "proposed"
		if proposal.Tool != "" {
			proposal.RequiresApproval = true
			if proposal.Risk == "" {
				proposal.Risk = "high_risk"
			}
		}
		if id := strings.TrimSpace(proposal.ID); id != "" {
			definition, found := remediation.Lookup(id)
			if found && (proposal.Tool == "" || proposal.Tool == definition.Tool) {
				proposal.ID = definition.ID
			} else {
				proposal.ID = ""
			}
		}
	}
	detail, err := s.repo.GetIncident(ctx, run.IncidentID)
	if err != nil {
		return nil, errors.New("关联故障不存在")
	}
	researchRefs := researchNoteKnowledgeRefs(detail.ResearchNotes, run.ResearchRunID)
	kbRefs := mergeUniqueStrings(agentKBRefs(detail.Diagnoses), researchRefs)
	if len(researchRefs) > 0 {
		_ = s.repo.RecordIncidentKnowledgeRefs(ctx, run.IncidentID, researchRefs, "agent_search")
	}
	return &store.Diagnosis{
		IncidentID:  run.IncidentID,
		Source:      "agent",
		Summary:     contract.Summary,
		RootCauses:  contract.RootCauses,
		Steps:       steps,
		Remediation: contract.Remediation,
		KBRefs:      kbRefs,
		Model:       "pi-agent",
		RunID:       run.ID,
	}, nil
}

func (s *server) diagnosisStepsFromRun(ctx context.Context, runID string) ([]store.DiagnosisStep, error) {
	events, err := s.repo.ListRunEventsAfter(ctx, runID, -1)
	if err != nil {
		return nil, err
	}
	startedAt := make(map[string]time.Time)
	steps := make([]store.DiagnosisStep, 0)
	for _, event := range events {
		switch event.Type {
		case "tool.started":
			var payload toolStartedData
			if json.Unmarshal(event.Payload, &payload) != nil {
				continue
			}
			if callID := strings.TrimSpace(payload.ToolCallID); callID != "" {
				startedAt[callID] = event.At
			}
		case "tool.finished":
			var payload toolFinishedData
			if json.Unmarshal(event.Payload, &payload) != nil {
				continue
			}
			tool := strings.TrimPrefix(strings.TrimSpace(payload.Tool), "mcp__platform__")
			if tool == "" || tool == "submit_diagnosis" {
				continue
			}
			detail := strings.TrimSpace(payload.Summary)
			if detail == "" {
				detail = strings.TrimSpace(payload.Error)
			}
			step := store.DiagnosisStep{
				Order:       len(steps) + 1,
				Title:       "调用 " + tool,
				Detail:      detail,
				Tool:        tool,
				ToolCallID:  strings.TrimSpace(payload.ToolCallID),
				OperationID: strings.TrimSpace(payload.OperationID),
				Status:      diagnosisStepStatus(payload.Status),
				FinishedAt:  timePointer(event.At),
			}
			if started, ok := startedAt[step.ToolCallID]; ok {
				step.StartedAt = timePointer(started)
			}
			steps = append(steps, step)
		}
	}
	return steps, nil
}

func diagnosisStepStatus(status string) string {
	switch strings.TrimSpace(status) {
	case "failed":
		return "failed"
	case "waiting_approval", "rejected", "skipped":
		return "skipped"
	default:
		return "completed"
	}
}

func timePointer(value time.Time) *time.Time {
	return &value
}

func agentKBRefs(diagnoses []store.Diagnosis) []string {
	for _, diagnosis := range diagnoses {
		if diagnosis.Source == "rules" && len(diagnosis.KBRefs) > 0 {
			return append([]string{}, diagnosis.KBRefs...)
		}
	}
	return []string{}
}

func stripJSONFence(raw json.RawMessage) json.RawMessage {
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, "```") {
		if newline := strings.IndexByte(text, '\n'); newline >= 0 {
			text = text[newline+1:]
		}
		if end := strings.LastIndex(text, "```"); end >= 0 {
			text = text[:end]
		}
	}
	return json.RawMessage(strings.TrimSpace(text))
}

func (s *server) finishFromPlatform(ctx context.Context, runID, status, errorMessage, reason string) {
	if current, err := s.repo.GetAgentRunInternal(ctx, runID); err == nil {
		if current.Status != "running" && current.Status != "queued" {
			return
		}
	}
	if status == "failed" && strings.TrimSpace(reason) == "" {
		reason = readableRunFailure(errorMessage)
	}
	if _, err := s.repo.FinishAgentRun(ctx, runID, status, errorMessage, reason); err != nil {
		return
	}
	var eventType string
	var payload any
	switch status {
	case "completed":
		eventType = "run.completed"
		payload = runCompletedData{Summary: errorMessage}
	case "aborted":
		eventType = "run.aborted"
		payload = runAbortedData{Reason: reason}
	default:
		eventType = "run.failed"
		payload = runFailedData{Error: errorMessage, Message: reason}
	}
	s.persistAndPublish(ctx, runID, eventType, mustJSON(payload))
}

func readableRunFailure(errorCode string) string {
	switch strings.TrimSpace(errorCode) {
	case "persist_message_failed":
		return "保存会话消息失败，请稍后重试。"
	case "diagnosis_contract_invalid":
		return "诊断结果未通过格式校验，未写回故障记录；请重试一次只读诊断。"
	case "diagnosis_writeback_failed":
		return "诊断未能保存到故障记录，请稍后重试。"
	case "diagnosis_message_write_failed":
		return "诊断已生成，但保存会话消息失败，请稍后重试。"
	case "diagnosis_steps_read_failed":
		return "诊断已生成，但读取本次工具记录失败，请稍后重试。"
	case "session_token_failed":
		return "无法为本次运行创建访问凭据，请稍后重试。"
	case "agent_unavailable", "agent event stream ended":
		return "Agent 服务连接中断，请检查服务状态后重试。"
	}
	if strings.Contains(strings.ToLower(errorCode), "timeout") ||
		strings.Contains(strings.ToLower(errorCode), "deadline exceeded") ||
		strings.Contains(errorCode, "超时") {
		return "Agent 运行超时，请缩小问题范围后重试。"
	}
	return "Agent 运行失败，请稍后重试；如需继续排查，可重新发起一次只读诊断。"
}

func (s *server) persistAndPublish(ctx context.Context, runID, eventType string, data []byte) {
	event, err := s.repo.AppendRunEvent(ctx, runID, eventType, data)
	if err != nil {
		return
	}
	s.publishRunEvent(event)
}

func (s *server) streamAgentRunEvents(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	run, err := s.repo.GetAgentRun(c.Request.Context(), identity.UserID, c.Param("runId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "运行不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取运行失败")
		return
	}

	afterSeq := int64(-1)
	if raw := c.GetHeader("Last-Event-ID"); raw != "" {
		afterSeq, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_request", "Last-Event-ID 无效")
			return
		}
	}

	flusher, canFlush := c.Writer.(http.Flusher)
	header := c.Writer.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	if canFlush {
		flusher.Flush()
	}

	events := s.subscribeRun(run.ID)
	defer s.unsubscribeRun(run.ID, events)
	persisted, err := s.repo.ListRunEventsAfter(c.Request.Context(), run.ID, afterSeq)
	if err != nil {
		return
	}
	lastSeq := afterSeq
	for _, event := range persisted {
		writeSSEEvent(c.Writer, flusher, event)
		lastSeq = event.Seq
	}
	if run.Status != "running" && run.Status != "queued" {
		return
	}

	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = fmt.Fprint(c.Writer, ": keepalive\n\n")
			if canFlush {
				flusher.Flush()
			}
		case event := <-events:
			if event.Seq <= lastSeq {
				continue
			}
			writeSSEEvent(c.Writer, flusher, event)
			lastSeq = event.Seq
			if event.Type == "run.completed" || event.Type == "run.failed" || event.Type == "run.aborted" {
				return
			}
		}
	}
}

func writeSSEEvent(writer io.Writer, flusher http.Flusher, event store.StoredRunEvent) {
	envelope := eventEnvelope{
		RunID: event.RunID,
		Seq:   event.Seq,
		At:    event.At.UTC().Format(time.RFC3339Nano),
		Type:  event.Type,
		Data:  event.Payload,
	}
	payload, _ := json.Marshal(envelope)
	_, _ = fmt.Fprintf(writer, "id: %d\nevent: %s\ndata: %s\n\n", event.Seq, event.Type, payload)
	if flusher != nil {
		flusher.Flush()
	}
}

func (s *server) publishRunEvent(event store.StoredRunEvent) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	for subscriber := range s.runSubscribers[event.RunID] {
		select {
		case subscriber <- event:
		default:
		}
	}
}

func (s *server) followOperationUpdates(events <-chan string) {
	for operationID := range events {
		s.publishOperationUpdate(context.Background(), operationID)
	}
}

func (s *server) publishOperationUpdate(ctx context.Context, operationID string) {
	operation, err := s.repo.GetOperation(ctx, operationID)
	if err != nil || operation.Status == operations.StatusPendingApproval || operation.Status == operations.StatusApproved {
		return
	}
	if s.opts.OperationToolCards == nil {
		return
	}
	messages, err := s.opts.OperationToolCards(ctx, operation.ID)
	if err != nil {
		return
	}
	for _, message := range messages {
		if message.ToolCall == nil {
			continue
		}
		card := *message.ToolCall
		card.OperationID = operation.ID
		card.Status = operationToolStatus(operation.Status)
		card.ResultSummary = ""
		card.Error = ""
		if operation.Result != nil {
			card.ResultSummary = operation.Result.Summary
			card.Error = operation.Result.Error
			if convergence, _ := operation.Result.Detail["convergence_status"].(string); convergence != "" {
				label := "收敛中"
				switch convergence {
				case "converged":
					label = "已收敛"
				case "stuck":
					label = "卡住"
				}
				if card.ResultSummary == "" {
					card.ResultSummary = label
				} else {
					card.ResultSummary += "（" + label + "）"
				}
			}
		}
		if _, err := s.repo.UpsertToolCard(ctx, message.RunID, card); err != nil {
			continue
		}
		s.persistAndPublish(ctx, message.RunID, "tool.finished", mustJSON(toolFinishedData{
			ToolCallID:       card.ID,
			Tool:             card.Tool,
			Params:           card.Args,
			Status:           card.Status,
			Summary:          card.ResultSummary,
			Error:            card.Error,
			OperationID:      operation.ID,
			RequiresApproval: card.RequiresApproval,
		}))
	}
}

func operationToolStatus(status string) string {
	switch status {
	case operations.StatusExecuting:
		return operations.StatusExecuting
	case operations.StatusSucceeded:
		return operations.StatusSucceeded
	case operations.StatusFailed:
		return operations.StatusFailed
	case operations.StatusRejected:
		return operations.StatusRejected
	default:
		return "waiting_approval"
	}
}

func (s *server) subscribeRun(runID string) <-chan store.StoredRunEvent {
	events := make(chan store.StoredRunEvent, 128)
	s.runMu.Lock()
	if s.runSubscribers == nil {
		s.runSubscribers = map[string]map[chan store.StoredRunEvent]struct{}{}
	}
	if s.runSubscribers[runID] == nil {
		s.runSubscribers[runID] = map[chan store.StoredRunEvent]struct{}{}
	}
	s.runSubscribers[runID][events] = struct{}{}
	s.runMu.Unlock()
	return events
}

func (s *server) unsubscribeRun(runID string, events <-chan store.StoredRunEvent) {
	s.runMu.Lock()
	if subscribers := s.runSubscribers[runID]; subscribers != nil {
		for subscriber := range subscribers {
			if subscriber == events {
				delete(subscribers, subscriber)
			}
		}
		if len(subscribers) == 0 {
			delete(s.runSubscribers, runID)
		}
	}
	s.runMu.Unlock()
}

func truncateTitle(prompt string) string {
	runes := []rune(strings.TrimSpace(prompt))
	if len(runes) <= 80 {
		return string(runes)
	}
	return string(runes[:80])
}

func mustJSON(value any) []byte {
	payload, _ := json.Marshal(value)
	return payload
}
