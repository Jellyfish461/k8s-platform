package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

func TestMCPGetIncidentIncludesRecentChanges(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	now := time.Now().UTC()
	if _, err := repo.RecordChange(context.Background(), store.ChangeInput{
		TargetID: "tgt-business", Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "镜像 checkout-api: v1 -> v2", OccurredAt: now,
	}); err != nil {
		t.Fatalf("record change: %v", err)
	}
	if _, err := repo.RecordChange(context.Background(), store.ChangeInput{
		TargetID: "tgt-business", Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "两小时前的旧变更", OccurredAt: now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("record old change: %v", err)
	}

	call := performMCP(t, handler, testInternalToken,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_incident","arguments":{"incident_id":"`+repo.incident.ID+`"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("get_incident status = %d, body = %s", call.Code, call.Body.String())
	}
	rpc := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(rpc.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.IsError {
		t.Fatalf("get_incident returned error: %+v", result.Content)
	}
	var detail struct {
		Changes []store.ChangeEvent `json:"changes"`
	}
	if err := json.Unmarshal(toolData(t, result), &detail); err != nil {
		t.Fatalf("decode incident detail: %v", err)
	}
	if len(detail.Changes) != 1 || !strings.Contains(detail.Changes[0].Summary, "v1 -> v2") {
		t.Fatalf("recent change not returned: %+v", detail.Changes)
	}
}

func TestMCPGetIncidentUsesIncidentTargetWhenSessionScopeIsAmbiguous(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	if _, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "second", Kind: "cluster", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("create second cluster: %v", err)
	}
	if _, err := repo.RecordChange(context.Background(), store.ChangeInput{
		TargetID: "tgt-business", Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "故障对象的最近变更", OccurredAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("record change: %v", err)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-incident-changes-ambiguous",
		UserID:         "user-1",
		Mode:           auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	call := performMCP(t, handler, token,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_incident","arguments":{"incident_id":"`+repo.incident.ID+`"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("get_incident status = %d, body = %s", call.Code, call.Body.String())
	}
	rpc := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(rpc.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.IsError {
		t.Fatalf("get_incident returned error: %+v", result.Content)
	}
	var detail struct {
		Changes []store.ChangeEvent `json:"changes"`
	}
	if err := json.Unmarshal(toolData(t, result), &detail); err != nil {
		t.Fatalf("decode incident detail: %v", err)
	}
	if len(detail.Changes) != 1 || detail.Changes[0].Name != "checkout-api" {
		t.Fatalf("incident target changes not returned: %+v", detail.Changes)
	}
}
