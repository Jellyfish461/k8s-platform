package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

func mcpSessionToken(
	t *testing.T,
	signer *auth.SessionSigner,
	mode auth.SessionMode,
	targetID string,
) string {
	t.Helper()
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-" + string(mode) + "-" + targetID,
		UserID:         "viewer-1",
		Mode:           mode,
		Scope:          auth.SessionScope{TargetID: targetID},
	})
	if err != nil {
		t.Fatalf("sign %s session token: %v", mode, err)
	}
	return token
}

func callMCPTool(
	t *testing.T,
	handler http.Handler,
	token, name, arguments string,
) toolResult {
	t.Helper()
	body := fmt.Sprintf(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`,
		name, arguments,
	)
	result := decodeToolResult(t, performMCP(t, handler, token, body))
	if result.IsError {
		t.Fatalf("%s failed: %+v", name, result.Content)
	}
	return result
}

func TestMCPChatListCapsRowsAndFullReturnsAll(t *testing.T) {
	handler, _, resources, signer := newResourceMCP(t)
	rows := make([]kube.ResourceRow, 0, 40)
	for index := 0; index < 40; index++ {
		rows = append(rows, kube.ResourceRow{
			Namespace: "business",
			Kind:      "pods",
			Name:      fmt.Sprintf("item-%02d-%s", index, strings.Repeat("x", 400)),
			Status:    "Running",
		})
	}
	resources.listResult = kube.ResourceList{
		Kind: "pods", Namespace: "business", Total: len(rows), Items: rows,
	}
	token := mcpSessionToken(t, signer, auth.SessionModeChat, "tgt-business")

	shaped := callMCPTool(
		t, handler, token, "k8s_list",
		`{"kind":"pods","namespace":"business"}`,
	)
	shapedData := toolData(t, shaped)
	var summary struct {
		Items     []kube.ResourceRow `json:"items"`
		Truncated bool               `json:"truncated"`
		Hint      string             `json:"hint"`
	}
	if err := json.Unmarshal(shapedData, &summary); err != nil {
		t.Fatalf("decode shaped chat list: %v", err)
	}
	if !summary.Truncated || len(summary.Items) >= len(rows) {
		t.Fatalf("chat list was not capped: items=%d truncated=%v", len(summary.Items), summary.Truncated)
	}
	if !strings.Contains(summary.Hint, "full=true") {
		t.Fatalf("chat list hint does not offer full=true: %q", summary.Hint)
	}
	if len(shapedData) > 12<<10 {
		t.Fatalf("shaped chat result is %d bytes, want <= %d", len(shapedData), 12<<10)
	}

	full := callMCPTool(
		t, handler, token, "k8s_list",
		`{"kind":"pods","namespace":"business","full":true}`,
	)
	fullData := toolData(t, full)
	var fullList kube.ResourceList
	if err := json.Unmarshal(fullData, &fullList); err != nil {
		t.Fatalf("decode full chat list: %v", err)
	}
	if len(fullList.Items) != len(rows) {
		t.Fatalf("full chat list returned %d rows, want %d", len(fullList.Items), len(rows))
	}
	if len(fullData) <= len(shapedData) {
		t.Fatalf("full result was not larger: full=%d shaped=%d", len(fullData), len(shapedData))
	}
}

func TestMCPDiagnoseListReturnsAllThirtyRows(t *testing.T) {
	handler, _, resources, signer := newResourceMCP(t)
	rows := make([]kube.ResourceRow, 0, 30)
	for index := 0; index < 30; index++ {
		rows = append(rows, kube.ResourceRow{
			Namespace: "business",
			Kind:      "pods",
			Name:      fmt.Sprintf("checkout-%02d", index),
			Status:    "Running",
		})
	}
	resources.listResult = kube.ResourceList{
		Kind: "pods", Namespace: "business", Total: len(rows), Items: rows,
	}
	token := mcpSessionToken(t, signer, auth.SessionModeDiagnose, "tgt-business")

	result := callMCPTool(
		t, handler, token, "k8s_list",
		`{"kind":"pods","namespace":"business"}`,
	)
	var list struct {
		Items     []kube.ResourceRow `json:"items"`
		Truncated bool               `json:"truncated"`
	}
	if err := json.Unmarshal(toolData(t, result), &list); err != nil {
		t.Fatalf("decode diagnosis list: %v", err)
	}
	if len(list.Items) != 30 || list.Truncated {
		t.Fatalf("diagnose returned items=%d truncated=%v, want all 30", len(list.Items), list.Truncated)
	}
}

func TestMCPDiagnoseOversizeListSummarizesWithoutRequery(t *testing.T) {
	handler, _, resources, signer := newResourceMCP(t)
	rows := make([]kube.ResourceRow, 0, 30)
	for index := 0; index < 30; index++ {
		rows = append(rows, kube.ResourceRow{
			Namespace: "business",
			Kind:      "pods",
			Name:      fmt.Sprintf("checkout-%02d", index),
			Status:    "CrashLoopBackOff",
			Message:   strings.Repeat("x", 4000),
		})
	}
	resources.listResult = kube.ResourceList{
		Kind: "pods", Namespace: "business", Total: len(rows), Items: rows,
	}
	token := mcpSessionToken(t, signer, auth.SessionModeDiagnose, "tgt-business")

	result := callMCPTool(
		t, handler, token, "k8s_list",
		`{"kind":"pods","namespace":"business"}`,
	)
	data := toolData(t, result)
	if len(data) > 18<<10 {
		t.Fatalf("diagnosis summary is %d bytes, want <= %d", len(data), 18<<10)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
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
		t.Fatalf("summary has %d names, want 30", len(names))
	}
	hint, _ := root["hint"].(string)
	if !strings.Contains(hint, "不要重复查询") || strings.Contains(hint, "收窄查询") {
		t.Fatalf("diagnosis hint still induces requery: %q", hint)
	}
}

func TestMCPDiagnoseMetricsCompactBelowClientLimit(t *testing.T) {
	base := time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		result := make([]map[string]any, 0, 12)
		for seriesIndex := 0; seriesIndex < 12; seriesIndex++ {
			values := make([][]string, 0, 500)
			for pointIndex := 0; pointIndex < 500; pointIndex++ {
				timestamp := base.Add(time.Duration(pointIndex) * time.Second)
				values = append(values, []string{
					strconv.FormatInt(timestamp.Unix(), 10),
					strconv.FormatFloat(float64(seriesIndex)+float64(pointIndex)/100, 'f', 2, 64),
				})
			}
			key := "metric-" + string(rune('a'+seriesIndex))
			result = append(result, map[string]any{
				"metric": map[string]string{
					"__name__": key,
					"pod":      "checkout-" + string(rune('a'+seriesIndex)),
				},
				"values": values,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "matrix",
				"result":     result,
			},
		})
	}))
	t.Cleanup(prometheus.Close)
	handler, _, signer, _ := newTestMCPObservability(t, prometheus.URL, "")
	token := mcpSessionToken(t, signer, auth.SessionModeDiagnose, "tgt-business")

	result := callMCPTool(
		t, handler, token, "promql_query",
		`{"query":"up","start":"2026-12-16T06:00:00Z","end":"2026-12-16T06:10:00Z","step":"1s"}`,
	)
	data := toolData(t, result)
	if len(data) > 18<<10 || len(data) > 20<<10 {
		t.Fatalf("metric summary is %d bytes, want within the diagnosis/client limits", len(data))
	}
	var root struct {
		Series []struct {
			Key        string   `json:"key"`
			PointCount int      `json:"point_count"`
			FirstValue *float64 `json:"first_value"`
			LastValue  *float64 `json:"last_value"`
			MinValue   *float64 `json:"min_value"`
			MaxValue   *float64 `json:"max_value"`
		} `json:"series"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("decode metric summary: %v", err)
	}
	if len(root.Series) != 12 || root.Truncated {
		t.Fatalf("metric summary kept %d series, truncated=%v", len(root.Series), root.Truncated)
	}
	first := root.Series[0]
	if first.Key != "metric-a" || first.PointCount != 500 ||
		first.FirstValue == nil || first.LastValue == nil ||
		first.MinValue == nil || first.MaxValue == nil {
		t.Fatalf("unexpected compact metric series: %+v", first)
	}
}

