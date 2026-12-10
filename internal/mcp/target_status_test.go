package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

type fakeTargetStatusProvider struct {
	statuses map[string]store.TargetStatus
}

func (p fakeTargetStatusProvider) Status(_ context.Context, id string) (store.TargetStatus, error) {
	status, ok := p.statuses[id]
	if !ok {
		return store.TargetStatus{}, store.ErrNotFound
	}
	return status, nil
}

func TestMCPGetTargetStatusAllMiddlewareTypes(t *testing.T) {
	repo := &fakeMCPRepository{operations: map[string]store.Operation{}}
	statuses := make(map[string]store.TargetStatus)
	for _, middlewareType := range []string{"redis", "kafka", "mysql", "nginx"} {
		id := "tgt-" + middlewareType
		statuses[id] = store.TargetStatus{
			TargetID: id,
			Status:   "connected",
			Checks:   []store.TargetCheck{{Key: middlewareType, Label: middlewareType, Status: "ok"}},
			Details:  map[string]any{"collector": middlewareType},
		}
	}
	signer, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", 3600000000000)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		TargetStatus:  fakeTargetStatusProvider{statuses: statuses},
	})

	for _, middlewareType := range []string{"redis", "kafka", "mysql", "nginx"} {
		call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_target_status","arguments":{"target_id":"tgt-`+middlewareType+`"}}}`)
		if call.Code != http.StatusOK {
			t.Fatalf("%s call status = %d", middlewareType, call.Code)
		}
		var response rpcEnvelope
		if err := json.Unmarshal(call.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode rpc: %v", err)
		}
		var result toolResult
		if err := json.Unmarshal(response.Result, &result); err != nil {
			t.Fatalf("decode tool result: %v", err)
		}
		if result.IsError {
			t.Fatalf("%s returned tool error: %+v", middlewareType, result.Content)
		}
		raw, _ := json.Marshal(result.StructuredContent)
		var structured struct {
			OperationID string             `json:"operation_id"`
			Data        store.TargetStatus `json:"data"`
		}
		if err := json.Unmarshal(raw, &structured); err != nil {
			t.Fatalf("decode structured status: %v", err)
		}
		status := structured.Data
		if structured.OperationID == "" {
			t.Fatalf("%s missing operation id: %+v", middlewareType, structured)
		}
		if status.TargetID != "tgt-"+middlewareType || status.Status != "connected" || status.Checks[0].Key != middlewareType {
			t.Fatalf("%s status mismatch: %+v", middlewareType, status)
		}
		operation := latestOperation(t, repo)
		if operation.Tool != "get_target_status" || operation.Status != "succeeded" {
			t.Fatalf("%s audit mismatch: %+v", middlewareType, operation)
		}
	}
}

func TestMCPGetTargetStatusErrors(t *testing.T) {
	repo := &fakeMCPRepository{operations: map[string]store.Operation{}}
	signer, _ := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", 3600000000000)
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		TargetStatus:  fakeTargetStatusProvider{},
	})
	calls := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_target_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_target_status","arguments":{"target_id":"missing"}}}`,
	}
	for _, request := range calls {
		call := performMCP(t, handler, testInternalToken, request)
		if call.Code != http.StatusOK {
			t.Fatalf("call status = %d", call.Code)
		}
		var response rpcEnvelope
		if err := json.Unmarshal(call.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode rpc: %v", err)
		}
		var result toolResult
		if err := json.Unmarshal(response.Result, &result); err != nil {
			t.Fatalf("decode tool result: %v", err)
		}
		if !result.IsError {
			t.Fatalf("expected error result: %+v", result)
		}
	}
	if latestOperation(t, repo).Status != "failed" {
		t.Fatalf("failed status not audited: %+v", latestOperation(t, repo))
	}
}
