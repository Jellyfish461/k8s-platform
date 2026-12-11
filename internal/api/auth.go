package api

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

type loginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

type registerRequest struct {
	Email       string `json:"email" binding:"required,email"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password" binding:"required,min=10,max=128"`
}

type createUserRequest struct {
	Email       string    `json:"email" binding:"required,email"`
	DisplayName string    `json:"display_name" binding:"required,max=80"`
	Password    string    `json:"password" binding:"required,min=10,max=128"`
	Role        auth.Role `json:"role" binding:"required"`
}

type roleUpdateRequest struct {
	Role auth.Role `json:"role" binding:"required"`
}

type resetPasswordRequest struct {
	Password string `json:"password" binding:"required,min=10,max=128"`
}

var dummyPasswordHash = mustPasswordHash("k8s-platform-timing-equalizer")

func mustPasswordHash(password string) string {
	hash, err := auth.HashPassword(password)
	if err != nil {
		panic("hash timing equalizer: " + err.Error())
	}
	return hash
}

func (s *server) login(c *gin.Context) {
	var request loginRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请输入有效的邮箱和密码")
		return
	}
	keys := loginAttemptKeys(c, request.Email)
	if wait := s.loginLimiter.retryAfter(keys...); wait > 0 {
		writeRateLimited(c, wait)
		return
	}

	user, err := s.repo.FindUserByEmail(c.Request.Context(), strings.TrimSpace(request.Email))
	if errors.Is(err, store.ErrNotFound) {
		// Keep unknown-email responses as slow as a real password check.
		_ = auth.VerifyPassword(dummyPasswordHash, request.Password)
		s.loginLimiter.fail(keys...)
		writeError(c, http.StatusUnauthorized, "invalid_credentials", "邮箱或密码不正确")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "login_failed", "登录服务暂不可用")
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, request.Password) {
		s.loginLimiter.fail(keys...)
		writeError(c, http.StatusUnauthorized, "invalid_credentials", "邮箱或密码不正确")
		return
	}

	s.loginLimiter.clear(keys...)
	s.issueSession(c, http.StatusOK, user)
}

func (s *server) register(c *gin.Context) {
	registerKeys := []string{"register:" + clientIP(c)}
	if wait := s.registerLimiter.retryAfter(registerKeys...); wait > 0 {
		writeRateLimited(c, wait)
		return
	}
	var request registerRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		s.registerLimiter.fail(registerKeys...)
		writeError(c, http.StatusBadRequest, "invalid_request", "请输入有效的邮箱、显示名和至少 10 位密码")
		return
	}
	email := strings.TrimSpace(request.Email)
	displayName := strings.TrimSpace(request.DisplayName)
	if displayName == "" {
		displayName = email
		if at := strings.IndexByte(displayName, '@'); at > 0 {
			displayName = displayName[:at]
		}
	}
	if len([]rune(displayName)) > 80 {
		s.registerLimiter.fail(registerKeys...)
		writeError(c, http.StatusBadRequest, "invalid_request", "请输入有效的邮箱、显示名和至少 10 位密码")
		return
	}
	passwordHash, err := auth.HashPassword(request.Password)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "register_failed", "账号创建失败")
		return
	}
	user, _, err := s.repo.RegisterUser(
		c.Request.Context(),
		store.RegisterUserInput{Email: email, DisplayName: displayName, PasswordHash: passwordHash},
		s.opts.AllowRegistration,
		s.opts.RegistrationDefaultRole,
	)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrRegistrationClosed):
			s.registerLimiter.fail(registerKeys...)
			writeError(c, http.StatusForbidden, "registration_closed", "平台已关闭自助注册，请联系管理员创建账号")
		case errors.Is(err, store.ErrEmailTaken):
			s.registerLimiter.fail(registerKeys...)
			writeError(c, http.StatusConflict, "email_taken", "该邮箱已注册")
		default:
			s.registerLimiter.fail(registerKeys...)
			writeError(c, http.StatusInternalServerError, "register_failed", "账号创建失败")
		}
		return
	}
	s.issueSession(c, http.StatusCreated, user)
}

func (s *server) authBootstrap(c *gin.Context) {
	count, err := s.repo.CountUsers(c.Request.Context())
	if err != nil {
		writeError(c, http.StatusInternalServerError, "bootstrap_failed", "无法读取平台初始化状态")
		return
	}
	initialized := count > 0
	registrationOpen := !initialized || s.opts.AllowRegistration
	defaultRole := s.opts.RegistrationDefaultRole
	if !initialized {
		defaultRole = auth.RoleAdmin
	}
	c.JSON(http.StatusOK, gin.H{
		"initialized":               initialized,
		"registration_open":         registrationOpen,
		"first_registration_admin":  !initialized,
		"registration_default_role": defaultRole,
	})
}

func (s *server) me(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	user, err := s.repo.FindUserByID(c.Request.Context(), identity.UserID)
	if err != nil {
		writeError(c, http.StatusUnauthorized, "unauthorized", "用户不存在或已停用")
		return
	}
	c.JSON(http.StatusOK, userResponse(user))
}

