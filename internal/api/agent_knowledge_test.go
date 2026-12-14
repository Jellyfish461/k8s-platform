package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestAgentRunInjectsReferencedSOPBody(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	published, err := harness.repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "CrashLoop SOP", Body: strings.Repeat("查看退出码。", 500), Status: "published",
	})
	if err != nil {
		t.Fatalf("create published knowledge: %v", err)
	}
	if _, err := harness.repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "Draft", Body: "must not inject", Status: "draft",
	}); err != nil {
		t.Fatalf("create draft knowledge: %v", err)
	}
	incident := seedIncident(t, harness.repo, "CrashLoop incident", "open", "critical")
	if _, err := harness.repo.UpsertDiagnosis(context.Background(), store.Diagnosis{
		IncidentID: incident.ID,
		Source:     "rules",
		Summary:    "容器反复重启",
		KBRefs:     []string{published.ID, "SOP-Draft", "SOP-Missing"},
	}); err != nil {
		t.Fatalf("upsert diagnosis: %v", err)
	}
	refs, err := harness.repo.ListIncidentKnowledgeRefs(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("list knowledge refs: %v", err)
	}
	foundRuleRef := false
	for _, ref := range refs {
		if ref.EntryID == published.ID && ref.Source == "rule" {
			foundRuleRef = true
		}
	}
	if !foundRuleRef {
		t.Fatalf("rule knowledge refs = %+v", refs)
	}
	harness.agentClient.stream = ""
	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")

	start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", token, `{"mode":"diagnose","prompt":"诊断","incident_id":"`+incident.ID+`"}`)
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
	if ref.Ref != published.ID || !strings.Contains(ref.Body, "查看退出码。") ||
		strings.Contains(ref.Body, "must not inject") || len([]rune(ref.Body)) > 6100 {
		t.Fatalf("unexpected SOP prompt: %+v", ref)
	}
}
