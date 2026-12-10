package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"k8s-platform/internal/store"
)

type fakeKnowledgeSearcher struct {
	filters []store.KnowledgeFilter
	page    store.KnowledgePage
	err     error
}

func (f *fakeKnowledgeSearcher) Search(_ context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error) {
	f.filters = append(f.filters, filter)
	return f.page, f.err
}

func TestMCPSearchKnowledgeAuditsReadOnlyCall(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	searcher := &fakeKnowledgeSearcher{page: store.KnowledgePage{
		Items: []store.KnowledgeEntry{{
			ID: "SOP-CrashLoop", Type: "sop", Title: "Pod CrashLoopBackOff 排查 SOP",
			Status: "published", Tags: []string{}, ReferencedByRules: []string{},
		}},
		Total: 1, Page: 1, PageSize: 20,
	}}
	handler = NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		Knowledge:     searcher,
	})

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"CrashLoop","type":"sop","middleware_type":"","page_size":10}}}`)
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
	if len(searcher.filters) != 1 || searcher.filters[0].Query != "CrashLoop" ||
		searcher.filters[0].Status != "published" || searcher.filters[0].PageSize != 10 {
		t.Fatalf("unexpected search filters: %+v", searcher.filters)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "search_knowledge" || operation.Status != "succeeded" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
	if operation.ResultSummary == nil || !strings.Contains(*operation.ResultSummary, "返回 1 个知识条目") {
		t.Fatalf("unexpected operation summary: %+v", operation.ResultSummary)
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

func (f *fakeMCPRepository) SearchKnowledge(context.Context, store.KnowledgeFilter) (store.KnowledgePage, error) {
	return store.KnowledgePage{}, nil
}
