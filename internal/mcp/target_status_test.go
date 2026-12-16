package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/middleware"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
	"k8s-platform/internal/teststore"
)

type fixedCredentials struct {
	value string
}

func (p fixedCredentials) Credentials(context.Context, store.Target) (middleware.Credentials, error) {
	return middleware.Credentials{"value": p.value}, nil
}

type fixedCollector struct {
	name string
}

func (c fixedCollector) Name() string { return c.name }

func (c fixedCollector) Collect(_ context.Context, target store.Target, _ middleware.Credentials) ([]store.TargetCheck, map[string]any, error) {
	return []store.TargetCheck{{Key: target.Type, Label: target.Type, Status: "ok"}},
		map[string]any{"collector": target.Type}, nil
}

func TestMCPGetTargetStatusAllMiddlewareTypes(t *testing.T) {
	repository := teststore.Repository(t)
	if err := repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	collectors := []middleware.Collector{
		fixedCollector{name: "redis"}, fixedCollector{name: "kafka"},
		fixedCollector{name: "mysql"}, fixedCollector{name: "nginx"},
	}
	targetService := targets.NewService(repository, nil, nil, targets.WithMiddleware(
		middleware.NewManager(fixedCredentials{value: strings.Repeat("s", 32)}, collectors...),
	))
	statuses := make(map[string]store.TargetStatus)
	requests := make(map[string]string)
	for _, middlewareType := range []string{"redis", "kafka", "mysql", "nginx"} {
		target, err := targetService.Create(context.Background(), store.TargetInput{
			Name: "middleware-" + middlewareType, Kind: "middleware", ClusterID: "tgt-business", Type: middlewareType,
			Address: middlewareType + ".middleware", Port: 6379,
			SecretRef: &store.TargetSecretRef{
				Namespace: "middleware", Name: "middleware-credentials",
				Keys: []string{middlewareType + "-password"},
			},
		})
		if err != nil {
			t.Fatalf("create %s target: %v", middlewareType, err)
		}
		status, err := targetService.Status(context.Background(), target.ID)
		if err != nil {
			t.Fatalf("%s status: %v", middlewareType, err)
		}
		statuses[target.ID] = status
		requests[target.ID] = fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"middleware_status","arguments":{"target_id":%q}}}`, target.ID)
	}
	repo := &mcpFixture{Postgres: repository}
	signer, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		TargetStatus:  targetService,
	})

	for targetID, expected := range statuses {
		call := performMCP(t, handler, testInternalToken, requests[targetID])
		if call.Code != http.StatusOK {
			t.Fatalf("%s call status = %d", expected.TargetID, call.Code)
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
			t.Fatalf("%s returned tool error: %+v", expected.TargetID, result.Content)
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
			t.Fatalf("%s missing operation id: %+v", expected.TargetID, structured)
		}
		if status.TargetID != expected.TargetID || status.Status != "connected" || status.Checks[0].Key != expected.Checks[0].Key {
			t.Fatalf("%s status mismatch: got %+v, want %+v", expected.TargetID, status, expected)
		}
		operation := latestOperation(t, repo)
		if operation.Tool != "middleware_status" || operation.Status != "succeeded" {
			t.Fatalf("%s audit mismatch: %+v", expected.TargetID, operation)
		}
	}
}

func TestMCPGetTargetStatusErrors(t *testing.T) {
	repository := teststore.Repository(t)
	repo := &mcpFixture{Postgres: repository}
	targetService := targets.NewService(repository, nil, nil)
	signer, _ := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		TargetStatus:  targetService,
	})
	calls := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"middleware_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"middleware_status","arguments":{"target_id":"missing"}}}`,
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
