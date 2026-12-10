package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/inspection"
	"k8s-platform/internal/store"
)

func (s *server) listInspectionReports(c *gin.Context) {
	if s.inspections == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "巡检报告服务未配置")
		return
	}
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
	result, err := s.inspections.ListInspectionReports(c.Request.Context(), store.InspectionReportFilter{
		TargetID: strings.TrimSpace(c.Query("target_id")),
		Statuses: c.QueryArray("status"),
		From:     from,
		To:       to,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取巡检报告列表失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) getInspectionReport(c *gin.Context) {
	if s.inspections == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "巡检报告服务未配置")
		return
	}
	report, err := s.inspections.GetInspectionReport(c.Request.Context(), c.Param("reportId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "巡检报告不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取巡检报告失败")
		return
	}
	c.JSON(http.StatusOK, report)
}

func (s *server) runInspections(c *gin.Context) {
	if s.inspectionRun == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "巡检调度器未配置")
		return
	}
	now := time.Now().UTC()
	reports, findings, err := s.inspectionRun.RunOnce(c.Request.Context(), now)
	if errors.Is(err, inspection.ErrLocked) {
		writeError(c, http.StatusConflict, "inspection_locked", "巡检已在其他副本执行")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "inspection_failed", "巡检执行失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"reports":     len(reports),
		"findings":    len(findings),
		"report_ids":  inspectionReportIDs(reports),
		"finding_ids": inspectionSignalIDs(findings),
	})
}

func inspectionReportIDs(reports []store.InspectionReport) []string {
	ids := make([]string, 0, len(reports))
	for _, report := range reports {
		ids = append(ids, report.ID)
	}
	return ids
}

func inspectionSignalIDs(signals []store.Signal) []string {
	ids := make([]string, 0, len(signals))
	for _, signal := range signals {
		ids = append(ids, signal.ID)
	}
	return ids
}
