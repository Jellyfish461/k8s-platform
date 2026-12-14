package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/api"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/bootstrap"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/mcp"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/operationexecutor"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
	"k8s-platform/internal/teststore"
	"k8s-platform/internal/testsupport"
)

type notificationPayload struct {
	Type        string `json:"type"`
	Title       string `json:"title"`
	IncidentID  string `json:"incident_id"`
	OperationID string `json:"operation_id"`
	TargetID    string `json:"target_id"`
	Risk        string `json:"risk"`
	ApproverID  string `json:"approver_id"`
	Actions     []struct {
		Label    string `json:"label"`
		URL      string `json:"url"`
		Decision string `json:"decision"`
	} `json:"actions"`
}

type notificationReceiver struct {
	server *httptest.Server
	mu     sync.Mutex
	items  []notificationPayload
}

func newNotificationReceiver(t *testing.T) *notificationReceiver {
	t.Helper()
	receiver := &notificationReceiver{}
	receiver.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload notificationPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode notification: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		receiver.mu.Lock()
		receiver.items = append(receiver.items, payload)
		receiver.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.server.Close)
	return receiver
}

func (receiver *notificationReceiver) waitFor(t *testing.T, notificationType string) notificationPayload {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		receiver.mu.Lock()
		for _, item := range receiver.items {
			if item.Type == notificationType {
				receiver.mu.Unlock()
				return item
			}
		}
		receiver.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("notification %s not received", notificationType)
	return notificationPayload{}
}

type e2eOperationExecutor struct{}

func (e2eOperationExecutor) Execute(context.Context, kube.ExecutionRequest) (kube.ExecutionResult, error) {
	return kube.ExecutionResult{Summary: "executed", Detail: map[string]any{"convergence_status": "converged"}}, nil
}

