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
	target, err := harness.repo.GetTarget(context.Background(), "tgt-business")
	if err != nil {
		t.Fatalf("get business target: %v", err)
	}
	if _, err := harness.repo.UpdateTarget(context.Background(), target.ID, store.TargetInput{
		Name: target.Name, Kind: target.Kind, Type: target.Type, Address: target.Address,
		Port: target.Port, SecretRef: target.SecretRef, KubeconfigPath: target.KubeconfigPath,
		KubeContext: target.KubeContext, ClusterID: target.ClusterID,
		PrometheusURL: target.PrometheusURL, LokiURL: target.LokiURL, Labels: target.Labels,
		Profile: &store.ClusterProfile{Environment: "prod"},
	}); err != nil {
		t.Fatalf("set target profile: %v", err)
	}
	published, err := harness.repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "CrashLoop SOP", Body: strings.Repeat("查看退出码。", 500), Status: "published",
	})
	if err != nil {
		t.Fatalf("create published knowledge: %v", err)
	}
	prodScoped, err := harness.repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "Prod SOP", Body: "prod scope body", Status: "published",
		Scope: store.ScopeRef{TargetID: "tgt-business", Environment: "prod"},
	})
	if err != nil {
		t.Fatalf("create prod-scoped knowledge: %v", err)
	}
	stagingScoped, err := harness.repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "Staging SOP", Body: "must not inject staging", Status: "published",
		Scope: store.ScopeRef{TargetID: "tgt-business", Environment: "staging"},
	})
	if err != nil {
		t.Fatalf("create staging-scoped knowledge: %v", err)
	}
	otherTarget, err := harness.repo.CreateKnowledgeEntry(context.Background(), store.KnowledgeInput{
		Type: "sop", Title: "Other SOP", Body: "must not inject other target", Status: "published",
		Scope: store.ScopeRef{TargetID: "tgt-other", Environment: "prod"},
	})
	if err != nil {
		t.Fatalf("create other-target knowledge: %v", err)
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
		KBRefs:     []string{published.ID, prodScoped.ID, stagingScoped.ID, otherTarget.ID, "SOP-Draft", "SOP-Missing"},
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
	if request.Context == nil || request.Context.Incident == nil || len(request.Context.Incident.KnowledgeRefs) != 2 {
		t.Fatalf("knowledge refs not injected: %+v", request.Context)
	}
	refsByID := map[string]string{}
	for _, ref := range request.Context.Incident.KnowledgeRefs {
		refsByID[ref.Ref] = ref.Body
		if strings.Contains(ref.Body, "must not inject") {
			t.Fatalf("out-of-scope SOP was injected: %+v", ref)
		}
	}
	if body := refsByID[published.ID]; !strings.Contains(body, "查看退出码。") || len([]rune(body)) > 6100 {
		t.Fatalf("unexpected global SOP prompt: %+v", body)
	}
	if body := refsByID[prodScoped.ID]; !strings.Contains(body, "prod scope body") {
		t.Fatalf("matching scoped SOP missing: %+v", refsByID)
	}
}
