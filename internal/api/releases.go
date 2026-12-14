package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

type releaseStartRequest struct {
	Kind             string `json:"kind"`
	Version          string `json:"version"`
	ImageSHA         string `json:"image_sha"`
	PreviousVersion  string `json:"previous_version"`
	PreviousImageSHA string `json:"previous_image_sha"`
}

type releaseFinishRequest struct {
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func (s *server) listReleases(c *gin.Context) {
	page, pageSize := pagination(c)
	result, err := s.repo.ListReleaseRecords(c.Request.Context(), store.ReleaseRecordFilter{
		Kind:     strings.TrimSpace(c.Query("kind")),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取发布记录失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) startRelease(c *gin.Context) {
	identity, ok := auth.IdentityFrom(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "unauthorized", "请先登录")
		return
	}
	var request releaseStartRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "发布记录格式不正确")
		return
	}
	request.Kind = strings.TrimSpace(request.Kind)
	request.Version = strings.TrimSpace(request.Version)
	request.ImageSHA = strings.TrimSpace(request.ImageSHA)
	if request.Kind == "" || request.Version == "" || request.ImageSHA == "" {
		writeError(c, http.StatusBadRequest, "invalid_request", "kind、version 与 image_sha 均为必填")
		return
	}
	operator := identity.Name
	if operator == "" {
		operator = identity.Email
	}
	record, err := s.repo.CreateReleaseRecord(c.Request.Context(), store.ReleaseRecordInput{
		Kind:             request.Kind,
		Version:          request.Version,
		ImageSHA:         request.ImageSHA,
		Operator:         operator,
		PreviousVersion:  strings.TrimSpace(request.PreviousVersion),
		PreviousImageSHA: strings.TrimSpace(request.PreviousImageSHA),
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "create_failed", "创建发布记录失败")
		return
	}
	c.JSON(http.StatusCreated, record)
}

func (s *server) finishRelease(c *gin.Context) {
	var request releaseFinishRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "发布结果格式不正确")
		return
	}
	request.Status = strings.TrimSpace(request.Status)
	switch request.Status {
	case "succeeded", "rolled_back", "failed":
	default:
		writeError(c, http.StatusBadRequest, "invalid_request", "status 必须是 succeeded、rolled_back 或 failed")
		return
	}
	record, err := s.repo.FinishReleaseRecord(c.Request.Context(), c.Param("releaseId"), request.Status, request.Detail)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "发布记录不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "update_failed", "更新发布记录失败")
		return
	}
	c.JSON(http.StatusOK, record)
}
