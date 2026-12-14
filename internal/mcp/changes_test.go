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

func TestMCPListChangesUsesSessionScope(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	now := time.Now().UTC()
	if _, err := repo.RecordChange(context.Background(), store.ChangeInput{
		TargetID: "tgt-business", Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "镜像 checkout-api: v1 -> v2", OccurredAt: now,
	}); err != nil {
		t.Fatalf("record change: %v", err)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-changes",
		UserID:         "user-1",
		Mode:           auth.SessionModeChat,
		Scope:          auth.SessionScope{TargetID: "tgt-business"},
	})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	from := now.Add(-time.Hour).Format(time.RFC3339)
	to := now.Add(time.Hour).Format(time.RFC3339)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_changes","arguments":{"kind":"workload","from":"` + from + `","to":"` + to + `"}}}`
	response := performMCP(t, handler, token, body)
	if response.Code != http.StatusOK {
		t.Fatalf("list_changes status = %d, body = %s", response.Code, response.Body.String())
	}
	rpc := decodeRPC(t, response)
	var result toolResult
	if err := json.Unmarshal(rpc.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.IsError {
		t.Fatalf("list_changes returned error: %+v", result.Content)
	}
	encoded, _ := json.Marshal(result.StructuredContent)
	var payload struct {
		Data struct {
			Items []store.ChangeEvent `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("decode changes payload: %v; body = %s", err, encoded)
	}
	if len(payload.Data.Items) != 1 || !strings.Contains(payload.Data.Items[0].Summary, "v1 -> v2") {
		t.Fatalf("change not returned: %s", encoded)
	}
}

func TestMCPListChangesReturnsCandidatesWhenScopeAmbiguous(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	if _, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "second", Kind: "cluster", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("create second cluster: %v", err)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-changes-ambiguous",
		UserID:         "user-1",
		Mode:           auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	response := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_changes","arguments":{}}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("list_changes status = %d, body = %s", response.Code, response.Body.String())
	}
	rpc := decodeRPC(t, response)
	var result toolResult
	if err := json.Unmarshal(rpc.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.IsError {
		t.Fatalf("list_changes returned error: %+v", result.Content)
	}
	var candidate struct {
		Status     string              `json:"status"`
		Candidates []map[string]string `json:"candidates"`
	}
	if err := json.Unmarshal(toolData(t, result), &candidate); err != nil {
		t.Fatalf("decode candidate result: %v", err)
	}
	if candidate.Status != "needs_target" || len(candidate.Candidates) != 2 {
		t.Fatalf("unexpected candidate result: %+v", candidate)
	}
}
