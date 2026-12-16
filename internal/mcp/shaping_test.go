package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/obs"
)

func TestShapeReadResultCapsListsAndBytes(t *testing.T) {
	items := make([]any, 0, 40)
	for index := 0; index < 40; index++ {
		items = append(items, map[string]any{
			"name":  "item-" + strings.Repeat("x", 400),
			"index": index,
		})
	}
	shaped := shapeReadResult(map[string]any{"items": items}, json.RawMessage(`{}`))
	encoded, err := json.Marshal(shaped)
	if err != nil {
		t.Fatalf("marshal shaped result: %v", err)
	}
	if len(encoded) > defaultReadResultBytes {
		t.Fatalf("shaped result is %d bytes, want <= %d", len(encoded), defaultReadResultBytes)
	}
	root, ok := shaped.(map[string]any)
	if !ok {
		t.Fatalf("shaped result type = %T", shaped)
	}
	if root["truncated"] != true {
		t.Fatalf("missing truncated marker: %+v", root)
	}
	hint, _ := root["hint"].(string)
	if !strings.Contains(hint, "full=true") {
		t.Fatalf("missing narrowing hint: %q", hint)
	}

	full := shapeReadResult(map[string]any{"items": items}, json.RawMessage(`{"full":true}`))
	fullEncoded, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full result: %v", err)
	}
	if len(fullEncoded) <= len(encoded) {
		t.Fatalf("full result was not larger: full=%d shaped=%d", len(fullEncoded), len(encoded))
	}
}

func TestShapeReadResultDiagnoseReturnsAllThirtyRows(t *testing.T) {
	items := make([]any, 0, 30)
	for index := 0; index < 30; index++ {
		items = append(items, map[string]any{
			"namespace": "business",
			"kind":      "pods",
			"name":      "checkout-" + string(rune('a'+index)),
			"status":    "Running",
		})
	}
	shaped := shapeReadResultForMode(
		map[string]any{"items": items, "total": len(items)},
		json.RawMessage(`{}`),
		auth.SessionModeDiagnose,
	)
	encoded, err := json.Marshal(shaped)
	if err != nil {
		t.Fatalf("marshal diagnosis result: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(encoded, &root); err != nil {
		t.Fatalf("decode diagnosis result: %v", err)
	}
	returned, _ := root["items"].([]any)
	if len(returned) != 30 {
		t.Fatalf("diagnose returned %d rows, want all 30", len(returned))
	}
	if root["truncated"] == true {
		t.Fatalf("diagnose result was unexpectedly truncated: %+v", root)
	}
}

func TestShapeReadResultDiagnoseSummarizesOversizeWithoutRequery(t *testing.T) {
	items := make([]any, 0, 30)
	for index := 0; index < 30; index++ {
		items = append(items, map[string]any{
			"namespace": "business",
			"kind":      "pods",
			"name":      "checkout-" + string(rune('a'+index)),
			"status":    "CrashLoopBackOff",
			"message":   strings.Repeat("x", 4000),
		})
	}
	shaped := shapeReadResultForMode(
		map[string]any{"items": items, "total": len(items)},
		json.RawMessage(`{}`),
		auth.SessionModeDiagnose,
	)
	encoded, err := json.Marshal(shaped)
	if err != nil {
		t.Fatalf("marshal diagnosis summary: %v", err)
	}
	if len(encoded) > diagnosisReadResultBytes {
		t.Fatalf("diagnosis summary is %d bytes, want <= %d", len(encoded), diagnosisReadResultBytes)
	}
	var root map[string]any
	if err := json.Unmarshal(encoded, &root); err != nil {
		t.Fatalf("decode diagnosis summary: %v", err)
	}
	if root["truncated"] != true {
		t.Fatalf("missing summary marker: %+v", root)
	}
	statusCounts, _ := root["status_counts"].(map[string]any)
	if statusCounts["CrashLoopBackOff"] != float64(30) {
		t.Fatalf("status counts = %+v", statusCounts)
	}
	names, _ := root["names"].([]any)
	if len(names) != 30 {
		t.Fatalf("summary has %d omitted names, want 30", len(names))
	}
	hint, _ := root["hint"].(string)
	if !strings.Contains(hint, "不要重复查询") || strings.Contains(hint, "收窄查询") {
		t.Fatalf("diagnosis hint still induces requery: %q", hint)
	}
}

func TestMCPListResourcesFiltersStatusAndTruncates(t *testing.T) {
	handler, repo, resources, _ := newResourceMCP(t)
	rows := make([]kube.ResourceRow, 0, 12)
	for index := 0; index < 12; index++ {
		status := "Running"
		if index%2 == 0 {
			status = "CrashLoopBackOff"
		}
		rows = append(rows, kube.ResourceRow{
			Namespace: "business", Kind: "pods", Name: "checkout-" + string(rune('a'+index)),
			Ready: "0/1", Status: status, Restarts: int64(index), Node: "k8s-worker1", Age: "3m",
		})
	}
	resources.listResult = kube.ResourceList{Kind: "pods", Namespace: "business", Total: len(rows), Items: rows}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":91,"method":"tools/call","params":{"name":"k8s_list","arguments":{"kind":"pods","namespace":"business","status":"CrashLoopBackOff","limit":3}}}`)
	result := decodeToolResult(t, call)
	if result.IsError {
		t.Fatalf("k8s_list failed: %+v", result.Content)
	}
	var list kube.ResourceList
	if err := json.Unmarshal(toolData(t, result), &list); err != nil {
		t.Fatalf("decode resource list: %v", err)
	}
	if list.Total != 6 || len(list.Items) != 3 {
		t.Fatalf("unexpected filtered list: total=%d items=%d", list.Total, len(list.Items))
	}
	for _, item := range list.Items {
		if item.Status != "CrashLoopBackOff" {
			t.Fatalf("status filter leaked %+v", item)
		}
	}
	var envelope map[string]any
	if err := json.Unmarshal(mustRawJSON(t, result.StructuredContent), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	data, _ := envelope["data"].(map[string]any)
	if data["truncated"] != true {
		t.Fatalf("missing truncation marker: %+v", data)
	}
	if operation := latestOperation(t, repo); operation.Tool != "k8s_list" || operation.Status != "succeeded" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
}

func TestAggregateLogPatternsGroupsDynamicValues(t *testing.T) {
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	result := obs.LogsResult{
		Query: `{namespace="business"}`,
		From:  base,
		To:    base.Add(10 * time.Minute),
		Entries: []obs.LogEntry{
			{Timestamp: base, Pod: "checkout-1", Line: "request 111 failed after 120ms"},
			{Timestamp: base.Add(time.Second), Pod: "checkout-1", Line: "request 982 failed after 87ms"},
			{Timestamp: base.Add(2 * time.Second), Pod: "checkout-2", Line: "ready"},
		},
	}
	patterns := aggregateLogPatterns(result, "")
	if patterns.TotalEntries != 3 || patterns.PatternCount != 2 {
		t.Fatalf("unexpected patterns: %+v", patterns)
	}
	if patterns.Patterns[0].Count != 2 {
		t.Fatalf("top pattern count = %d, want 2", patterns.Patterns[0].Count)
	}
	if !strings.Contains(patterns.Patterns[0].Pattern, "<n>") {
		t.Fatalf("dynamic numbers were not normalized: %q", patterns.Patterns[0].Pattern)
	}
	expanded := aggregateLogPatterns(result, patterns.Patterns[1].Pattern)
	if expanded.TotalEntries != 1 {
		t.Fatalf("pattern expansion returned %d entries, want 1", expanded.TotalEntries)
	}
}
