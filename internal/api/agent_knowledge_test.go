package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestAgentRunInjectsReferencedSOPBody(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	harness.repo.knowledge = map[string]store.KnowledgeEntry{
		"SOP-CrashLoop": {
			ID: "SOP-CrashLoop", Type: "sop", Title: "CrashLoop SOP", Body: strings.Repeat("查看退出码。", 500),
			Tags: []string{}, ReferencedByRules: []string{}, Status: "published", EmbeddingStatus: "ready",
		},
		"SOP-Draft": {
			ID: "SOP-Draft", Type: "sop", Title: "Draft", Body: "must not inject",
			Tags: []string{}, ReferencedByRules: []string{}, Status: "draft", EmbeddingStatus: "pending",
		},
	}
	harness.repo.incidents = append(harness.repo.incidents, store.Incident{
		ID: "inc-kb", Title: "CrashLoop incident", Status: "diagnosed", Severity: "critical",
	})
	harness.repo.diagnoses["inc-kb"] = []store.Diagnosis{{
		ID: "diag-kb", IncidentID: "inc-kb", Source: "rules", Summary: "容器反复重启",
		KBRefs:     []string{"SOP-CrashLoop", "SOP-Draft", "SOP-Missing"},
		RootCauses: []store.RootCauseCandidate{}, Steps: []store.DiagnosisStep{}, Remediation: []store.Remediation{},
	}}
	harness.agentClient.stream = ""
	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")

	start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", token, `{"mode":"diagnose","prompt":"诊断","incident_id":"inc-kb"}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start run status = %d, body = %s", start.Code, start.Body.String())
	}
	var run store.AgentRun
	if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	waitFor(t, time.Second, func() bool {
		harness.agentClient.mu.Lock()
		defer harness.agentClient.mu.Unlock()
		return len(harness.agentClient.starts) == 1
	})
	harness.agentClient.mu.Lock()
	request := harness.agentClient.starts[0]
	harness.agentClient.mu.Unlock()
	if request.Context == nil || request.Context.Incident == nil || len(request.Context.Incident.KnowledgeRefs) != 1 {
		t.Fatalf("knowledge refs not injected: %+v", request.Context)
	}
	ref := request.Context.Incident.KnowledgeRefs[0]
	if ref.Ref != "SOP-CrashLoop" || !strings.Contains(ref.Body, "查看退出码。") ||
		strings.Contains(ref.Body, "must not inject") || len([]rune(ref.Body)) > 6100 {
		t.Fatalf("unexpected SOP prompt: %+v", ref)
	}
}
