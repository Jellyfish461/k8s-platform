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
	if root["truncated"] == true {
		t.Fatalf("complete diagnosis summary must not carry the generic truncation marker: %+v", root)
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

func TestShapeReadResultDiagnoseMetricsCompactsBelowClientLimit(t *testing.T) {
	series := make([]obs.MetricSeries, 0, 12)
	for seriesIndex := 0; seriesIndex < 12; seriesIndex++ {
		points := make([]obs.MetricPoint, 0, 500)
		base := time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)
		for pointIndex := 0; pointIndex < 500; pointIndex++ {
			points = append(points, obs.MetricPoint{
				Timestamp: base.Add(time.Duration(pointIndex) * time.Second),
				Value:     float64(seriesIndex) + float64(pointIndex)/100,
			})
		}
		series = append(series, obs.MetricSeries{
			Key:    "metric-" + string(rune('a'+seriesIndex)),
			Label:  "metric-" + string(rune('a'+seriesIndex)),
			Unit:   "value",
			Points: points,
			Labels: map[string]string{"pod": "checkout-" + string(rune('a'+seriesIndex))},
		})
	}
	shaped := shapeReadResultForMode(
		obs.MetricsResult{
			From:   time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC),
			To:     time.Date(2026, 12, 16, 6, 10, 0, 0, time.UTC),
			Step:   "1s",
			Series: series,
		},
		json.RawMessage(`{}`),
		auth.SessionModeDiagnose,
	)
	encoded, err := json.Marshal(shaped)
	if err != nil {
		t.Fatalf("marshal metric summary: %v", err)
	}
	if len(encoded) > diagnosisReadResultBytes || len(encoded) > 20<<10 {
		t.Fatalf("metric summary is %d bytes, want within the diagnosis/client limits", len(encoded))
	}
	var root map[string]any
	if err := json.Unmarshal(encoded, &root); err != nil {
		t.Fatalf("decode metric summary: %v", err)
	}
	rows, _ := root["series"].([]any)
	if len(rows) != len(series) {
		t.Fatalf("metric summary kept %d series, want %d", len(rows), len(series))
	}
	first, _ := rows[0].(map[string]any)
	if first["key"] != "metric-a" || first["point_count"] != float64(500) ||
		first["first_value"] == nil || first["last_value"] == nil ||
		first["min_value"] == nil || first["max_value"] == nil {
		t.Fatalf("unexpected compact metric series: %+v", first)
	}
	if root["truncated"] == true {
		t.Fatalf("metric compact summary must not carry the generic truncation marker: %+v", root)
	}
}

func TestShapeReadResultDiagnoseResourceCompactsBelowClientLimit(t *testing.T) {
	description := map[string]any{
		"resource": map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":      "checkout-api",
				"namespace": "business",
				"managedFields": []any{
					map[string]any{"manager": "kubectl", "fieldsV1": map[string]any{"f:spec": strings.Repeat("x", 20000)}},
				},
				"annotations": map[string]any{
					"kubectl.kubernetes.io/last-applied-configuration": strings.Repeat("y", 30000),
					"fault-library/original-target-port":               "3306",
				},
			},
			"spec": map[string]any{
				"template": map[string]any{"spec": map[string]any{"containers": []any{
					map[string]any{"name": "web", "image": "registry/checkout-api:v1"},
				}}},
			},
		},
		"related_pods": []any{
			map[string]any{
				"kind": "Pod",
				"metadata": map[string]any{
					"name": "checkout-api-1", "namespace": "business",
				},
				"status": map[string]any{"phase": "Running"},
			},
		},
		"events": []any{},
	}
	shaped := shapeReadResultForMode(description, json.RawMessage(`{}`), auth.SessionModeDiagnose)
	encoded, err := json.Marshal(shaped)
	if err != nil {
		t.Fatalf("marshal resource summary: %v", err)
	}
	if len(encoded) > diagnosisReadResultBytes || len(encoded) > 20<<10 {
		t.Fatalf("resource summary is %d bytes, want within the diagnosis/client limits", len(encoded))
	}
	var root map[string]any
	if err := json.Unmarshal(encoded, &root); err != nil {
		t.Fatalf("decode resource summary: %v", err)
	}
	resource, _ := root["resource"].(map[string]any)
	metadata, _ := resource["metadata"].(map[string]any)
	if metadata["name"] != "checkout-api" {
		t.Fatalf("resource summary lost identity: %+v", root)
	}
	if metadata["managedFields"] != nil {
		t.Fatalf("resource summary kept managedFields: %+v", metadata)
	}
	annotations, _ := metadata["annotations"].(map[string]any)
	if annotations["fault-library/original-target-port"] != "3306" ||
		annotations["kubectl.kubernetes.io/last-applied-configuration"] != nil {
		t.Fatalf("resource summary did not compact annotations: %+v", annotations)
	}
	if root["truncated"] == true {
		t.Fatalf("resource compact summary must not carry the generic truncation marker: %+v", root)
	}
}

