package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestTokenSignerVerifiesAndExpires(t *testing.T) {
	signer, err := NewTokenSigner(strings.Repeat("k", 32))
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	claims := Claims{
		JTI: "jti-1", OperationID: "op-1", ApproverID: "user-1",
		Action: "approve", ExpiresAt: time.Now().Add(time.Minute).Unix(),
	}
	token, err := signer.Sign(claims)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	verified, err := signer.Verify(token)
	if err != nil || verified.OperationID != "op-1" {
		t.Fatalf("verify = %+v, err = %v", verified, err)
	}
	if _, err := signer.Verify(token + "x"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered error = %v", err)
	}
	signer.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, err := signer.Verify(token); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expired error = %v", err)
	}
}

type fakeNotificationRepo struct {
	settings store.NotificationSettings
	actions  []store.NotificationActionInput
	mu       sync.Mutex
}

func (f *fakeNotificationRepo) GetNotificationSettings(context.Context) (store.NotificationSettings, error) {
	return f.settings, nil
}

func (f *fakeNotificationRepo) CreateNotificationAction(_ context.Context, input store.NotificationActionInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, input)
	return nil
}

func TestWebhookPayloadCarriesSignedActions(t *testing.T) {
	var payload Payload
	received := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	repo := &fakeNotificationRepo{settings: store.NotificationSettings{
		Enabled: true, WebhookURL: server.URL, TimeoutSeconds: 5,
		ApproverID: "approver-1",
	}}
	signer, _ := NewTokenSigner(strings.Repeat("s", 32))
	service := NewService(repo, signer, "https://platform.example", nil)
	err := service.Send(context.Background(), Event{
		Type: TypeApprovalPending, OperationID: "op-1", IncidentID: "inc-1",
		TargetID: "tgt-1", TargetName: "business", Title: "待审批", Risk: "high_risk",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	<-received
	if payload.Type != TypeApprovalPending || payload.OperationID != "op-1" || payload.ApproverID != "approver-1" {
		t.Fatalf("payload = %+v", payload)
	}
	if len(payload.Actions) != 2 || len(repo.actions) != 2 {
		t.Fatalf("actions = %+v repo = %+v", payload.Actions, repo.actions)
	}
	for index, action := range payload.Actions {
		token := strings.TrimPrefix(action.URL, "https://platform.example/api/v1/notification-actions/")
		claims, err := signer.Verify(token)
		if err != nil {
			t.Fatalf("verify action %d: %v", index, err)
		}
		if claims.OperationID != "op-1" || claims.ApproverID != "approver-1" {
			t.Fatalf("claims = %+v", claims)
		}
	}
}

func TestWebhookFailureIsReturnedButNotifyDoesNotBlock(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	repo := &fakeNotificationRepo{settings: store.NotificationSettings{
		Enabled: true, WebhookURL: server.URL, TimeoutSeconds: 1,
	}}
	signer, _ := NewTokenSigner(strings.Repeat("s", 32))
	service := NewService(repo, signer, "https://platform.example", nil)
	if err := service.Send(context.Background(), Event{Type: TypeIncidentOpened, IncidentID: "inc-1", Title: "故障"}); err == nil {
		t.Fatal("expected webhook failure")
	}
	done := make(chan struct{})
	go func() {
		service.Notify(context.Background(), Event{Type: TypeIncidentOpened, IncidentID: "inc-1", Title: "故障"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Notify blocked on receiver failure")
	}
}
