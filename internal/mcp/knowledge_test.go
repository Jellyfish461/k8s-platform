package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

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
