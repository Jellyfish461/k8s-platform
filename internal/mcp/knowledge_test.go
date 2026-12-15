package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/knowledge"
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
	if operation.ResultSummary == nil || !strings.Contains(*operation.ResultSummary, "个知识片段") {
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
		{Type: "sop", Title: "Redis 集群 A Prod SOP", Body: "检查 A 集群生产 Redis。", Status: "published", Tags: []string{}, Scope: store.ScopeRef{TargetID: targetA.ID, Environment: "prod"}},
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

	if text := search(targetA.ID); !strings.Contains(text, "Redis 集群 A 专属 SOP") ||
		!strings.Contains(text, "Redis 集群 A Prod SOP") ||
		!strings.Contains(text, "Redis 全局 SOP") {
		t.Fatalf("cluster A search result = %s", text)
	}
	if text := search(targetB.ID); strings.Contains(text, "Redis 集群 A 专属 SOP") ||
		strings.Contains(text, "Redis 集群 A Prod SOP") {
		t.Fatalf("cluster B leaked cluster A knowledge: %s", text)
	}
}

func TestMCPSearchKnowledgeReturnsChunkAndFullText(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	service := knowledge.NewService(repo, nil, time.Second)
	entry, err := service.Create(context.Background(), store.KnowledgeInput{
		Type:    "sop",
		Title:   "Redis 连接被拒绝分块 SOP",
		Summary: "按步骤定位连接失败。",
		Body: `# Redis 连接被拒绝分块 SOP

## 适用信号

适用信号：connection refused、连接被拒绝。

## 排查步骤

1. 检查 Redis 监听地址。
2. 检查 maxclients 与客户端连接池。

## 处置建议

恢复实例后验证写入与读取。`,
		Tags:   []string{"redis", "连接"},
		Status: "published",
	})
	if err != nil {
		t.Fatalf("create knowledge entry: %v", err)
	}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"监听地址","page_size":10}}}`)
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
	var page store.KnowledgePage
	if err := json.Unmarshal([]byte(result.Content[0]["text"].(string)), &page); err != nil {
		t.Fatalf("decode knowledge page: %v", err)
	}
	if len(page.Items) == 0 {
		t.Fatal("search returned no chunk")
	}
	hit := page.Items[0]
	if hit.ID != entry.ID || hit.ChunkID == "" || !strings.HasPrefix(hit.Heading, "排查步骤") ||
		!strings.Contains(hit.Heading, "检查 Redis 监听地址") {
		t.Fatalf("unexpected chunk hit: %+v", hit)
	}
	if !strings.Contains(hit.Snippet, "监听地址") || len(hit.MatchChannels) == 0 {
		t.Fatalf("unexpected snippet/channels: %+v", hit)
	}

	full := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_knowledge_entry","arguments":{"entry_id":"`+entry.ID+`"}}}`)
	if full.Code != http.StatusOK {
		t.Fatalf("get_knowledge_entry status = %d, body = %s", full.Code, full.Body.String())
	}
	fullResponse := decodeRPC(t, full)
	var fullResult toolResult
	if err := json.Unmarshal(fullResponse.Result, &fullResult); err != nil {
		t.Fatalf("decode full result: %v", err)
	}
	if fullResult.IsError || len(fullResult.Content) == 0 {
		t.Fatalf("unexpected full result: %+v", fullResult)
	}
	text := fullResult.Content[0]["text"].(string)
	if !strings.Contains(text, "恢复实例后验证写入与读取") || !strings.Contains(text, `"chunks"`) {
		t.Fatalf("full text missing body or chunks: %s", text)
	}
}

