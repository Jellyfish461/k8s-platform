package obs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

type fixedProvider struct {
	target   store.Target
	incident store.IncidentDetail
}

func (f *fixedProvider) GetTarget(_ context.Context, id string) (store.Target, error) {
	if id != f.target.ID {
		return store.Target{}, store.ErrNotFound
	}
	return f.target, nil
}

func (f *fixedProvider) ListTargets(context.Context, store.TargetFilter) (store.TargetPage, error) {
	return store.TargetPage{Items: []store.Target{f.target}, Total: 1}, nil
}

func (f *fixedProvider) GetIncident(_ context.Context, id string) (store.IncidentDetail, error) {
	if id != f.incident.Incident.ID {
		return store.IncidentDetail{}, store.ErrNotFound
	}
	return f.incident, nil
}

func TestQueryLogsEnforces500EntryLimit(t *testing.T) {
	values := make([][]any, 501)
	for index := range values {
		values[index] = []any{"1733712000000000000", "log"}
	}
	response := map[string]any{
		"status": "success",
		"data": map[string]any{
			"result": []any{map[string]any{
				"stream": map[string]string{"namespace": "business", "pod": "checkout-api-1"},
				"values": values,
			}},
		},
	}
	payload, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal Loki response: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)
	service := NewService(&fixedProvider{target: store.Target{ID: "tgt-1", Kind: "cluster", LokiURL: server.URL}}, nil)

	result, err := service.QueryLogs(context.Background(), LogQuery{
		TargetID: "tgt-1",
		Query:    `{namespace="business"}`,
		From:     time.Unix(0, 0),
		To:       time.Unix(1, 0),
		Limit:    501,
	})
	if err != nil {
		t.Fatalf("query logs: %v", err)
	}
	if len(result.Entries) != MaxLogEntries || !result.Truncated || result.Limit != MaxLogEntries {
		t.Fatalf("unexpected truncated logs: count=%d truncated=%t limit=%d", len(result.Entries), result.Truncated, result.Limit)
	}
	if !strings.Contains(result.Message, "500") {
		t.Fatalf("missing truncation hint: %q", result.Message)
	}
}

func TestQueryMetricsEnforces1000PointLimit(t *testing.T) {
	values := make([][]any, MaxMetricPoints+1)
	for index := range values {
		values[index] = []any{"1", "2"}
	}
	response := map[string]any{
		"status": "success",
		"data": map[string]any{
			"result": []any{map[string]any{
				"metric": map[string]string{"__name__": "up"},
				"values": values,
			}},
		},
	}
	payload, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal Prometheus response: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)
	service := NewService(&fixedProvider{target: store.Target{ID: "tgt-1", Kind: "cluster", PrometheusURL: server.URL}}, nil)

	result, err := service.QueryMetrics(context.Background(), "tgt-1", "up", time.Unix(0, 0), time.Unix(59940, 0), time.Minute)
	if err != nil {
		t.Fatalf("query metrics: %v", err)
	}
	if len(result.Series) != 1 || len(result.Series[0].Points) != MaxMetricPoints || !result.Truncated {
		t.Fatalf("unexpected truncated metrics: series=%d points=%d truncated=%t", len(result.Series), len(result.Series[0].Points), result.Truncated)
	}
}

func TestQueryMetricsParsesNumericPrometheusTimestamps(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"metric":{"__name__":"up"},"values":[[1796824498.936,"1"]]}]}}`))
	}))
	t.Cleanup(server.Close)
	service := NewService(&fixedProvider{target: store.Target{ID: "tgt-1", Kind: "cluster", PrometheusURL: server.URL}}, nil)

	result, err := service.QueryMetrics(context.Background(), "tgt-1", "up", time.Unix(0, 0), time.Unix(1, 0), time.Second)
	if err != nil {
		t.Fatalf("query metrics: %v", err)
	}
	if len(result.Series) != 1 || len(result.Series[0].Points) != 1 {
		t.Fatalf("unexpected series: %+v", result.Series)
	}
	expected := time.UnixMilli(1796824498936).UTC()
	if !result.Series[0].Points[0].Timestamp.Equal(expected) || result.Series[0].Points[0].Value != 1 {
		t.Fatalf("unexpected point: %+v", result.Series[0].Points[0])
	}
}

func TestQueryMetricsOmitsNonFiniteSamples(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"metric":{"__name__":"up"},"values":[[1796824498,"1"],[1796824499,"NaN"],[1796824500,"+Inf"],[1796824501,"-Inf"],[1796824502,"2"]]}]}}`))
	}))
	t.Cleanup(server.Close)
	service := NewService(&fixedProvider{target: store.Target{ID: "tgt-1", Kind: "cluster", PrometheusURL: server.URL}}, nil)

	result, err := service.QueryMetrics(context.Background(), "tgt-1", "up", time.Unix(0, 0), time.Unix(1, 0), time.Second)
	if err != nil {
		t.Fatalf("query metrics: %v", err)
	}
	if len(result.Series) != 1 || len(result.Series[0].Points) != 2 {
		t.Fatalf("unexpected finite series: %+v", result.Series)
	}
	if result.Series[0].Points[0].Value != 1 || result.Series[0].Points[1].Value != 2 {
		t.Fatalf("unexpected finite points: %+v", result.Series[0].Points)
	}
	if !strings.Contains(result.Message, "3") || !strings.Contains(result.Message, "非有限") {
		t.Fatalf("missing non-finite omission details: %q", result.Message)
	}
}

