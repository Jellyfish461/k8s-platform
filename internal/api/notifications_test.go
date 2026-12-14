package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/notify"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
)

func newNotificationAPITest(t *testing.T) (*gin.Engine, *store.Postgres, *notify.TokenSigner, *testHarness, *recordingExecutor) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	signer, err := notify.NewTokenSigner(strings.Repeat("n", 32))
	if err != nil {
		t.Fatalf("new notification signer: %v", err)
	}
	executor := &recordingExecutor{repo: harness.repo}
	router := NewServer(harness.repo, harness.signer, Options{
		Version: "test", InternalToken: harness.internalToken, SessionSigner: harness.sessionSigner,
		Executor: executor, NotificationTokens: signer,
	})
	return router, harness.repo, signer, harness, executor
}

func TestNotificationSettingsAPI(t *testing.T) {
	router, repo, _, harness, _ := newNotificationAPITest(t)
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	body := fmt.Sprintf(`{
		"enabled": true,
		"webhook_url": "https://im.example.invalid/hooks/platform",
		"timeout_seconds": 5,
		"escalation_after_minutes": 15,
		"reminder_interval_minutes": 30,
		"approver_id": %q
	}`, harness.users.approver.ID)
	response := performRequest(router, http.MethodPut, "/api/v1/settings/notifications", token, body)
	if response.Code != http.StatusOK {
		t.Fatalf("save settings = %d %s", response.Code, response.Body.String())
	}
	settings, err := repo.GetNotificationSettings(context.Background())
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	if !settings.Enabled || settings.ApproverID != harness.users.approver.ID || settings.EscalationAfterMinutes != 15 {
		t.Fatalf("settings = %+v", settings)
	}
	invalid := fmt.Sprintf(`{"enabled":true,"webhook_url":"https://im.example.invalid","approver_id":%q}`, harness.users.viewer.ID)
	response = performRequest(router, http.MethodPut, "/api/v1/settings/notifications", token, invalid)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("viewer approver status = %d %s", response.Code, response.Body.String())
	}
}

func TestNotificationActionApprovesOnce(t *testing.T) {
	router, repo, signer, harness, executor := newNotificationAPITest(t)
	operationID := harness.operationID("agent")
	jti := "jti-approve-once"
	token, err := signer.Sign(notify.Claims{
		JTI: jti, OperationID: operationID, ApproverID: harness.users.approver.ID,
		Action: "approve", ExpiresAt: time.Now().Add(time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("sign action: %v", err)
	}
	if err := repo.CreateNotificationAction(context.Background(), store.NotificationActionInput{
		JTI: jti, OperationID: operationID, ApproverID: harness.users.approver.ID,
		Action: "approve", ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("create action: %v", err)
	}
	response := performRequest(router, http.MethodPost, "/api/v1/notification-actions/"+token, "", `{}`)
	if response.Code != http.StatusOK {
		t.Fatalf("action status = %d %s", response.Code, response.Body.String())
	}
	var operation store.Operation
	if err := json.Unmarshal(response.Body.Bytes(), &operation); err != nil {
		t.Fatalf("decode operation: %v", err)
	}
	if operation.Status != operations.StatusSucceeded || len(executor.ids) != 1 {
		t.Fatalf("operation = %+v executor = %+v", operation, executor.ids)
	}
	replay := performRequest(router, http.MethodPost, "/api/v1/notification-actions/"+token, "", `{}`)
	if replay.Code != http.StatusConflict {
		t.Fatalf("replay status = %d %s", replay.Code, replay.Body.String())
	}
}

func TestChangePolicyAPIRejectsInvalidAndStoresFreeze(t *testing.T) {
	router, _, _, harness, _ := newNotificationAPITest(t)
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	starts := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	ends := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`{
		"namespace_concurrency": 2,
		"freeze_windows": [{"target_id":%q,"namespace":"business","starts_at":%q,"ends_at":%q,"reason":"封板"}]
	}`, "tgt-business", starts, ends)
	response := performRequest(router, http.MethodPut, "/api/v1/settings/change-policy", token, body)
	if response.Code != http.StatusOK {
		t.Fatalf("save policy = %d %s", response.Code, response.Body.String())
	}
	if harness == nil {
		t.Fatal("harness missing")
	}
	invalid := performRequest(router, http.MethodPut, "/api/v1/settings/change-policy", token, `{"namespace_concurrency":0,"freeze_windows":[]}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid policy = %d %s", invalid.Code, invalid.Body.String())
	}
}
