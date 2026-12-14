package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

func TestValidateResearchOutputTruncatesAndDropsInvalidReferences(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	ctx := context.Background()
	incident := seedIncident(t, harness.repo, "research validation incident", "diagnosed", "warning")
	entry, err := harness.repo.CreateKnowledgeEntry(ctx, store.KnowledgeInput{
		Type:    "sop",
		Title:   "research validation SOP",
		Summary: "summary",
		Body:    "body",
		Status:  "published",
	})
	if err != nil {
		t.Fatalf("create knowledge entry: %v", err)
	}
	findings := []store.ResearchFinding{
		{
			Claim:             strings.Repeat("结", researchClaimMaxRunes+20),
			Evidence:          strings.Repeat("证", researchEvidenceMaxRunes+20),
			KnowledgeEntryIDs: []string{" ", entry.ID, entry.ID, "kb-missing"},
			IncidentIDs:       []string{incident.ID, incident.ID, "inc-missing"},
		},
		{
			Claim:             "无有效引用",
			Evidence:          "应被丢弃",
			KnowledgeEntryIDs: []string{"kb-missing"},
			IncidentIDs:       []string{"inc-missing"},
		},
	}
	for index := range 9 {
		findings = append(findings, store.ResearchFinding{
			Claim:             fmt.Sprintf("发现 %d", index),
			Evidence:          "有效证据",
			KnowledgeEntryIDs: []string{entry.ID},
			IncidentIDs:       []string{},
		})
	}

	server := &server{repo: harness.repo}
	validated, err := server.validateResearchOutput(ctx, store.ResearchOutput{
		Summary:  strings.Repeat("研", researchSummaryMaxRunes+30),
		Findings: findings,
	})
	if err != nil {
		t.Fatalf("validate research output: %v", err)
	}
	if got := len([]rune(validated.Summary)); got != researchSummaryMaxRunes {
		t.Fatalf("summary runes = %d, want %d", got, researchSummaryMaxRunes)
	}
	if !strings.HasSuffix(validated.Summary, "…") {
		t.Fatalf("truncated summary = %q, want ellipsis suffix", validated.Summary)
	}
	if len(validated.Findings) != researchFindingsMax {
		t.Fatalf("findings = %d, want %d", len(validated.Findings), researchFindingsMax)
	}
	first := validated.Findings[0]
	if got := len([]rune(first.Claim)); got != researchClaimMaxRunes {
		t.Fatalf("claim runes = %d, want %d", got, researchClaimMaxRunes)
	}
	if got := len([]rune(first.Evidence)); got != researchEvidenceMaxRunes {
		t.Fatalf("evidence runes = %d, want %d", got, researchEvidenceMaxRunes)
	}
	if !slices.Equal(first.KnowledgeEntryIDs, []string{entry.ID}) {
		t.Fatalf("knowledge refs = %+v, want [%s]", first.KnowledgeEntryIDs, entry.ID)
	}
	if !slices.Equal(first.IncidentIDs, []string{incident.ID}) {
		t.Fatalf("incident refs = %+v, want [%s]", first.IncidentIDs, incident.ID)
	}
	if validated.Findings[1].Claim != "发现 0" {
		t.Fatalf("invalid finding was not dropped: %+v", validated.Findings[1])
	}

	if _, err := server.validateResearchOutput(ctx, store.ResearchOutput{
		Summary: "无有效引用",
		Findings: []store.ResearchFinding{{
			Claim:             "结论",
			Evidence:          "证据",
			KnowledgeEntryIDs: []string{"kb-missing"},
			IncidentIDs:       []string{"inc-missing"},
		}},
	}); err == nil {
		t.Fatal("research output with only invalid references should be rejected")
	}
}

