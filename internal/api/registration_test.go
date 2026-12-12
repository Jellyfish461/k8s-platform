package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

func newRegistrationServer(t *testing.T, allowRegistration bool) (*gin.Engine, *store.Postgres) {
	t.Helper()
	repo := teststore.Repository(t)
	signer, err := auth.NewSigner(strings.Repeat("s", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	router := NewServer(repo, signer, Options{
		Version:                 "test",
		InternalToken:           "internal-test-token",
		SessionSigner:           sessionSigner,
		AllowRegistration:       allowRegistration,
		RegistrationDefaultRole: auth.RoleViewer,
	})
	return router, repo
}

func TestFirstRegistrationCreatesAdministrator(t *testing.T) {
	router, _ := newRegistrationServer(t, false)

	bootstrap := performRequest(router, http.MethodGet, "/api/v1/auth/bootstrap", "", "")
	if bootstrap.Code != http.StatusOK {
		t.Fatalf("bootstrap status = %d, body = %s", bootstrap.Code, bootstrap.Body.String())
	}
	var state struct {
		Initialized            bool   `json:"initialized"`
		RegistrationOpen       bool   `json:"registration_open"`
		FirstRegistrationAdmin bool   `json:"first_registration_admin"`
		DefaultRole            string `json:"registration_default_role"`
	}
	if err := json.Unmarshal(bootstrap.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if state.Initialized || !state.RegistrationOpen || !state.FirstRegistrationAdmin || state.DefaultRole != "admin" {
		t.Fatalf("unexpected bootstrap: %+v", state)
	}

	short := performRequest(router, http.MethodPost, "/api/v1/auth/register", "", `{"email":"owner@example.invalid","password":"short"}`)
	if short.Code != http.StatusBadRequest {
		t.Fatalf("short password status = %d, body = %s", short.Code, short.Body.String())
	}

	created := performRequest(router, http.MethodPost, "/api/v1/auth/register", "", `{"email":"owner@example.invalid","display_name":"平台负责人","password":"long-enough-password"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", created.Code, created.Body.String())
	}
	var response struct {
		Token string `json:"token"`
		User  struct {
			Role auth.Role `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode register: %v", err)
	}
	if response.Token == "" || response.User.Role != auth.RoleAdmin {
		t.Fatalf("unexpected register response: %+v", response)
	}
	me := performRequest(router, http.MethodGet, "/api/v1/auth/me", response.Token, "")
	if me.Code != http.StatusOK {
		t.Fatalf("me status = %d, body = %s", me.Code, me.Body.String())
	}

	closed := performRequest(router, http.MethodPost, "/api/v1/auth/register", "", `{"email":"second@example.invalid","password":"long-enough-password"}`)
	if closed.Code != http.StatusForbidden || !strings.Contains(closed.Body.String(), "registration_closed") {
		t.Fatalf("closed registration = %d %s", closed.Code, closed.Body.String())
	}
}

func TestOpenRegistrationCreatesViewerAndAdminPromotes(t *testing.T) {
	router, _ := newRegistrationServer(t, true)

	first := performRequest(router, http.MethodPost, "/api/v1/auth/register", "", `{"email":"owner@example.invalid","password":"long-enough-password"}`)
	if first.Code != http.StatusCreated {
		t.Fatalf("first register status = %d, body = %s", first.Code, first.Body.String())
	}
	adminToken := tokenFromResponse(t, first)

	second := performRequest(router, http.MethodPost, "/api/v1/auth/register", "", `{"email":"operator@example.invalid","display_name":"值班同学","password":"long-enough-password"}`)
	if second.Code != http.StatusCreated {
		t.Fatalf("second register status = %d, body = %s", second.Code, second.Body.String())
	}
	var secondBody struct {
		Token string `json:"token"`
		User  struct {
			ID   string    `json:"id"`
			Role auth.Role `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &secondBody); err != nil {
		t.Fatalf("decode second register: %v", err)
	}
	if secondBody.User.Role != auth.RoleViewer {
		t.Fatalf("second user role = %q, want viewer", secondBody.User.Role)
	}
	viewerDenied := performRequest(router, http.MethodGet, "/api/v1/users", secondBody.Token, "")
	if viewerDenied.Code != http.StatusForbidden {
		t.Fatalf("viewer users status = %d, want 403", viewerDenied.Code)
	}

	users := performRequest(router, http.MethodGet, "/api/v1/users", adminToken, "")
	if users.Code != http.StatusOK || !strings.Contains(users.Body.String(), "owner@example.invalid") {
		t.Fatalf("admin users = %d %s", users.Code, users.Body.String())
	}
	promoted := performRequest(router, http.MethodPatch, "/api/v1/users/"+secondBody.User.ID+"/role", adminToken, `{"role":"approver"}`)
	if promoted.Code != http.StatusOK || !strings.Contains(promoted.Body.String(), `"role":"approver"`) {
		t.Fatalf("promote = %d %s", promoted.Code, promoted.Body.String())
	}
	approverToken := loginToken(t, router, "operator@example.invalid", "long-enough-password")
	approvals := performRequest(router, http.MethodGet, "/api/v1/approvals", approverToken, "")
	if approvals.Code != http.StatusOK {
		t.Fatalf("promoted user approvals = %d, body = %s", approvals.Code, approvals.Body.String())
	}
	demoted := performRequest(router, http.MethodPatch, "/api/v1/users/"+secondBody.User.ID+"/role", adminToken, `{"role":"viewer"}`)
	if demoted.Code != http.StatusOK {
		t.Fatalf("demote = %d %s", demoted.Code, demoted.Body.String())
	}
	revoked := performRequest(router, http.MethodGet, "/api/v1/approvals", approverToken, "")
	if revoked.Code != http.StatusForbidden {
		t.Fatalf("stale approver token status = %d, want 403", revoked.Code)
	}
	me := performRequest(router, http.MethodGet, "/api/v1/auth/me", adminToken, "")
	if me.Code != http.StatusOK {
		t.Fatalf("admin me status = %d", me.Code)
	}
	var admin struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(me.Body.Bytes(), &admin); err != nil {
		t.Fatalf("decode admin: %v", err)
	}
	lastAdmin := performRequest(router, http.MethodPatch, "/api/v1/users/"+admin.ID+"/role", adminToken, `{"role":"viewer"}`)
	if lastAdmin.Code != http.StatusConflict || !strings.Contains(lastAdmin.Body.String(), "last_admin") {
		t.Fatalf("last admin = %d %s", lastAdmin.Code, lastAdmin.Body.String())
	}
}

func TestConcurrentFirstRegistrationsCreateOneAdministrator(t *testing.T) {
	router, _ := newRegistrationServer(t, true)

	type registrationResult struct {
		response *httptest.ResponseRecorder
		role     auth.Role
	}
	results := make([]registrationResult, 2)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for index := 0; index < 2; index++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			<-start
			email := fmt.Sprintf("race-%d@example.invalid", index)
			response := performRequest(router, http.MethodPost, "/api/v1/auth/register", "",
				`{"email":"`+email+`","display_name":"并发注册","password":"long-enough-password"}`)
			var body struct {
				User struct {
					Role auth.Role `json:"role"`
				} `json:"user"`
			}
			_ = json.Unmarshal(response.Body.Bytes(), &body)
			results[index] = registrationResult{response: response, role: body.User.Role}
		}(index)
	}
	close(start)
	workers.Wait()

	administrators := 0
	for _, result := range results {
		if result.response.Code != http.StatusCreated {
			t.Fatalf("concurrent registration status = %d body=%s", result.response.Code, result.response.Body.String())
		}
		if result.role == auth.RoleAdmin {
			administrators++
		}
	}
	if administrators != 1 {
		t.Fatalf("administrator count = %d, want 1", administrators)
	}
	bootstrap := performRequest(router, http.MethodGet, "/api/v1/auth/bootstrap", "", "")
	if bootstrap.Code != http.StatusOK || !strings.Contains(bootstrap.Body.String(), `"initialized":true`) {
		t.Fatalf("post-race bootstrap = %d %s", bootstrap.Code, bootstrap.Body.String())
	}
}

func TestAdminCreatesMemberAndResetsPassword(t *testing.T) {
	router, _ := newRegistrationServer(t, false)

	first := performRequest(router, http.MethodPost, "/api/v1/auth/register", "", `{"email":"owner@example.invalid","password":"long-enough-password"}`)
	if first.Code != http.StatusCreated {
		t.Fatalf("first register status = %d, body = %s", first.Code, first.Body.String())
	}
	adminToken := tokenFromResponse(t, first)

	created := performRequest(router, http.MethodPost, "/api/v1/users", adminToken, `{"email":"member@example.invalid","display_name":"值班同学","password":"initial-password","role":"approver"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create member status = %d, body = %s", created.Code, created.Body.String())
	}
	var member struct {
		ID   string `json:"id"`
		Role string `json:"role"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &member); err != nil {
		t.Fatalf("decode member: %v", err)
	}
	if member.Role != "approver" {
		t.Fatalf("member role = %q, want approver", member.Role)
	}

	duplicate := performRequest(router, http.MethodPost, "/api/v1/users", adminToken, `{"email":"MEMBER@example.invalid","display_name":"重复","password":"initial-password","role":"viewer"}`)
	if duplicate.Code != http.StatusConflict || !strings.Contains(duplicate.Body.String(), "email_taken") {
		t.Fatalf("duplicate member = %d %s", duplicate.Code, duplicate.Body.String())
	}

	oldLogin := loginToken(t, router, "member@example.invalid", "initial-password")
	if oldLogin == "" {
		t.Fatal("created member could not log in")
	}
	reset := performRequest(router, http.MethodPost, "/api/v1/users/"+member.ID+"/password", adminToken, `{"password":"replacement-password"}`)
	if reset.Code != http.StatusOK {
		t.Fatalf("reset password status = %d, body = %s", reset.Code, reset.Body.String())
	}
	invalidLogin := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"member@example.invalid","password":"initial-password"}`)
	if invalidLogin.Code != http.StatusUnauthorized {
		t.Fatalf("old password status = %d, want 401", invalidLogin.Code)
	}
	newLogin := loginToken(t, router, "member@example.invalid", "replacement-password")
	if newLogin == "" {
		t.Fatal("member could not log in with reset password")
	}
}