func TestShapeReadResultDiagnoseCompactsKnowledgeWithoutLosingHits(t *testing.T) {
	items := make([]knowledgeSearchHit, 0, 20)
	for index := 0; index < 20; index++ {
		items = append(items, knowledgeSearchHit{
			EntryID: "kb-" + string(rune('a'+index)),
			Display: "[kb-" + string(rune('a'+index)) + "] Redis timeout SOP\n命中片段",
			Type:    "sop",
			Title:   "Redis timeout SOP",
			ChunkID: "chunk-" + string(rune('a'+index)),
			Heading: "排查步骤",
			Snippet: "检查连接池、超时与慢查询配置。",
			Body:    strings.Repeat("x", 8000),
		})
	}
	shaped := shapeReadResultForMode(
		knowledgeSearchToolResult{Items: items, Total: len(items), Page: 1, PageSize: 20},
		json.RawMessage(`{}`),
		auth.SessionModeDiagnose,
	)
	encoded, err := json.Marshal(shaped)
	if err != nil {
		t.Fatalf("marshal compact knowledge result: %v", err)
	}
	if len(encoded) > diagnosisReadResultBytes {
		t.Fatalf("compact knowledge result is %d bytes, want <= %d", len(encoded), diagnosisReadResultBytes)
	}
	var root map[string]any
	if err := json.Unmarshal(encoded, &root); err != nil {
		t.Fatalf("decode compact knowledge result: %v", err)
	}
	returned, _ := root["items"].([]any)
	if len(returned) != len(items) {
		t.Fatalf("knowledge result returned %d hits, want %d", len(returned), len(items))
	}
	if root["truncated"] == true {
		t.Fatalf("knowledge compaction should not return the generic truncation envelope: %+v", root)
	}
	first, _ := returned[0].(map[string]any)
	if first["entry_id"] != "kb-a" || first["snippet"] == "" || first["body"] != nil {
		t.Fatalf("unexpected compact knowledge hit: %+v", first)
	}
	if first["body_omitted"] != true || first["body_bytes"] != float64(8000) {
		t.Fatalf("missing body omission metadata: %+v", first)
	}
	display, _ := first["display"].(string)
	if !strings.HasPrefix(display, "[kb-a]") {
		t.Fatalf("compact display does not start with entry id: %q", display)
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

func TestMCPListResourcesFiltersByName(t *testing.T) {
	handler, _, resources, _ := newResourceMCP(t)
	resources.listResult = kube.ResourceList{
		Kind: "endpoints", Namespace: "middleware", Total: 2,
		Items: []kube.ResourceRow{
			{Namespace: "middleware", Kind: "endpoints", Name: "mysql", Status: "ready"},
			{Namespace: "middleware", Kind: "endpoints", Name: "redis", Status: "ready"},
		},
	}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":92,"method":"tools/call","params":{"name":"k8s_list","arguments":{"kind":"endpoints","namespace":"middleware","name":"mysql"}}}`)
	result := decodeToolResult(t, call)
	if result.IsError {
		t.Fatalf("k8s_list with name failed: %+v", result.Content)
	}
	var list kube.ResourceList
	if err := json.Unmarshal(toolData(t, result), &list); err != nil {
		t.Fatalf("decode resource list: %v", err)
	}
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].Name != "mysql" {
		t.Fatalf("unexpected name-filtered list: %+v", list)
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
