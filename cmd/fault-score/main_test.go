package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s-platform/internal/store"
)

func TestAppendError(t *testing.T) {
	if got := appendError("", "trigger inspections: 500"); got != "trigger inspections: 500" {
		t.Fatalf("appendError empty = %q", got)
	}
	if got := appendError("trigger inspections: 500", "agent run: timeout"); got != "trigger inspections: 500; agent run: timeout" {
		t.Fatalf("appendError = %q", got)
	}
}

func TestStartAgentRunUsesIncidentScope(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"run-1","status":"pending"}`))
	}))
	defer server.Close()

	client := newAPIClient(server.URL)
	client.clusterTarget = "tgt-cluster"
	detail := store.IncidentDetail{Incident: store.Incident{ID: "inc-1", Title: "MySQL 慢查询"}}
	if _, err := client.startAgentRun(context.Background(), detail); err != nil {
		t.Fatalf("start agent run: %v", err)
	}
	if _, exists := body["scope"]; exists {
		t.Fatalf("scope = %#v, want incident-derived scope", body["scope"])
	}
	if body["incident_id"] != "inc-1" {
		t.Fatalf("incident_id = %#v", body["incident_id"])
	}
}

func TestCrashLoopFaultMatchesEventIncidentByWorkloadText(t *testing.T) {
	item := faultCase{
		ID:        "crashloop-no-alert",
		Signals:   []string{"cluster.crashloop_workloads", "CrashLoopBackOff 工作负载"},
		Texts:     []string{"fault-crashloop-no-alert"},
		Workloads: nil,
	}
	detail := store.IncidentDetail{
		Incident: store.Incident{
			Title:     "Back-off restarting failed container app in pod fault-crashloop-no-alert-abc123_business",
			Workload:  "fault-crashloop-no-alert",
			Namespace: "business",
		},
		Signals: []store.Signal{{Name: "BackOff", Message: "Back-off restarting failed container app"}},
	}
	if !item.matches(detail) {
		t.Fatal("crashloop-no-alert should match incident naming the fault workload")
	}
}