func TestMCPDiagnoseResourceCompactsBelowClientLimit(t *testing.T) {
	handler, _, resources, signer := newResourceMCP(t)
	description := kube.ResourceDescription{
		Resource: kube.ResourceResult{
			APIVersion: "apps/v1",
			Kind:       "Deployment",
			Metadata: map[string]any{
				"name":      "checkout-api",
				"namespace": "business",
				"managedFields": []any{
					map[string]any{
						"manager":  "kubectl",
						"fieldsV1": map[string]any{"f:spec": strings.Repeat("x", 20000)},
					},
				},
				"annotations": map[string]any{
					"kubectl.kubernetes.io/last-applied-configuration": strings.Repeat("y", 30000),
					"fault-library/original-target-port":               "3306",
				},
			},
			Spec: map[string]any{
				"template": map[string]any{"spec": map[string]any{"containers": []any{
					map[string]any{"name": "web", "image": "registry/checkout-api:v1"},
				}}},
			},
		},
		RelatedPods: []kube.ResourceResult{{
			Kind:     "Pod",
			Metadata: map[string]any{"name": "checkout-api-1", "namespace": "business"},
			Status:   map[string]any{"phase": "Running"},
		}},
	}
	resources.describeResult = &description
	token := mcpSessionToken(t, signer, auth.SessionModeDiagnose, "tgt-business")

	result := callMCPTool(
		t, handler, token, "k8s_get",
		`{"kind":"Deployment","namespace":"business","name":"checkout-api"}`,
	)
	data := toolData(t, result)
	if len(data) > 18<<10 || len(data) > 20<<10 {
		t.Fatalf("resource summary is %d bytes, want within the diagnosis/client limits", len(data))
	}
	var root struct {
		Resource struct {
			Metadata map[string]any `json:"metadata"`
		} `json:"resource"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("decode resource summary: %v", err)
	}
	if root.Resource.Metadata["name"] != "checkout-api" {
		t.Fatalf("resource summary lost identity: %+v", root)
	}
	if _, exists := root.Resource.Metadata["managedFields"]; exists {
		t.Fatalf("resource summary kept managedFields: %+v", root.Resource.Metadata)
	}
	annotations, _ := root.Resource.Metadata["annotations"].(map[string]any)
	if annotations["fault-library/original-target-port"] != "3306" {
		t.Fatalf("resource summary lost useful annotation: %+v", annotations)
	}
	if _, exists := annotations["kubectl.kubernetes.io/last-applied-configuration"]; exists {
		t.Fatalf("resource summary kept last-applied annotation: %+v", annotations)
	}
	if root.Truncated {
		t.Fatalf("resource summary must not carry the generic truncation marker: %+v", root)
	}
}

type fakeKnowledgeSearcher struct {
	page store.KnowledgePage
}

func (f fakeKnowledgeSearcher) Search(context.Context, store.KnowledgeFilter) (store.KnowledgePage, error) {
	return f.page, nil
}

func (f fakeKnowledgeSearcher) Get(context.Context, string) (store.KnowledgeEntry, error) {
	return store.KnowledgeEntry{}, store.ErrNotFound
}

func TestMCPDiagnoseKnowledgeCompactsWithoutLosingHits(t *testing.T) {
	repository := teststore.Repository(t)
	if err := repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{
		ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig",
	}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	items := make([]store.KnowledgeEntry, 0, 20)
	for index := 0; index < 20; index++ {
		id := fmt.Sprintf("kb-%c", 'a'+index)
		items = append(items, store.KnowledgeEntry{
			ID:      id,
			Type:    "sop",
			Title:   "Redis timeout SOP",
			ChunkID: "chunk-" + id,
			Heading: "排查步骤",
			Snippet: "检查连接池、超时与慢查询配置。",
			Body:    strings.Repeat("x", 8000),
		})
	}
	repo := &mcpFixture{Postgres: repository}
	signer, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		Targets:       repository,
		Knowledge: fakeKnowledgeSearcher{page: store.KnowledgePage{
			Items: items, Total: len(items), Page: 1, PageSize: 20,
		}},
	})
	token := mcpSessionToken(t, signer, auth.SessionModeDiagnose, "tgt-business")

	result := callMCPTool(
		t, handler, token, "search_knowledge",
		`{"q":"Redis timeout","page_size":20}`,
	)
	data := toolData(t, result)
	if len(data) > 18<<10 {
		t.Fatalf("compact knowledge result is %d bytes, want <= %d", len(data), 18<<10)
	}
	var root struct {
		Items []struct {
			EntryID     string  `json:"entry_id"`
			Display     string  `json:"display"`
			Snippet     string  `json:"snippet"`
			Body        *string `json:"body"`
			BodyOmitted bool    `json:"body_omitted"`
			BodyBytes   int     `json:"body_bytes"`
		} `json:"items"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("decode compact knowledge result: %v", err)
	}
	if len(root.Items) != len(items) || root.Truncated {
		t.Fatalf("knowledge result returned %d hits, truncated=%v", len(root.Items), root.Truncated)
	}
	first := root.Items[0]
	if first.EntryID != "kb-a" || first.Snippet == "" || first.Body != nil ||
		!first.BodyOmitted || first.BodyBytes != 8000 {
		t.Fatalf("unexpected compact knowledge hit: %+v", first)
	}
	if !strings.HasPrefix(first.Display, "[kb-a]") {
		t.Fatalf("compact display does not start with entry id: %q", first.Display)
	}
}

