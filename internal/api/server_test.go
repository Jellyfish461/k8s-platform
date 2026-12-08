package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

func TestLoginSuccessAndFailure(t *testing.T) {
	router, _, _ := newTestServer(t, time.Hour)

	success := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"admin@example.invalid","password":"correct-password"}`)
	if success.Code != http.StatusOK {
		t.Fatalf("login success status = %d, body = %s", success.Code, success.Body.String())
	}
	var response struct {
		Token string `json:"token"`
		User  struct {
			Role auth.Role `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(success.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if response.Token == "" || response.User.Role != auth.RoleAdmin {
		t.Fatalf("unexpected login response: %+v", response)
	}

	failure := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"admin@example.invalid","password":"wrong-password"}`)
	if failure.Code != http.StatusUnauthorized {
		t.Fatalf("login failure status = %d, want 401; body = %s", failure.Code, failure.Body.String())
	}

	unknown := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"nobody@example.invalid","password":"wrong-password"}`)
	if unknown.Code != http.StatusUnauthorized {
		t.Fatalf("unknown user status = %d, want 401", unknown.Code)
	}
}

func TestExpiredTokenRequiresLogin(t *testing.T) {
	router, _, _ := newTestServer(t, -time.Minute)

	login := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"viewer@example.invalid","password":"viewer-password"}`)
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", login.Code, login.Body.String())
	}
	token := tokenFromResponse(t, login)

	me := performRequest(router, http.MethodGet, "/api/v1/auth/me", token, "")
	if me.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401; body = %s", me.Code, me.Body.String())
	}
}

func TestRolePermissions(t *testing.T) {
	router, _, _ := newTestServer(t, time.Hour)

	tests := []struct {
		name           string
		email          string
		password       string
		method         string
		path           string
		body           string
		expectedStatus int
	}{
		{"viewer reads incidents", "viewer@example.invalid", "viewer-password", http.MethodGet, "/api/v1/incidents", "", http.StatusOK},
		{"viewer cannot read approvals", "viewer@example.invalid", "viewer-password", http.MethodGet, "/api/v1/approvals", "", http.StatusForbidden},
		{"viewer cannot change settings", "viewer@example.invalid", "viewer-password", http.MethodPut, "/api/v1/settings/auto-execution", `{"enabled":true}`, http.StatusForbidden},
		{"approver reads approvals", "approver@example.invalid", "approver-password", http.MethodGet, "/api/v1/approvals", "", http.StatusOK},
		{"approver cannot change settings", "approver@example.invalid", "approver-password", http.MethodPut, "/api/v1/settings/auto-execution", `{"enabled":true}`, http.StatusForbidden},
		{"admin reads approvals", "admin@example.invalid", "correct-password", http.MethodGet, "/api/v1/approvals", "", http.StatusOK},
		{"admin changes settings", "admin@example.invalid", "correct-password", http.MethodPut, "/api/v1/settings/auto-execution", `{"enabled":true,"whitelist":[]}`, http.StatusOK},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			token := loginToken(t, router, test.email, test.password)
			response := performRequest(router, test.method, test.path, token, test.body)
			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d; body = %s", response.Code, test.expectedStatus, response.Body.String())
			}
		})
	}
}

func TestApprovalInvariants(t *testing.T) {
	router, repo, _ := newTestServer(t, time.Hour)
	token := loginToken(t, router, "approver@example.invalid", "approver-password")

	self := performRequest(router, http.MethodPost, "/api/v1/operations/op-self/approve", token, `{}`)
	if self.Code != http.StatusForbidden {
		t.Fatalf("self approval status = %d, want 403; body = %s", self.Code, self.Body.String())
	}

	approved := performRequest(router, http.MethodPost, "/api/v1/operations/op-agent/approve", token, `{"reason":"已在变更窗口执行"}`)
	if approved.Code != http.StatusOK {
		t.Fatalf("approve status = %d, want 200; body = %s", approved.Code, approved.Body.String())
	}
	if repo.operations["op-agent"].Status != "approved" {
		t.Fatalf("operation status = %q, want approved", repo.operations["op-agent"].Status)
	}

	missingReason := performRequest(router, http.MethodPost, "/api/v1/operations/op-reject/reject", token, `{}`)
	if missingReason.Code != http.StatusBadRequest {
		t.Fatalf("missing rejection reason status = %d, want 400", missingReason.Code)
	}

	rejected := performRequest(router, http.MethodPost, "/api/v1/operations/op-reject/reject", token, `{"reason":"目标版本尚未验证"}`)
	if rejected.Code != http.StatusOK {
		t.Fatalf("reject status = %d, want 200; body = %s", rejected.Code, rejected.Body.String())
	}
	if repo.operations["op-reject"].Status != "rejected" {
		t.Fatalf("operation status = %q, want rejected", repo.operations["op-reject"].Status)
	}
}

func TestMeAndLogout(t *testing.T) {
	router, _, _ := newTestServer(t, time.Hour)
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")

	me := performRequest(router, http.MethodGet, "/api/v1/auth/me", token, "")
	if me.Code != http.StatusOK {
		t.Fatalf("me status = %d, body = %s", me.Code, me.Body.String())
	}
	if !strings.Contains(me.Body.String(), `"role":"viewer"`) {
		t.Fatalf("me body = %s", me.Body.String())
	}

	logout := performRequest(router, http.MethodPost, "/api/v1/auth/logout", token, "")
	if logout.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", logout.Code)
	}
}

func newTestServer(t *testing.T, tokenTTL time.Duration) (*gin.Engine, *fakeRepository, *auth.Signer) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	repo := &fakeRepository{
		usersByEmail: map[string]store.User{},
		usersByID:    map[string]store.User{},
		operations:   map[string]store.Operation{},
		settings:     store.AutoExecution{Whitelist: []store.WhitelistRule{}},
	}
	addUser(t, repo, "admin-1", "admin@example.invalid", "平台管理员", auth.RoleAdmin, "correct-password")
	addUser(t, repo, "approver-1", "approver@example.invalid", "审批者", auth.RoleApprover, "approver-password")
	addUser(t, repo, "viewer-1", "viewer@example.invalid", "只读用户", auth.RoleViewer, "viewer-password")

	repo.operations["op-self"] = store.Operation{
		ID:        "op-self",
		Tool:      "restart_workload",
		Initiator: "user:approver-1",
		Status:    "pending_approval",
	}
	repo.operations["op-agent"] = store.Operation{
		ID:        "op-agent",
		Tool:      "rollback_workload",
		Initiator: "agent:conversation-1",
		Status:    "pending_approval",
	}
	repo.operations["op-reject"] = store.Operation{
		ID:        "op-reject",
		Tool:      "scale_workload",
		Initiator: "agent:conversation-2",
		Status:    "pending_approval",
	}

	signer, err := auth.NewSigner(strings.Repeat("s", 32), "k8s-platform-test", tokenTTL)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	router := NewServer(repo, signer, Options{Version: "test", CORSOrigins: []string{"http://localhost:5173"}})
	return router, repo, signer
}

func addUser(t *testing.T, repo *fakeRepository, id, email, name string, role auth.Role, password string) {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user := store.User{ID: id, Email: email, DisplayName: name, Role: role, PasswordHash: hash}
	repo.usersByEmail[email] = user
	repo.usersByID[id] = user
}

func loginToken(t *testing.T, router *gin.Engine, email, password string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		t.Fatalf("marshal login: %v", err)
	}
	response := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", string(body))
	if response.Code != http.StatusOK {
		t.Fatalf("login %s status = %d, body = %s", email, response.Code, response.Body.String())
	}
	return tokenFromResponse(t, response)
}

func tokenFromResponse(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	return body.Token
}

func performRequest(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body == "" {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader([]byte(body))
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

type fakeRepository struct {
	usersByEmail map[string]store.User
	usersByID    map[string]store.User
	operations   map[string]store.Operation
	settings     store.AutoExecution
}

func (f *fakeRepository) FindUserByEmail(_ context.Context, email string) (store.User, error) {
	for key, user := range f.usersByEmail {
		if strings.EqualFold(key, email) {
			return user, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (f *fakeRepository) FindUserByID(_ context.Context, id string) (store.User, error) {
	user, ok := f.usersByID[id]
	if !ok {
		return store.User{}, store.ErrNotFound
	}
	return user, nil
}

func (f *fakeRepository) UpsertAdmin(_ context.Context, email, displayName, passwordHash string) (store.User, error) {
	user := store.User{ID: "admin-new", Email: email, DisplayName: displayName, Role: auth.RoleAdmin, PasswordHash: passwordHash}
	f.usersByEmail[email] = user
	f.usersByID[user.ID] = user
	return user, nil
}

func (f *fakeRepository) ListOperations(_ context.Context, filter store.OperationFilter) ([]store.Operation, error) {
	result := make([]store.Operation, 0)
	for _, operation := range f.operations {
		if filter.Status == "" || operation.Status == filter.Status {
			result = append(result, operation)
		}
	}
	return result, nil
}

func (f *fakeRepository) GetOperation(_ context.Context, id string) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	return operation, nil
}

func (f *fakeRepository) DecideOperation(_ context.Context, decision store.Decision) (store.Operation, error) {
	operation, ok := f.operations[decision.OperationID]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	if operation.Initiator == "user:"+decision.ApproverID {
		return store.Operation{}, store.ErrSelfApproval
	}
	if operation.Status != "pending_approval" {
		return store.Operation{}, store.ErrConflict
	}
	if !decision.Approve && decision.Reason == "" {
		return store.Operation{}, store.ErrReasonNeeded
	}
	if decision.Approve {
		operation.Status = "approved"
	} else {
		operation.Status = "rejected"
	}
	f.operations[decision.OperationID] = operation
	return operation, nil
}

func (f *fakeRepository) GetAutoExecution(_ context.Context) (store.AutoExecution, error) {
	return f.settings, nil
}

func (f *fakeRepository) SaveAutoExecution(_ context.Context, settings store.AutoExecution) (store.AutoExecution, error) {
	f.settings = settings
	return settings, nil
}