func TestMCPGetKnowledgeEntryEnforcesScopeAndPublished(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	targetA, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "get-cluster-a", Kind: "cluster", KubeconfigPath: "/tmp/get-cluster-a",
		Profile: &store.ClusterProfile{Environment: "prod"},
	})
	if err != nil {
		t.Fatalf("create cluster a: %v", err)
	}
	targetB, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "get-cluster-b", Kind: "cluster", KubeconfigPath: "/tmp/get-cluster-b",
		Profile: &store.ClusterProfile{Environment: "staging"},
	})
	if err != nil {
		t.Fatalf("create cluster b: %v", err)
	}
	scoped, err := repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "A 集群专属全文", Body: "A only", Status: "published",
		Tags: []string{}, Scope: store.ScopeRef{TargetID: targetA.ID},
	})
	if err != nil {
		t.Fatalf("create scoped entry: %v", err)
	}
	draft, err := repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "未发布全文", Body: "draft only", Status: "draft", Tags: []string{},
	})
	if err != nil {
		t.Fatalf("create draft entry: %v", err)
	}

	call := func(targetID, entryID string) toolResult {
		t.Helper()
		token, _, err := signer.Sign(auth.SessionIdentity{
			ConversationID: "conv-get-" + targetID,
			UserID:         "user-1",
			Mode:           auth.SessionModeChat,
			Scope:          auth.SessionScope{TargetID: targetID},
		})
		if err != nil {
			t.Fatalf("sign session: %v", err)
		}
		response := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_knowledge_entry","arguments":{"entry_id":"`+entryID+`"}}}`)
		if response.Code != http.StatusOK {
			t.Fatalf("get_knowledge_entry status = %d, body = %s", response.Code, response.Body.String())
		}
		rpc := decodeRPC(t, response)
		var result toolResult
		if err := json.Unmarshal(rpc.Result, &result); err != nil {
			t.Fatalf("decode get result: %v", err)
		}
		return result
	}

	if result := call(targetA.ID, scoped.ID); result.IsError {
		t.Fatalf("cluster A should read its scoped entry: %+v", result.Content)
	}
	if result := call(targetB.ID, scoped.ID); !result.IsError {
		t.Fatalf("cluster B leaked cluster A entry: %+v", result.Content)
	}
	if result := call(targetA.ID, draft.ID); !result.IsError {
		t.Fatalf("draft entry was readable: %+v", result.Content)
	}
}

func TestMCPGetKnowledgeEntryResolvesUniqueClusterAndReturnsCandidates(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	entry, err := repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "business scoped entry", Body: "business only",
		Status: "published", Tags: []string{}, Scope: store.ScopeRef{TargetID: "tgt-business"},
	})
	if err != nil {
		t.Fatalf("create scoped entry: %v", err)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-get-unscoped",
		UserID:         "user-1",
		Mode:           auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign unscoped token: %v", err)
	}
	call := func() toolResult {
		t.Helper()
		response := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_knowledge_entry","arguments":{"entry_id":"`+entry.ID+`"}}}`)
		return decodeToolResult(t, response)
	}
	if result := call(); result.IsError {
		t.Fatalf("unique cluster should resolve get_knowledge_entry: %+v", result.Content)
	}

	if _, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "second", Kind: "cluster", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("create second target: %v", err)
	}
	result := call()
	if result.IsError {
		t.Fatalf("ambiguous target should return candidates, not an error: %+v", result.Content)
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

func TestMCPSearchKnowledgeRecordsIncidentReferences(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	incident, _, err := repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "mcp-search-ref",
		Name:        "RedisLatencyHigh",
		Message:     "Redis command timed out",
		Severity:    "warning",
		Status:      "firing",
		Labels:      map[string]string{"middleware_type": "redis"},
	}, "mcp-search-ref", nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-search-ref",
		UserID:         "user-1",
		Mode:           auth.SessionModeChat,
		Scope:          auth.SessionScope{IncidentID: incident.ID},
	})
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"Redis 超时","page_size":10}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("search_knowledge status = %d, body = %s", call.Code, call.Body.String())
	}
	refs, err := repo.ListIncidentKnowledgeRefs(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("list incident refs: %v", err)
	}
	found := false
	for _, ref := range refs {
		if ref.Source == "agent_search" && ref.EntryID != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("agent search refs not recorded: %+v", refs)
	}
}
