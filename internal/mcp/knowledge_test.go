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
	var page knowledgeSearchToolResult
	if err := json.Unmarshal([]byte(result.Content[0]["text"].(string)), &page); err != nil {
		t.Fatalf("decode knowledge search result: %v", err)
	}
	if len(page.Items) == 0 {
		t.Fatal("search returned no chunk")
	}
	for _, item := range page.Items {
		if item.EntryID == "" || !strings.HasPrefix(item.Display, "["+item.EntryID+"]") {
			t.Fatalf("search item is missing entry_id or display prefix: %+v", item)
		}
	}
	hit := page.Items[0]
	if hit.EntryID != entry.ID || hit.ChunkID == "" || !strings.HasPrefix(hit.Heading, "排查步骤") ||
		!strings.Contains(hit.Heading, "检查 Redis 监听地址") {
		t.Fatalf("unexpected chunk hit: %+v", hit)
	}
	if !strings.Contains(hit.Snippet, "监听地址") || len(hit.MatchChannels) == 0 {
		t.Fatalf("unexpected snippet/channels: %+v", hit)
	}
	if !strings.HasPrefix(hit.Display, "["+entry.ID+"]") {
		t.Fatalf("search result does not start with entry id: %q", hit.Display)
	}
	if !strings.Contains(hit.Body, "恢复实例后验证写入与读取") {
		t.Fatalf("search result missing full body: %s", hit.Body)
	}

	aliasCall := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"query":"监听地址","page_size":10}}}`)
	if aliasCall.Code != http.StatusOK {
		t.Fatalf("search_knowledge query alias status = %d, body = %s", aliasCall.Code, aliasCall.Body.String())
	}
	aliasResponse := decodeRPC(t, aliasCall)
	var aliasResult toolResult
	if err := json.Unmarshal(aliasResponse.Result, &aliasResult); err != nil {
		t.Fatalf("decode aliased search result: %v", err)
	}
	if aliasResult.IsError {
		t.Fatalf("search_knowledge query alias failed: %+v", aliasResult.Content)
	}
}

func TestMCPSearchKnowledgeEnforcesScopeAndPublished(t *testing.T) {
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

	call := func(targetID, query string) toolResult {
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
		response := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"`+query+`","page_size":20}}}`)
		if response.Code != http.StatusOK {
			t.Fatalf("search_knowledge status = %d, body = %s", response.Code, response.Body.String())
		}
		rpc := decodeRPC(t, response)
		var result toolResult
		if err := json.Unmarshal(rpc.Result, &result); err != nil {
			t.Fatalf("decode search result: %v", err)
		}
		return result
	}

	containsEntry := func(result toolResult, entryID string) bool {
		t.Helper()
		if result.IsError {
			t.Fatalf("search failed: %+v", result.Content)
		}
		var page knowledgeSearchToolResult
		if err := json.Unmarshal(toolData(t, result), &page); err != nil {
			t.Fatalf("decode search result: %v", err)
		}
		for _, item := range page.Items {
			if item.EntryID == entryID {
				return true
			}
		}
		return false
	}
	if !containsEntry(call(targetA.ID, "A 集群专属全文"), scoped.ID) {
		t.Fatal("cluster A search did not return its scoped entry")
	}
	if containsEntry(call(targetB.ID, "A 集群专属全文"), scoped.ID) {
		t.Fatal("cluster B search leaked cluster A entry")
	}
	if containsEntry(call(targetA.ID, "未发布全文"), draft.ID) {
		t.Fatal("search returned an unpublished draft")
	}
}

func TestMCPSearchKnowledgeResolvesUniqueClusterAndReturnsCandidates(t *testing.T) {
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
		response := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"business scoped entry","page_size":5}}}`)
		return decodeToolResult(t, response)
	}
	if result := call(); result.IsError {
		t.Fatalf("unique cluster should resolve search_knowledge: %+v", result.Content)
	}
	if result := call(); !strings.Contains(result.Content[0]["text"].(string), entry.ID) {
		t.Fatalf("search result missing entry ID %s: %+v", entry.ID, result.Content)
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
