package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/policy"
	"k8s-platform/internal/store"
)

func (s *server) getChangePolicy(c *gin.Context) {
	value, err := s.repo.GetChangePolicy(c.Request.Context())
	if err != nil {
		writeError(c, http.StatusInternalServerError, "settings_failed", "读取变更策略失败")
		return
	}
	c.JSON(http.StatusOK, value)
}

func (s *server) putChangePolicy(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var value policy.ChangePolicy
	if err := c.ShouldBindJSON(&value); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "变更策略格式不正确")
		return
	}
	if value.NamespaceConcurrency < 1 || value.NamespaceConcurrency > 20 {
		writeError(c, http.StatusBadRequest, "invalid_request", "单命名空间并发上限必须在 1 到 20 之间")
		return
	}
	windows, err := store.NormalizeFreezeWindows(value.FreezeWindows, time.Now().UTC())
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	value.FreezeWindows = windows
	saved, err := s.repo.SaveChangePolicy(c.Request.Context(), value, identity.UserID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "settings_failed", "保存变更策略失败")
		return
	}
	c.JSON(http.StatusOK, saved)
}
