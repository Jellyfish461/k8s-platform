package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/store"
)

type knowledgeWriteRequest struct {
	Type           string         `json:"type" binding:"required"`
	Title          string         `json:"title" binding:"required"`
	Summary        string         `json:"summary"`
	Body           string         `json:"body" binding:"required"`
	Tags           []string       `json:"tags"`
	MiddlewareType string         `json:"middleware_type"`
	IncidentRef    string         `json:"incident_ref"`
	Status         string         `json:"status" binding:"required"`
	Scope          store.ScopeRef `json:"scope"`
}

type knowledgeSearchRequest struct {
	Query          string   `json:"q"`
	Type           string   `json:"type"`
	Tag            string   `json:"tag"`
	MiddlewareType string   `json:"middleware_type"`
	IncidentRef    string   `json:"incident_ref"`
	IncidentID     string   `json:"incident_id"`
	TargetID       string   `json:"target_id"`
	Environment    string   `json:"environment"`
	AlertNames     []string `json:"alert_names"`
	Keywords       []string `json:"keywords"`
	RootCauseTags  []string `json:"root_cause_tags"`
	Page           int      `json:"page"`
	PageSize       int      `json:"page_size"`
}

type incidentCaseDraftRequest struct {
	IncidentID       string `json:"incident_id"`
	Title            string `json:"title"`
	IncludeSignals   *bool  `json:"include_signals"`
	IncludeDiagnoses *bool  `json:"include_diagnoses"`
	IncludeOps       *bool  `json:"include_operations"`
}

func knowledgeFilter(identity auth.Identity, page, pageSize int) store.KnowledgeFilter {
	return store.KnowledgeFilter{
		UserID:   identity.UserID,
		Role:     string(identity.Role),
		Page:     page,
		PageSize: pageSize,
	}
}

func applyKnowledgeFilter(filter store.KnowledgeFilter, entryType, tag, middlewareType, incidentRef string) (store.KnowledgeFilter, bool) {
	if entryType != "" && entryType != "sop" && entryType != "case" {
		return filter, false
	}
	if tag != "" && len(strings.Split(tag, ",")) != 1 {
		return filter, false
	}
	switch middlewareType {
	case "", "redis", "kafka", "mysql", "nginx":
	default:
		return filter, false
	}
	filter.Type = entryType
	filter.Tag = tag
	filter.MiddlewareType = middlewareType
	filter.IncidentRef = incidentRef
	return filter, true
}

func (s *server) listKnowledge(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	page, pageSize := pagination(c)
	filter, valid := applyKnowledgeFilter(
		knowledgeFilter(identity, page, pageSize),
		c.Query("type"),
		strings.TrimSpace(c.Query("tag")),
		strings.TrimSpace(c.Query("middleware_type")),
		strings.TrimSpace(c.Query("incident_ref")),
	)
	if !valid {
		writeError(c, http.StatusBadRequest, "invalid_request", "知识条目筛选条件不合法")
		return
	}
	filter.Query = strings.TrimSpace(c.Query("q"))
	filter.TargetID = strings.TrimSpace(c.Query("target_id"))
	filter.Environment = strings.TrimSpace(c.Query("environment"))
	filter.Environment = s.knowledgeEnvironment(c.Request.Context(), filter.TargetID, filter.Environment)
	filter.EnforceScope = filter.TargetID != "" || filter.Environment != ""
	result, err := s.knowledge.List(c.Request.Context(), filter)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取知识条目失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) searchKnowledge(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request knowledgeSearchRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "检索请求格式不正确")
		return
	}
	page, pageSize := request.Page, request.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	filter, valid := applyKnowledgeFilter(
		knowledgeFilter(identity, page, pageSize),
		request.Type,
		request.Tag,
		request.MiddlewareType,
		request.IncidentRef,
	)
	if !valid {
		writeError(c, http.StatusBadRequest, "invalid_request", "知识检索筛选条件不合法")
		return
	}
	filter.Query = strings.TrimSpace(request.Query)
	filter.TargetID = strings.TrimSpace(request.TargetID)
	filter.Environment = strings.TrimSpace(request.Environment)
	filter.AlertNames = request.AlertNames
	filter.Keywords = request.Keywords
	filter.RootCauseTags = request.RootCauseTags
	if incidentID := strings.TrimSpace(request.IncidentID); incidentID != "" {
		detail, err := s.repo.GetIncident(c.Request.Context(), incidentID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusNotFound, "not_found", "故障不存在")
			return
		}
		if err != nil {
			writeError(c, http.StatusInternalServerError, "read_failed", "读取故障信号失败")
			return
		}
		alerts, keywords, tags, middlewareHint := knowledge.QueryFromSignals(detail.Signals)
		filter.AlertNames = append(filter.AlertNames, alerts...)
		filter.Keywords = append(filter.Keywords, keywords...)
		filter.RootCauseTags = append(filter.RootCauseTags, tags...)
		filter.QueryMiddlewareType = middlewareHint
		if filter.Query == "" {
			filter.Query = strings.TrimSpace(detail.Incident.Title + " " + detail.Incident.Summary)
		}
		if filter.TargetID == "" {
			filter.TargetID = detail.Incident.TargetID
		}
	}
	filter.Environment = s.knowledgeEnvironment(c.Request.Context(), filter.TargetID, filter.Environment)
	filter.EnforceScope = filter.TargetID != "" || filter.Environment != ""
	result, err := s.knowledge.Search(c.Request.Context(), filter)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "search_failed", "知识检索失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) knowledgeEnvironment(ctx context.Context, targetID, environment string) string {
	if value := strings.TrimSpace(environment); value != "" {
		return value
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return ""
	}
	target, err := s.repo.GetTarget(ctx, targetID)
	if err != nil || target.Profile == nil {
		return ""
	}
	return strings.TrimSpace(target.Profile.Environment)
}