func TestMCPLogQueryGroupsDynamicValues(t *testing.T) {
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []any{
					map[string]any{
						"stream": map[string]string{"pod": "checkout-1", "namespace": "business"},
						"values": [][]string{
							{strconv.FormatInt(base.UnixNano(), 10), "request 111 failed after 120ms"},
							{strconv.FormatInt(base.Add(time.Second).UnixNano(), 10), "request 982 failed after 87ms"},
						},
					},
					map[string]any{
						"stream": map[string]string{"pod": "checkout-2", "namespace": "business"},
						"values": [][]string{
							{strconv.FormatInt(base.Add(2*time.Second).UnixNano(), 10), "ready"},
						},
					},
				},
			},
		})
	}))
	t.Cleanup(loki.Close)
	handler, _, signer, _ := newTestMCPObservability(t, "", loki.URL)
	token := mcpSessionToken(t, signer, auth.SessionModeChat, "tgt-business")
	arguments := `{"query":"{}","namespace":"business","start":"2026-12-14T10:00:00Z","end":"2026-12-14T10:10:00Z"}`

	result := callMCPTool(t, handler, token, "logql_query", arguments)
	var patterns struct {
		TotalEntries int `json:"total_entries"`
		PatternCount int `json:"pattern_count"`
		Patterns     []struct {
			Pattern string `json:"pattern"`
			Count   int    `json:"count"`
		} `json:"patterns"`
	}
	if err := json.Unmarshal(toolData(t, result), &patterns); err != nil {
		t.Fatalf("decode log patterns: %v", err)
	}
	if patterns.TotalEntries != 3 || patterns.PatternCount != 2 {
		t.Fatalf("unexpected log patterns: %+v", patterns)
	}
	if patterns.Patterns[0].Count != 2 || !strings.Contains(patterns.Patterns[0].Pattern, "<n>") {
		t.Fatalf("top log pattern was not normalized: %+v", patterns.Patterns[0])
	}

	patternJSON, err := json.Marshal(patterns.Patterns[1].Pattern)
	if err != nil {
		t.Fatalf("encode pattern filter: %v", err)
	}
	filteredArguments := fmt.Sprintf(
		`{"query":"{}","namespace":"business","start":"2026-12-14T10:00:00Z","end":"2026-12-14T10:10:00Z","pattern":%s}`,
		patternJSON,
	)
	filtered := callMCPTool(t, handler, token, "logql_query", filteredArguments)
	var expanded struct {
		TotalEntries int `json:"total_entries"`
	}
	if err := json.Unmarshal(toolData(t, filtered), &expanded); err != nil {
		t.Fatalf("decode filtered log patterns: %v", err)
	}
	if expanded.TotalEntries != 1 {
		t.Fatalf("pattern expansion returned %d entries, want 1", expanded.TotalEntries)
	}
}
