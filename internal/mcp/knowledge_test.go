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

func TestMCPSearchKnowledgeAuditsReadOnlyCall(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	entry, err := repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "Pod GoldenCrashLoop 排查 SOP", Body: "检查退出码与日志",
		Status: "published", Tags: []string{},
	})
	if err != nil {
		t.Fatalf("create knowledge entry: %v", err)
	}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"GoldenCrashLoop","type":"sop","middleware_type":"","page_size":10}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("search_knowledge status = %d, body = %s", call.Code, call.Body.String())
	}
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode search result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected search error: %+v", result.Content)
	}
	if len(result.Content) == 0 || !strings.Contains(result.Content[0]["text"].(string), entry.Title) {
		t.Fatalf("unexpected search result: %+v", result.Content)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "search_knowledge" || operation.Status != "succeeded" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
	if operation.ResultSummary == nil || !strings.Contains(*operation.ResultSummary, "返回 1 个知识条目") {
		t.Fatalf("unexpected operation summary: %s", *operation.ResultSummary)
	}

	list := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var listResponse rpcResponse
	if err := json.Unmarshal(list.Body.Bytes(), &listResponse); err != nil {
		t.Fatalf("decode tools list: %v", err)
	}
	var tools struct {
		Tools []struct {
			Name        string `json:"name"`
			Annotations struct {
				ReadOnly bool `json:"readOnlyHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	rawTools, err := json.Marshal(listResponse.Result)
	if err != nil {
		t.Fatalf("encode tools result: %v", err)
	}
	if err := json.Unmarshal(rawTools, &tools); err != nil {
		t.Fatalf("decode tools result: %v", err)
	}
	found := false
	for _, tool := range tools.Tools {
		if tool.Name == "search_knowledge" {
			found = true
			if !tool.Annotations.ReadOnly {
				t.Fatal("search_knowledge is not read-only")
			}
		}
	}
	if !found {
		t.Fatal("tools/list missing search_knowledge")
	}
}

func TestMCPSearchKnowledgeDefaultsToSessionScope(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	targetA, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "cluster-a", Kind: "cluster", KubeconfigPath: "/tmp/cluster-a",
		Profile: &store.ClusterProfile{Environment: "prod"},
	})
	if err != nil {
		t.Fatalf("create cluster a: %v", err)
	}
	targetB, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "cluster-b", Kind: "cluster", KubeconfigPath: "/tmp/cluster-b",
		Profile: &store.ClusterProfile{Environment: "staging"},
	})
	if err != nil {
		t.Fatalf("create cluster b: %v", err)
	}
	for _, input := range []store.KnowledgeInput{
		{Type: "sop", Title: "Redis 集群 A 专属 SOP", Body: "检查 A 集群 Redis。", Status: "published", Tags: []string{}, Scope: store.ScopeRef{TargetID: targetA.ID}},
		{Type: "sop", Title: "Redis 全局 SOP", Body: "检查全局 Redis。", Status: "published", Tags: []string{}},
	} {
		if _, err := repo.CreateKnowledgeEntry(context.Background(), input); err != nil {
			t.Fatalf("create knowledge entry %s: %v", input.Title, err)
		}
	}

	search := func(targetID string) string {
		t.Helper()
		token, _, err := signer.Sign(auth.SessionIdentity{
			ConversationID: "conv-" + targetID,
			UserID:         "user-1",
			Mode:           auth.SessionModeChat,
			Scope:          auth.SessionScope{TargetID: targetID},
		})
		if err != nil {
			t.Fatalf("sign session: %v", err)
		}
		call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"Redis","page_size":20}}}`)
		if call.Code != http.StatusOK {
			t.Fatalf("search_knowledge status = %d, body = %s", call.Code, call.Body.String())
		}
		response := decodeRPC(t, call)
		var result toolResult
		if err := json.Unmarshal(response.Result, &result); err != nil {
			t.Fatalf("decode search result: %v", err)
		}
		if result.IsError || len(result.Content) == 0 {
			t.Fatalf("unexpected search result: %+v", result)
		}
		return result.Content[0]["text"].(string)
	}

	if text := search(targetA.ID); !strings.Contains(text, "Redis 集群 A 专属 SOP") || !strings.Contains(text, "Redis 全局 SOP") {
		t.Fatalf("cluster A search result = %s", text)
	}
	if text := search(targetB.ID); strings.Contains(text, "Redis 集群 A 专属 SOP") {
		t.Fatalf("cluster B leaked cluster A knowledge: %s", text)
	}
}
