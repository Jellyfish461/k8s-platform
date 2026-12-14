package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/store"
)

func (s *server) listSituationalCards(c *gin.Context) {
	if s.opts.Situational == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "态势卡服务未配置")
		return
	}
	cards, err := s.opts.Situational.Cards(c.Request.Context())
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取态势卡失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": cards})
}

func (s *server) getSituationalCard(c *gin.Context) {
	if s.opts.Situational == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "态势卡服务未配置")
		return
	}
	card, err := s.opts.Situational.Card(c.Request.Context(), c.Param("targetId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "目标不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	c.JSON(http.StatusOK, card)
}