func (s *server) getKnowledge(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	entry, err := s.knowledge.Get(c.Request.Context(), c.Param("entryId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "知识条目不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取知识条目失败")
		return
	}
	if entry.Status != "published" && string(identity.Role) == "viewer" &&
		(entry.CreatedBy == nil || entry.CreatedBy.ID != identity.UserID) {
		writeError(c, http.StatusNotFound, "not_found", "知识条目不存在")
		return
	}
	c.JSON(http.StatusOK, entry)
}

func (s *server) createKnowledge(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request knowledgeWriteRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "知识条目格式不正确")
		return
	}
	if err := s.validateKnowledgeScope(c.Request.Context(), request.Scope); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	entry, err := s.knowledge.Create(c.Request.Context(), store.KnowledgeInput{
		Type:           request.Type,
		Title:          strings.TrimSpace(request.Title),
		Summary:        strings.TrimSpace(request.Summary),
		Body:           request.Body,
		Tags:           request.Tags,
		MiddlewareType: request.MiddlewareType,
		IncidentRef:    strings.TrimSpace(request.IncidentRef),
		Status:         request.Status,
		CreatedBy:      identity.UserID,
		Scope:          request.Scope,
	})
	if isKnowledgeValidationError(err) {
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "create_failed", "创建知识条目失败")
		return
	}
	c.JSON(http.StatusCreated, entry)
}

func (s *server) updateKnowledge(c *gin.Context) {
	var request knowledgeWriteRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "知识条目格式不正确")
		return
	}
	if err := s.validateKnowledgeScope(c.Request.Context(), request.Scope); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	entry, err := s.knowledge.Update(c.Request.Context(), c.Param("entryId"), store.KnowledgeInput{
		Type:           request.Type,
		Title:          strings.TrimSpace(request.Title),
		Summary:        strings.TrimSpace(request.Summary),
		Body:           request.Body,
		Tags:           request.Tags,
		MiddlewareType: request.MiddlewareType,
		IncidentRef:    strings.TrimSpace(request.IncidentRef),
		Status:         request.Status,
		Scope:          request.Scope,
	})
	if isKnowledgeValidationError(err) {
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "知识条目不存在")
	case err != nil:
		writeError(c, http.StatusInternalServerError, "update_failed", "更新知识条目失败")
	default:
		c.JSON(http.StatusOK, entry)
	}
}

func (s *server) deleteKnowledge(c *gin.Context) {
	err := s.knowledge.Delete(c.Request.Context(), c.Param("entryId"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "知识条目不存在")
	case errors.Is(err, store.ErrConflict):
		writeError(c, http.StatusConflict, "rule_reference_conflict", "条目仍被规则引用，不能删除")
	case err != nil:
		writeError(c, http.StatusInternalServerError, "delete_failed", "删除知识条目失败")
	default:
		c.Status(http.StatusNoContent)
	}
}

func (s *server) createIncidentCaseDraft(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request incidentCaseDraftRequest
	if err := decodeOptionalJSON(c, &request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "案例草稿请求格式不正确")
		return
	}
	if request.IncidentID == "" {
		request.IncidentID = c.Param("id")
	}
	if request.IncidentID != c.Param("id") {
		writeError(c, http.StatusBadRequest, "invalid_request", "incident_id 与路径不一致")
		return
	}
	detail, err := s.repo.GetIncident(c.Request.Context(), request.IncidentID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "故障不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取故障详情失败")
		return
	}
	if request.IncludeSignals != nil && !*request.IncludeSignals {
		detail.Signals = nil
	}
	if request.IncludeDiagnoses != nil && !*request.IncludeDiagnoses {
		detail.Diagnoses = nil
	}
	if request.IncludeOps != nil && !*request.IncludeOps {
		detail.Operations = nil
	}
	entry, err := s.knowledge.CreateCaseDraft(c.Request.Context(), detail, store.KnowledgeInput{
		Title:     request.Title,
		CreatedBy: identity.UserID,
		Scope:     store.ScopeRef{TargetID: detail.Incident.TargetID},
	})
	if errors.Is(err, store.ErrConflict) {
		writeError(c, http.StatusConflict, "incident_not_closed", "故障尚未关闭，不能沉淀案例")
		return
	}
	if isKnowledgeValidationError(err) {
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "create_failed", "创建案例草稿失败")
		return
	}
	c.JSON(http.StatusCreated, entry)
}

func isKnowledgeValidationError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.HasPrefix(message, "type ") ||
		strings.HasPrefix(message, "status ") ||
		strings.HasPrefix(message, "title ") ||
		strings.HasPrefix(message, "middleware_type ") ||
		strings.HasPrefix(message, "scope ")
}

func (s *server) validateKnowledgeScope(ctx context.Context, scope store.ScopeRef) error {
	targetID := strings.TrimSpace(scope.TargetID)
	if targetID == "" {
		return nil
	}
	target, err := s.repo.GetTarget(ctx, targetID)
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("scope target_id 不存在")
	}
	if err != nil {
		return errors.New("读取 scope 目标失败")
	}
	if target.Kind != "cluster" {
		return errors.New("scope target_id 必须是 cluster 目标")
	}
	return nil
}
