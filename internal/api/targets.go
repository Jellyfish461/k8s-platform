package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
)

type targetWriteRequest struct {
	Name           string                 `json:"name"`
	Kind           string                 `json:"kind"`
	Type           string                 `json:"type"`
	Address        string                 `json:"address"`
	Port           int                    `json:"port"`
	SecretRef      *store.TargetSecretRef `json:"secret_ref"`
	KubeconfigPath string                 `json:"kubeconfig_path"`
	KubeContext    string                 `json:"kube_context"`
	ClusterID      string                 `json:"cluster_id"`
	PrometheusURL  string                 `json:"prometheus_url"`
	LokiURL        string                 `json:"loki_url"`
	Labels         map[string]string      `json:"labels"`
	Profile        *store.ClusterProfile  `json:"profile"`
}

func (r targetWriteRequest) input() store.TargetInput {
	return store.TargetInput{
		Name:           strings.TrimSpace(r.Name),
		Kind:           strings.TrimSpace(r.Kind),
		Type:           strings.TrimSpace(r.Type),
		Address:        strings.TrimSpace(r.Address),
		Port:           r.Port,
		SecretRef:      r.SecretRef,
		KubeconfigPath: strings.TrimSpace(r.KubeconfigPath),
		KubeContext:    strings.TrimSpace(r.KubeContext),
		ClusterID:      strings.TrimSpace(r.ClusterID),
		PrometheusURL:  strings.TrimSpace(r.PrometheusURL),
		LokiURL:        strings.TrimSpace(r.LokiURL),
		Labels:         r.Labels,
		Profile:        r.Profile,
	}
}

func (s *server) targetService() (*targets.Service, bool) {
	if s.opts.Targets == nil {
		return nil, false
	}
	return s.opts.Targets, true
}

func (s *server) listTargets(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	page, pageSize := pagination(c)
	result, err := service.List(c.Request.Context(), store.TargetFilter{
		Kind:     strings.TrimSpace(c.Query("kind")),
		Type:     strings.TrimSpace(c.Query("middleware_type")),
		Status:   strings.TrimSpace(c.Query("status")),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		slog.Error("list targets", "error", err)
		writeError(c, http.StatusInternalServerError, "list_failed", "读取目标列表失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) getTarget(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	target, err := service.Get(c.Request.Context(), c.Param("targetId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取目标失败")
		return
	}
	c.JSON(http.StatusOK, target)
}

func (s *server) createTarget(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	var request targetWriteRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "目标格式不正确")
		return
	}
	target, err := service.Create(c.Request.Context(), request.input())
	if err != nil {
		writeTargetError(c, err)
		return
	}
	c.JSON(http.StatusCreated, target)
}

func (s *server) updateTarget(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	var request targetWriteRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "目标格式不正确")
		return
	}
	target, err := service.Update(c.Request.Context(), c.Param("targetId"), request.input())
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
		return
	}
	if err != nil {
		writeTargetError(c, err)
		return
	}
	c.JSON(http.StatusOK, target)
}

func (s *server) rotateTargetAlertIngress(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	token, target, err := service.RotateAlertIngress(c.Request.Context(), c.Param("targetId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"target_id":                target.ID,
		"alert_ingress_path":       target.AlertIngressPath,
		"alert_ingress_token":      token,
		"alert_ingress_configured": true,
	})
}

func (s *server) deleteTarget(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	err := service.Delete(c.Request.Context(), c.Param("targetId"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
	case errors.Is(err, store.ErrConflict):
		writeError(c, http.StatusConflict, "target_in_use", "目标仍被故障引用")
	case err != nil:
		writeError(c, http.StatusInternalServerError, "delete_failed", "删除目标失败")
	default:
		c.Status(http.StatusNoContent)
	}
}

func (s *server) testTargetConnection(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	result, _, err := service.TestConnection(c.Request.Context(), c.Param("targetId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "check_failed", "检查目标失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) getTargetStatus(c *gin.Context) {
	service, ok := s.targetService()
	if !ok {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "目标服务未配置")
		return
	}
	status, err := service.Status(c.Request.Context(), c.Param("targetId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "status_failed", "读取目标状态失败")
		return
	}
	c.JSON(http.StatusOK, status)
}

func writeTargetError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
	case errors.Is(err, store.ErrConflict):
		writeError(c, http.StatusConflict, "target_in_use", "目标仍被引用")
	default:
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
	}
}