func TestNotificationWebhookAndSignedApproval(t *testing.T) {
	ctx := context.Background()
	repository := teststore.Repository(t)
	redisClient := testsupport.Redis(t)
	defer func() { _ = redisClient.Close() }()
	receiver := newNotificationReceiver(t)
	kubeClient := fake.NewSimpleClientset()
	kubeClients := kube.NewClientFactoryWithClient(kubeClient)

	admin := seedE2EUser(t, repository, "notify-admin@example.invalid", "通知管理员", auth.RoleAdmin)
	approver := seedE2EUser(t, repository, "notify-approver@example.invalid", "通知审批人", auth.RoleApprover)
	if err := repository.EnsureClusterTarget(ctx, store.BootstrapClusterTarget{
		ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/notify-kubeconfig",
	}); err != nil {
		t.Fatalf("ensure target: %v", err)
	}
	notificationSigner, err := notify.NewTokenSigner(strings.Repeat("e", 32))
	if err != nil {
		t.Fatalf("notification signer: %v", err)
	}
	notifier := notify.NewService(repository, notificationSigner, repositoryPublicURL(t), nil)
	if _, err := repository.SaveNotificationSettings(ctx, store.NotificationSettings{
		Enabled: true, WebhookURL: receiver.server.URL, TimeoutSeconds: 2,
		EscalationAfterMinutes: 30, ReminderIntervalMinutes: 30, ApproverID: approver.ID,
	}, admin.ID); err != nil {
		t.Fatalf("save notification settings: %v", err)
	}
	config := convergence.DefaultConfig()
	config.DedupWindow = time.Minute
	config.GroupWindow = time.Minute
	config.SealWindow = time.Minute
	assembled, err := bootstrap.NewConvergence(bootstrap.ConvergenceOptions{
		Repository: repository, Redis: redisClient, KubeClients: kubeClients,
		Config: config, Notifier: notifier,
	})
	if err != nil {
		t.Fatalf("assemble convergence: %v", err)
	}
	if _, _, err := bootstrap.SeedRulesWithServices(ctx, assembled.Rules, assembled.Suppression, "", ""); err != nil {
		t.Fatalf("seed rules: %v", err)
	}
	signer := mustE2ESigner(t)
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("q", 32), "notify-e2e", time.Hour)
	if err != nil {
		t.Fatalf("session signer: %v", err)
	}

	mcpServer := httptest.NewServer(mcp.NewServer(repository, mcp.Options{
		Version: "notify", InternalToken: "notify-internal-token", SessionSigner: sessionSigner,
		Targets: repository, Executor: e2eOperationExecutor{}, Notifier: notifier,
	}))
	defer mcpServer.Close()
	targetService := targets.NewService(repository, kubeClients, nil)
	platformHandler := api.NewServer(repository, signer, api.Options{
		Version: "notify", InternalToken: "notify-internal-token", SessionSigner: sessionSigner,
		Converger: assembled.Service, Targets: targetService,
		Executor:           operationexecutor.NewClient(mcpServer.URL, "notify-internal-token"),
		NotificationTokens: notificationSigner, Notifier: notifier,
		OperationEvents: repository.OperationEvents, OperationToolCards: repository.ListOperationToolCards,
	})
	platformServer := httptest.NewServer(platformHandler)
	defer platformServer.Close()
	if _, err := repository.SaveNotificationSettings(ctx, store.NotificationSettings{
		Enabled: true, WebhookURL: receiver.server.URL, TimeoutSeconds: 2,
		EscalationAfterMinutes: 30, ReminderIntervalMinutes: 30, ApproverID: approver.ID,
	}, admin.ID); err != nil {
		t.Fatalf("save notification settings: %v", err)
	}

	alert := `{"version":"4","status":"firing","receiver":"platform","alerts":[{"status":"firing","labels":{"alertname":"NotifyCrashLoop","namespace":"business","workload":"checkout-api","severity":"critical","pod":"checkout-api-1"},"annotations":{"summary":"notify crash"},"startsAt":"2026-12-14T02:00:00Z"}]}`
	response, err := http.Post(platformServer.URL+"/api/v1/webhooks/alertmanager", "application/json", strings.NewReader(alert))
	if err != nil {
		t.Fatalf("post alert: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("alert status = %d", response.StatusCode)
	}
	opened := receiver.waitFor(t, notify.TypeIncidentOpened)
	if opened.IncidentID == "" || opened.TargetID != "tgt-business" {
		t.Fatalf("incident notification = %+v", opened)
	}
	diagnosis := receiver.waitFor(t, notify.TypeDiagnosisReady)
	if diagnosis.IncidentID == "" || diagnosis.Title == "" {
		t.Fatalf("diagnosis notification = %+v", diagnosis)
	}

	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-business","namespace":"business","workload":"checkout-api","incident_id":"` + opened.IncidentID + `"}}}`
	mcpResponse, err := postMCP(mcpServer.URL, call)
	if err != nil {
		t.Fatalf("mcp call: %v", err)
	}
	mcpBody := new(bytes.Buffer)
	_, _ = mcpBody.ReadFrom(mcpResponse.Body)
	_ = mcpResponse.Body.Close()
	if mcpResponse.StatusCode != http.StatusOK {
		t.Fatalf("mcp status = %d body = %s", mcpResponse.StatusCode, mcpBody.String())
	}
	approval := receiver.waitFor(t, notify.TypeApprovalPending)
	if approval.OperationID == "" || approval.Risk != operations.RiskHigh || len(approval.Actions) != 2 {
		t.Fatalf("approval notification = %+v", approval)
	}
	var approveURL string
	for _, action := range approval.Actions {
		if action.Decision == "approve" {
			approveURL = action.URL
		}
	}
	if approveURL == "" {
		t.Fatalf("approve action missing: %+v", approval.Actions)
	}
	approveURL = strings.Replace(approveURL, repositoryPublicURL(t), platformServer.URL, 1)
	approveResponse, err := http.Post(approveURL, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("approve via notification: %v", err)
	}
	var approved store.Operation
	if err := json.NewDecoder(approveResponse.Body).Decode(&approved); err != nil {
		t.Fatalf("decode approved operation: %v", err)
	}
	_ = approveResponse.Body.Close()
	if approveResponse.StatusCode != http.StatusOK || approved.Status != operations.StatusSucceeded {
		t.Fatalf("approved = %d %+v", approveResponse.StatusCode, approved)
	}
	replay, err := http.Post(approveURL, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	_ = replay.Body.Close()
	if replay.StatusCode != http.StatusConflict {
		t.Fatalf("replay status = %d", replay.StatusCode)
	}

	if _, err := repository.SaveNotificationSettings(ctx, store.NotificationSettings{
		Enabled: true, WebhookURL: "http://127.0.0.1:1/unreachable", TimeoutSeconds: 1,
		EscalationAfterMinutes: 30, ReminderIntervalMinutes: 30, ApproverID: approver.ID,
	}, admin.ID); err != nil {
		t.Fatalf("save failing settings: %v", err)
	}
	started := time.Now()
	failureCall := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-business","namespace":"business","workload":"checkout-api"}}}`
	failureResponse, err := postMCP(mcpServer.URL, failureCall)
	if err != nil {
		t.Fatalf("mcp call with failing notifier: %v", err)
	}
	_ = failureResponse.Body.Close()
	if failureResponse.StatusCode != http.StatusOK || time.Since(started) > time.Second {
		t.Fatalf("notification failure blocked MCP: status=%d elapsed=%s", failureResponse.StatusCode, time.Since(started))
	}
}

func seedE2EUser(t *testing.T, repository *store.Postgres, email, name string, role auth.Role) store.User {
	t.Helper()
	hash, err := auth.HashPassword("notification-password")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user, err := repository.CreateUser(context.Background(), store.RegisterUserInput{
		Email: email, DisplayName: name, PasswordHash: hash,
	}, role)
	if err != nil {
		t.Fatalf("create user %s: %v", email, err)
	}
	return user
}

func mustE2ESigner(t *testing.T) *auth.Signer {
	t.Helper()
	signer, err := auth.NewSigner(strings.Repeat("z", 32), "notify-e2e", time.Hour)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return signer
}

func repositoryPublicURL(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("http://127.0.0.1:%d", 18080)
}

func postMCP(baseURL, body string) (*http.Response, error) {
	request, err := http.NewRequest(http.MethodPost, baseURL+"/mcp", bytes.NewBufferString(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer notify-internal-token")
	return http.DefaultClient.Do(request)
}