func TestDiagnosisResearchRunInjectsNoteIntoMainPrompt(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	ctx := context.Background()
	incident := seedIncident(t, harness.repo, "research orchestration incident", "open", "warning")
	entry, err := harness.repo.CreateKnowledgeEntry(ctx, store.KnowledgeInput{
		Type:    "sop",
		Title:   "research orchestration SOP",
		Summary: "summary",
		Body:    "body",
		Status:  "published",
	})
	if err != nil {
		t.Fatalf("create knowledge entry: %v", err)
	}

	researchStream := researchCompletedStream(t, incident.ID, entry.ID)
	mainStream := diagnosisCompletedStream(t)
	harness.agentClient.streamsByMode = map[string]string{
		"research": researchStream,
		"diagnose": mainStream,
	}
	token := loginToken(t, harness.router, "approver@example.invalid", "approver-password")
	response := performRequest(
		harness.router,
		http.MethodPost,
		"/api/v1/runs",
		token,
		fmt.Sprintf(`{"mode":"diagnose","prompt":"分析该故障","incident_id":"%s"}`, incident.ID),
	)
	if response.Code != http.StatusAccepted {
		t.Fatalf("start diagnosis status = %d, body = %s", response.Code, response.Body.String())
	}
	var mainRun store.AgentRun
	if err := json.Unmarshal(response.Body.Bytes(), &mainRun); err != nil {
		t.Fatalf("decode main run: %v", err)
	}
	if mainRun.ResearchRunID == "" {
		t.Fatalf("main run missing research_run_id: %+v", mainRun)
	}

	waitForRunEvent(t, harness.repo, mainRun.ID, "run.completed", func(event store.StoredRunEvent) bool {
		finished, _ := harness.repo.GetAgentRunInternal(ctx, mainRun.ID)
		return finished.Status == "completed"
	})

	harness.agentClient.mu.Lock()
	starts := append([]agentclient.RunRequest{}, harness.agentClient.starts...)
	harness.agentClient.mu.Unlock()
	if len(starts) != 2 || starts[0].Mode != "research" || starts[1].Mode != "diagnose" {
		t.Fatalf("agent starts = %+v, want research then diagnose", starts)
	}
	researchIdentity, err := harness.sessionSigner.Verify(starts[0].MCPToken)
	if err != nil {
		t.Fatalf("verify research token: %v", err)
	}
	if researchIdentity.Mode != auth.SessionModeResearch || !researchIdentity.Mode.ReadOnly() {
		t.Fatalf("research token mode = %q", researchIdentity.Mode)
	}
	mainContext := starts[1].Context
	if mainContext == nil || mainContext.Incident == nil || len(mainContext.Incident.ResearchNotes) != 1 {
		t.Fatalf("main prompt missing research note: %+v", mainContext)
	}
	notePrompt := mainContext.Incident.ResearchNotes[0]
	if notePrompt.ID == "" || notePrompt.Summary != "研究摘要" || len(notePrompt.Findings) != 1 {
		t.Fatalf("unexpected injected research note: %+v", notePrompt)
	}
	if !slices.Contains(notePrompt.Findings[0].KnowledgeEntryIDs, entry.ID) {
		t.Fatalf("injected note refs = %+v, want %s", notePrompt.Findings[0].KnowledgeEntryIDs, entry.ID)
	}

	detail, err := harness.repo.GetIncident(ctx, incident.ID)
	if err != nil {
		t.Fatalf("load incident: %v", err)
	}
	if len(detail.ResearchNotes) != 1 || detail.ResearchNotes[0].Summary != "研究摘要" {
		t.Fatalf("persisted research notes = %+v", detail.ResearchNotes)
	}
	noteID := detail.ResearchNotes[0].ID
	foundCitation := false
	for _, diagnosis := range detail.Diagnoses {
		if diagnosis.Source == "agent" && slices.Contains(diagnosis.KBRefs, entry.ID) {
			foundCitation = true
		}
	}
	if !foundCitation {
		t.Fatalf("agent diagnosis did not merge research citation %s: %+v", entry.ID, detail.Diagnoses)
	}

	history, err := harness.repo.ListConversationHistory(ctx, mainRun.ConversationID, 20)
	if err != nil {
		t.Fatalf("list conversation history: %v", err)
	}
	foundMessage := false
	for _, message := range history {
		if message.RunID == mainRun.ResearchRunID && message.Role == "assistant" &&
			strings.Contains(message.Content, "## 研究笔记") && strings.Contains(message.Content, noteID) {
			foundMessage = true
		}
	}
	if !foundMessage {
		t.Fatalf("research note message missing from history: %+v", history)
	}
}

