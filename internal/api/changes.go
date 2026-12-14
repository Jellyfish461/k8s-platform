package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/store"
)

func (s *server) listChanges(c *gin.Context) {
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
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		value, parseErr := strconv.Atoi(raw)
		if parseErr != nil || value < 1 || value > 500 {
			writeError(c, http.StatusBadRequest, "invalid_request", "limit 必须在 1 到 500 之间")
			return
		}
		limit = value
	}
	page, err := s.repo.ListChanges(c.Request.Context(), store.ChangeFilter{
		TargetID:  strings.TrimSpace(c.Query("target_id")),
		Kind:      strings.TrimSpace(c.Query("kind")),
		Namespace: strings.TrimSpace(c.Query("namespace")),
		Workload:  strings.TrimSpace(c.Query("workload")),
		From:      valueOrZero(from),
		To:        valueOrZero(to),
		Limit:     limit,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取变更事件失败")
		return
	}
	c.JSON(http.StatusOK, page)
}

func valueOrZero(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return value.UTC()
}