func (s *server) logout(c *gin.Context) {
	c.Status(http.StatusNoContent)
}

func (s *server) listUsers(c *gin.Context) {
	page, pageSize := pagination(c)
	result, err := s.repo.ListUsers(c.Request.Context(), page, pageSize)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_users_failed", "读取成员列表失败")
		return
	}
	items := make([]gin.H, 0, len(result.Items))
	for _, user := range result.Items {
		items = append(items, userResponse(user))
	}
	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     result.Total,
		"page":      result.Page,
		"page_size": result.PageSize,
	})
}

func (s *server) updateUserRole(c *gin.Context) {
	var request roleUpdateRequest
	if err := c.ShouldBindJSON(&request); err != nil || !request.Role.Valid() {
		writeError(c, http.StatusBadRequest, "invalid_request", "角色取值不合法")
		return
	}
	user, err := s.repo.UpdateUserRole(c.Request.Context(), c.Param("userId"), request.Role)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(c, http.StatusNotFound, "not_found", "用户不存在")
		case errors.Is(err, store.ErrLastAdmin):
			writeError(c, http.StatusConflict, "last_admin", "至少需要保留一名管理员")
		default:
			writeError(c, http.StatusInternalServerError, "update_role_failed", "更新角色失败")
		}
		return
	}
	c.JSON(http.StatusOK, userResponse(user))
}

func (s *server) createUser(c *gin.Context) {
	var request createUserRequest
	if err := c.ShouldBindJSON(&request); err != nil || !request.Role.Valid() {
		writeError(c, http.StatusBadRequest, "invalid_request", "请输入成员邮箱、显示名、口令和角色")
		return
	}
	email := strings.TrimSpace(request.Email)
	displayName := strings.TrimSpace(request.DisplayName)
	if displayName == "" || len([]rune(displayName)) > 80 {
		writeError(c, http.StatusBadRequest, "invalid_request", "请输入成员邮箱、显示名、口令和角色")
		return
	}
	passwordHash, err := auth.HashPassword(request.Password)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "create_user_failed", "成员创建失败")
		return
	}
	user, err := s.repo.CreateUser(
		c.Request.Context(),
		store.RegisterUserInput{Email: email, DisplayName: displayName, PasswordHash: passwordHash},
		request.Role,
	)
	if err != nil {
		if errors.Is(err, store.ErrEmailTaken) {
			writeError(c, http.StatusConflict, "email_taken", "该邮箱已注册")
			return
		}
		writeError(c, http.StatusInternalServerError, "create_user_failed", "成员创建失败")
		return
	}
	c.JSON(http.StatusCreated, userResponse(user))
}

func (s *server) resetUserPassword(c *gin.Context) {
	var request resetPasswordRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "新口令至少 10 位")
		return
	}
	passwordHash, err := auth.HashPassword(request.Password)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "reset_password_failed", "口令重置失败")
		return
	}
	user, err := s.repo.ResetUserPassword(c.Request.Context(), c.Param("userId"), passwordHash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusNotFound, "not_found", "用户不存在")
			return
		}
		writeError(c, http.StatusInternalServerError, "reset_password_failed", "口令重置失败")
		return
	}
	c.JSON(http.StatusOK, userResponse(user))
}

func loginAttemptKeys(c *gin.Context, email string) []string {
	ip := clientIP(c)
	return []string{
		"login-account:" + strings.ToLower(strings.TrimSpace(email)) + "|" + ip,
		"login-ip:" + ip,
	}
}

func clientIP(c *gin.Context) string {
	if ip := strings.TrimSpace(c.GetHeader("X-Real-IP")); ip != "" {
		return ip
	}
	if forwarded := c.GetHeader("X-Forwarded-For"); forwarded != "" {
		if ip := strings.TrimSpace(strings.Split(forwarded, ",")[0]); ip != "" {
			return ip
		}
	}
	if host, _, err := net.SplitHostPort(c.Request.RemoteAddr); err == nil {
		return host
	}
	return c.Request.RemoteAddr
}

func writeRateLimited(c *gin.Context, wait time.Duration) {
	seconds := int(wait.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	c.Header("Retry-After", strconv.Itoa(seconds))
	writeError(c, http.StatusTooManyRequests, "too_many_attempts", "尝试过于频繁，请稍后再试")
}

func (s *server) issueSession(c *gin.Context, status int, user store.User) {
	token, expiresAt, err := s.signer.Sign(auth.Identity{
		UserID: user.ID,
		Email:  user.Email,
		Name:   user.DisplayName,
		Role:   user.Role,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "token_failed", "登录凭据签发失败")
		return
	}
	c.JSON(status, gin.H{
		"token":      token,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
		"user":       userResponse(user),
	})
}

func userResponse(user store.User) gin.H {
	return gin.H{
		"id":           user.ID,
		"email":        user.Email,
		"display_name": user.DisplayName,
		"role":         user.Role,
		"created_at":   user.CreatedAt,
	}
}