func TestQueuedDiagnosisAbortCancelsResearchRun(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	ctx := context.Background()
	incident := seedIncident(t, harness.repo, "research abort incident", "open", "warning")
	harness.agentClient.holdOpen = true
	harness.agentClient.release = make(chan struct{})

	token := loginToken(t, harness.router, "approver@example.invalid", "approver-password")
	response := performRequest(
		harness.router,
		http.MethodPost,
		"/api/v1/runs",
		token,
		fmt.Sprintf(`{"mode":"diagnose","prompt":"分析该故障","incident_id":"%s"}`, incident.ID),
	)
	if response.Code != http.StatusAccepted {
		t.Fatalf("start diagnosis status = %d, body = %s", response.Code, response.Body.String())
	}
	var mainRun store.AgentRun
	if err := json.Unmarshal(response.Body.Bytes(), &mainRun); err != nil {
		t.Fatalf("decode main run: %v", err)
	}
	if mainRun.ResearchRunID == "" {
		t.Fatalf("main run missing research_run_id: %+v", mainRun)
	}

	aborted := performRequest(harness.router, http.MethodPost, "/api/v1/runs/"+mainRun.ID+"/abort", token, "")
	if aborted.Code != http.StatusAccepted {
		t.Fatalf("abort queued diagnosis status = %d, body = %s", aborted.Code, aborted.Body.String())
	}
	mainAfter, err := harness.repo.GetAgentRunInternal(ctx, mainRun.ID)
	if err != nil {
		t.Fatalf("load main run: %v", err)
	}
	researchAfter, err := harness.repo.GetAgentRunInternal(ctx, mainRun.ResearchRunID)
	if err != nil {
		t.Fatalf("load research run: %v", err)
	}
	if mainAfter.Status != "aborted" || researchAfter.Status != "aborted" {
		t.Fatalf("abort statuses main=%s research=%s", mainAfter.Status, researchAfter.Status)
	}
	harness.agentClient.mu.Lock()
	aborts := append([]string{}, harness.agentClient.aborts...)
	startCount := len(harness.agentClient.starts)
	harness.agentClient.mu.Unlock()
	if !slices.Contains(aborts, mainRun.ResearchRunID) {
		t.Fatalf("agent aborts = %+v, want research run %s", aborts, mainRun.ResearchRunID)
	}
	if startCount != 1 {
		t.Fatalf("agent starts = %d, want only the research run", startCount)
	}
}

func TestFailedResearchRunStillStartsMainDiagnosis(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	ctx := context.Background()
	incident := seedIncident(t, harness.repo, "research failure incident", "open", "warning")
	harness.agentClient.streamsByMode = map[string]string{
		"research": "event: run.failed\ndata: {\"error\":\"research_failed\",\"message\":\"研究服务暂不可用\"}\n\n",
		"diagnose": diagnosisCompletedStream(t),
	}
	token := loginToken(t, harness.router, "approver@example.invalid", "approver-password")
	response := performRequest(
		harness.router,
		http.MethodPost,
		"/api/v1/runs",
		token,
		fmt.Sprintf(`{"mode":"diagnose","prompt":"分析该故障","incident_id":"%s"}`, incident.ID),
	)
	if response.Code != http.StatusAccepted {
		t.Fatalf("start diagnosis status = %d, body = %s", response.Code, response.Body.String())
	}
	var mainRun store.AgentRun
	if err := json.Unmarshal(response.Body.Bytes(), &mainRun); err != nil {
		t.Fatalf("decode main run: %v", err)
	}
	waitForRunEvent(t, harness.repo, mainRun.ID, "run.completed", func(event store.StoredRunEvent) bool {
		finished, _ := harness.repo.GetAgentRunInternal(ctx, mainRun.ID)
		return finished.Status == "completed"
	})
	research, err := harness.repo.GetAgentRunInternal(ctx, mainRun.ResearchRunID)
	if err != nil {
		t.Fatalf("load research run: %v", err)
	}
	if research.Status != "failed" {
		t.Fatalf("research status = %q, want failed", research.Status)
	}
	harness.agentClient.mu.Lock()
	starts := append([]agentclient.RunRequest{}, harness.agentClient.starts...)
	harness.agentClient.mu.Unlock()
	if len(starts) != 2 || starts[0].Mode != "research" || starts[1].Mode != "diagnose" {
		t.Fatalf("agent starts = %+v, want research then diagnose", starts)
	}
	if starts[1].Context == nil || starts[1].Context.Incident == nil ||
		len(starts[1].Context.Incident.ResearchNotes) != 0 {
		t.Fatalf("failed research note should not be injected: %+v", starts[1].Context)
	}
	detail, err := harness.repo.GetIncident(ctx, incident.ID)
	if err != nil {
		t.Fatalf("load incident: %v", err)
	}
	if len(detail.ResearchNotes) != 0 {
		t.Fatalf("failed research persisted notes: %+v", detail.ResearchNotes)
	}
}