func TestIncidentQueriesUseScopedQueriesAndDefaultWindow(t *testing.T) {
	var logQuery string
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logQuery = r.URL.Query().Get("query")
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
	}))
	t.Cleanup(loki.Close)

	queries := make([]string, 0)
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("query"))
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
	}))
	t.Cleanup(prometheus.Close)

	openedAt := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	provider := &fixedProvider{
		target: store.Target{ID: "tgt-business", Kind: "cluster", PrometheusURL: prometheus.URL, LokiURL: loki.URL},
		incident: store.IncidentDetail{
			Incident: store.Incident{
				ID:           "inc-1",
				Namespace:    "business",
				Workload:     "checkout-api",
				TargetID:     "tgt-business",
				OpenedAt:     openedAt,
				LastSignalAt: openedAt,
			},
			Signals: []store.Signal{{Pod: "checkout-api-1"}},
		},
	}
	service := NewService(provider, provider)

	logs, err := service.QueryIncidentLogs(context.Background(), "inc-1", IncidentLogsRequest{})
	if err != nil {
		t.Fatalf("incident logs: %v", err)
	}
	expectedLog := `{namespace="business",pod=~"checkout-api-1"}`
	if logQuery != expectedLog || !logs.From.Equal(openedAt.Add(-IncidentWindowPad)) || !logs.To.Equal(openedAt.Add(IncidentWindowPad)) {
		t.Fatalf("unexpected scoped logs: query=%q from=%s to=%s", logQuery, logs.From, logs.To)
	}
	if strings.Contains(logQuery, `app="checkout-api"`) {
		t.Fatalf("log query redundantly filters workload when pod is known: %q", logQuery)
	}

	metrics, err := service.QueryIncidentMetrics(context.Background(), "inc-1", IncidentMetricsRequest{})
	if err != nil {
		t.Fatalf("incident metrics: %v", err)
	}
	if len(metrics.Series) != 3 || len(queries) != 3 {
		t.Fatalf("unexpected metric series: %+v queries=%q", metrics.Series, queries)
	}
	for _, query := range queries {
		if !strings.Contains(query, `namespace="business"`) || !strings.Contains(query, `pod=~"checkout-api-1"`) {
			t.Fatalf("metric query is not incident scoped: %q", query)
		}
		if strings.Contains(query, `app="checkout-api"`) {
			t.Fatalf("metric query redundantly filters workload when pod is known: %q", query)
		}
	}
}

func TestInvalidAndUnavailableQueriesAreClassified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","error":"parse error"}`))
	}))
	t.Cleanup(server.Close)
	service := NewService(&fixedProvider{target: store.Target{ID: "tgt-1", Kind: "cluster", PrometheusURL: server.URL}}, nil)

	_, err := service.QueryMetrics(context.Background(), "tgt-1", "up{", time.Unix(0, 0), time.Unix(1, 0), time.Minute)
	var queryError *QueryError
	if !errors.As(err, &queryError) || queryError.Kind != "invalid_query" || !strings.Contains(queryError.Message, "parse error") {
		t.Fatalf("expected invalid query error, got %v", err)
	}

	service = NewService(&fixedProvider{target: store.Target{ID: "tgt-1", Kind: "cluster"}}, nil)
	_, err = service.QueryMetrics(context.Background(), "tgt-1", "up", time.Unix(0, 0), time.Unix(1, 0), time.Minute)
	if !errors.As(err, &queryError) || queryError.Kind != "service_unavailable" {
		t.Fatalf("expected unavailable error, got %v", err)
	}
}

func TestQueryTimeoutsSuggestNarrowerScope(t *testing.T) {
	if DefaultTimeout != 30*time.Second {
		t.Fatalf("DefaultTimeout = %s, want 30s", DefaultTimeout)
	}
	slow := func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}
	prometheus := httptest.NewServer(http.HandlerFunc(slow))
	t.Cleanup(prometheus.Close)
	loki := httptest.NewServer(http.HandlerFunc(slow))
	t.Cleanup(loki.Close)
	service := NewService(&fixedProvider{target: store.Target{
		ID: "tgt-1", Kind: "cluster", PrometheusURL: prometheus.URL, LokiURL: loki.URL,
	}}, nil, WithTimeout(20*time.Millisecond))

	_, err := service.QueryMetrics(context.Background(), "tgt-1", "up", time.Unix(0, 0), time.Unix(1, 0), time.Minute)
	if err == nil || !strings.Contains(err.Error(), "缩小时间范围或降低 step") {
		t.Fatalf("metric timeout error = %v", err)
	}
	_, err = service.QueryLogs(context.Background(), LogQuery{
		TargetID: "tgt-1",
		Query:    `{namespace="business"}`,
		From:     time.Unix(0, 0),
		To:       time.Unix(1, 0),
		Limit:    10,
	})
	if err == nil || !strings.Contains(err.Error(), "缩小时间范围或增加 namespace/pod 过滤条件") {
		t.Fatalf("log timeout error = %v", err)
	}
}