func TestDiagnosisSkipsResearchWhenDisabled(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC(), func(options *Options) {
		options.DisableResearch = true
	})
	ctx := context.Background()
	incident := seedIncident(t, harness.repo, "research disabled incident", "open", "warning")
	harness.agentClient.stream = diagnosisCompletedStream(t)
	token := loginToken(t, harness.router, "approver@example.invalid", "approver-password")
	response := performRequest(
		harness.router,
		http.MethodPost,
		"/api/v1/runs",
		token,
		fmt.Sprintf(`{"mode":"diagnose","prompt":"分析该故障","incident_id":"%s"}`, incident.ID),
	)
	if response.Code != http.StatusAccepted {
		t.Fatalf("start diagnosis status = %d, body = %s", response.Code, response.Body.String())
	}
	var mainRun store.AgentRun
	if err := json.Unmarshal(response.Body.Bytes(), &mainRun); err != nil {
		t.Fatalf("decode main run: %v", err)
	}
	if mainRun.ResearchRunID != "" || mainRun.Status != "running" {
		t.Fatalf("main run with research disabled = %+v", mainRun)
	}
	waitForRunEvent(t, harness.repo, mainRun.ID, "run.completed", func(event store.StoredRunEvent) bool {
		finished, _ := harness.repo.GetAgentRunInternal(ctx, mainRun.ID)
		return finished.Status == "completed"
	})
	harness.agentClient.mu.Lock()
	starts := append([]agentclient.RunRequest{}, harness.agentClient.starts...)
	harness.agentClient.mu.Unlock()
	if len(starts) != 1 || starts[0].Mode != "diagnose" {
		t.Fatalf("agent starts = %+v, want only diagnose", starts)
	}
	detail, err := harness.repo.GetIncident(ctx, incident.ID)
	if err != nil {
		t.Fatalf("load incident: %v", err)
	}
	if len(detail.ResearchNotes) != 0 {
		t.Fatalf("research disabled still created notes: %+v", detail.ResearchNotes)
	}
}

func researchCompletedStream(t *testing.T, incidentID, entryID string) string {
	t.Helper()
	payload, err := json.Marshal(runCompletedData{
		Message: &store.Message{
			ID:             "research-message",
			ConversationID: "conversation",
			Role:           "assistant",
			Content:        "研究结果",
			Status:         "complete",
		},
		Summary: "研究摘要",
		ResearchOutput: &store.ResearchOutput{
			Summary: "研究摘要",
			Findings: []store.ResearchFinding{{
				Claim:             "研究结论",
				Evidence:          "研究证据",
				KnowledgeEntryIDs: []string{entryID},
				IncidentIDs:       []string{incidentID},
			}},
		},
	})
	if err != nil {
		t.Fatalf("marshal research completion: %v", err)
	}
	return "event: run.completed\ndata: " + string(payload) + "\n\n"
}

func diagnosisCompletedStream(t *testing.T) string {
	t.Helper()
	contract := diagnosisContract{
		RootCauses: []store.RootCauseCandidate{{
			Cause:      "研究引用支持的根因",
			Confidence: 0.8,
			Evidence:   []store.RootCauseEvidence{},
		}},
		StepsTaken:  []store.DiagnosisStep{},
		Remediation: []store.Remediation{},
		Summary:     "诊断完成",
	}
	payload, err := json.Marshal(runCompletedData{
		Message: &store.Message{
			ID:             "diagnosis-message",
			ConversationID: "conversation",
			Role:           "assistant",
			Content:        "诊断完成",
			Status:         "complete",
		},
		Contract:   mustJSON(contract),
		StepsTaken: json.RawMessage("[]"),
		Summary:    "诊断完成",
	})
	if err != nil {
		t.Fatalf("marshal diagnosis completion: %v", err)
	}
	return "event: run.completed\ndata: " + string(payload) + "\n\n"
}
