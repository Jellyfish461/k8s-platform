package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
	"k8s.io/client-go/kubernetes/fake"
)

func TestBuildAgentRunContextSuppliesIncidentEvidence(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	ctx := context.Background()
	now := time.Now().UTC()
	incident, _, err := harness.repo.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "context-supply-proof",
		Kind:        "alert",
		Source:      "alertmanager",
		Name:        "KubePodCrashLooping",
		Summary:     "checkout-api CrashLoopBackOff",
		Message:     "Pod 在 10 分钟内反复重启",
		Severity:    "critical",
		Status:      "firing",
		GroupKey:    "business/checkout-api",
		Namespace:   "business",
		Workload:    "checkout-api",
		TargetID:    "tgt-business",
		Labels:      map[string]string{"context_label": "LabelsMarker"},
		Annotations: map[string]string{"context_annotation": "AnnotationsMarker"},
		StartsAt:    now.Add(-10 * time.Minute),
		LastSeen:    now.Add(-time.Minute),
	}, "business/checkout-api", nil, now)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	if _, err := harness.repo.UpsertDiagnosis(ctx, store.Diagnosis{
		IncidentID: incident.ID,
		Source:     "rules",
		Summary:    "规则诊断标记",
	}); err != nil {
		t.Fatalf("upsert rule diagnosis: %v", err)
	}
	if _, err := harness.repo.UpsertDiagnosis(ctx, store.Diagnosis{
		IncidentID: incident.ID,
		Source:     "agent",
		Summary:    "Agent 诊断标记",
		RunID:      "run-prior",
	}); err != nil {
		t.Fatalf("upsert agent diagnosis: %v", err)
	}
	operation, err := harness.repo.CreateOperation(ctx, store.OperationInput{
		Tool:       "restart_workload",
		Params:     json.RawMessage(`{"namespace":"business","workload":"checkout-api"}`),
		Target:     json.RawMessage(`{}`),
		Initiator:  "user:test",
		IncidentID: &incident.ID,
		Risk:       "high_risk",
	})
	if err != nil {
		t.Fatalf("create operation: %v", err)
	}
	if _, err := harness.repo.CompleteOperation(ctx, operation.ID, "succeeded", "已有操作标记"); err != nil {
		t.Fatalf("complete operation: %v", err)
	}
	if _, err := harness.repo.RecordChange(ctx, store.ChangeInput{
		TargetID:   "tgt-business",
		Kind:       "workload",
		ObjectKind: "Deployment",
		Namespace:  "business",
		Name:       "checkout-api",
		ChangeType: "updated",
		Summary:    "最近变更标记",
		OccurredAt: now.Add(-5 * time.Minute),
		Labels:     map[string]string{"workload": "checkout-api"},
	}); err != nil {
		t.Fatalf("record change: %v", err)
	}
	if _, err := harness.repo.RecordChange(ctx, store.ChangeInput{
		TargetID:   "tgt-business",
		Kind:       "node",
		ObjectKind: "Node",
		Name:       "k8s-worker1",
		ChangeType: "updated",
		Summary:    "目标节点变更标记",
		OccurredAt: now.Add(-4 * time.Minute),
	}); err != nil {
		t.Fatalf("record node change: %v", err)
	}
	if _, err := harness.repo.RecordChange(ctx, store.ChangeInput{
		TargetID:   "tgt-business",
		Kind:       "node",
		ObjectKind: "Node",
		Name:       "k8s-worker2",
		ChangeType: "updated",
		Summary:    "无关节点变更标记",
		OccurredAt: now.Add(-3 * time.Minute),
	}); err != nil {
		t.Fatalf("record unrelated node change: %v", err)
	}
	if _, err := harness.repo.CreateTarget(ctx, store.TargetInput{
		Name:           "other-cluster",
		Kind:           "cluster",
		KubeconfigPath: "/tmp/other-cluster",
	}); err != nil {
		t.Fatalf("create unrelated target: %v", err)
	}

	targetService := targets.NewService(harness.repo, fixedTargetProvider{client: fake.NewSimpleClientset()}, nil)
	srv := &server{repo: harness.repo, opts: Options{Targets: targetService}}
	runContext := srv.buildAgentRunContext(ctx, createRunRequest{IncidentID: incident.ID})

	if runContext.Incident == nil {
		t.Fatal("run context is missing the incident")
	}
	if len(runContext.Incident.Signals) == 0 {
		t.Fatal("run context is missing incident signals")
	}
	signal := runContext.Incident.Signals[0]
	if signal.Labels["context_label"] != "LabelsMarker" {
		t.Fatalf("signal labels were not supplied: %+v", signal.Labels)
	}
	if signal.Annotations["context_annotation"] != "AnnotationsMarker" {
		t.Fatalf("signal annotations were not supplied: %+v", signal.Annotations)
	}
	if len(runContext.Incident.Changes) != 1 || runContext.Incident.Changes[0].Summary != "最近变更标记" {
		t.Fatalf("recent changes were not supplied: %+v", runContext.Incident.Changes)
	}
	sources := map[string]string{}
	for _, diagnosis := range runContext.Incident.Diagnoses {
		sources[diagnosis.Source] = diagnosis.Summary
	}
	if sources["rules"] != "规则诊断标记" || sources["agent"] != "Agent 诊断标记" {
		t.Fatalf("existing diagnoses were not supplied: %+v", runContext.Incident.Diagnoses)
	}
	if runContext.Incident.RuleDiagnosis == nil || runContext.Incident.RuleDiagnosis.Summary != "规则诊断标记" {
		t.Fatalf("rule diagnosis was not separated for the prompt: %+v", runContext.Incident.RuleDiagnosis)
	}
	if len(runContext.Incident.Operations) != 1 ||
		runContext.Incident.Operations[0].ID != operation.ID ||
		runContext.Incident.Operations[0].ResultSummary != "已有操作标记" {
		t.Fatalf("incident operations were not supplied: %+v", runContext.Incident.Operations)
	}
	if len(runContext.RemediationDefinitions) == 0 {
		t.Fatal("built-in remediation definitions were not supplied")
	}
	foundDefinition := false
	for _, definition := range runContext.RemediationDefinitions {
		if definition.ID == "restart-and-verify" {
			foundDefinition = true
			break
		}
	}
	if !foundDefinition {
		t.Fatal("restart-and-verify remediation definition was not supplied")
	}
	if len(runContext.Targets) != 1 || runContext.Targets[0].ID != "tgt-business" {
		t.Fatalf("targets were not limited to the current scope: %+v", runContext.Targets)
	}
	metrics := map[string]bool{}
	for _, metric := range runContext.MetricCatalog {
		metrics[metric.Key] = true
	}
	for _, key := range []string{"restarts", "cpu", "memory"} {
		if !metrics[key] {
			t.Fatalf("cluster metric template %s is missing: %+v", key, runContext.MetricCatalog)
		}
	}
	if metrics["redis_memory"] {
		t.Fatalf("middleware metric template leaked into cluster scope: %+v", runContext.MetricCatalog)
	}

	nodeIncident, _, err := harness.repo.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "node-context-supply-proof",
		Kind:        "alert",
		Source:      "alertmanager",
		Name:        "KubeNodeNotReady",
		Summary:     "k8s-worker1 NotReady",
		Message:     "节点不可调度",
		Severity:    "critical",
		Status:      "firing",
		GroupKey:    "k8s-worker1",
		Node:        "k8s-worker1",
		TargetID:    "tgt-business",
		StartsAt:    now.Add(-10 * time.Minute),
		LastSeen:    now.Add(-time.Minute),
	}, "k8s-worker1", nil, now)
	if err != nil {
		t.Fatalf("create node incident: %v", err)
	}
	nodeContext := srv.buildAgentRunContext(ctx, createRunRequest{IncidentID: nodeIncident.ID})
	if len(nodeContext.Incident.Changes) != 1 ||
		nodeContext.Incident.Changes[0].Summary != "目标节点变更标记" {
		t.Fatalf("node incident received unrelated changes: %+v", nodeContext.Incident.Changes)
	}
}

func TestMetricTemplatesAndTargetsFollowScope(t *testing.T) {
	targetList := []store.Target{
		{ID: "tgt-business", Name: "business", Kind: "cluster", Status: "connected"},
		{ID: "tgt-redis", Name: "order-redis", Kind: "middleware", Type: "redis", ClusterID: "tgt-business", Status: "connected"},
		{ID: "tgt-mysql", Name: "order-mysql", Kind: "middleware", Type: "mysql", ClusterID: "tgt-business", Status: "connected"},
		{ID: "tgt-other", Name: "other", Kind: "cluster", Status: "connected"},
	}

	clusterMetrics := metricTemplatesForTargets(targetList, "tgt-business", "tgt-business")
	clusterKeys := map[string]bool{}
	for _, metric := range clusterMetrics {
		clusterKeys[metric.Key] = true
	}
	if !clusterKeys["restarts"] || !clusterKeys["cpu"] || !clusterKeys["memory"] ||
		clusterKeys["redis_memory"] || clusterKeys["mysql_slow_queries"] {
		t.Fatalf("unexpected cluster metric templates: %+v", clusterMetrics)
	}
	redisMetrics := metricTemplatesForTargets(targetList, "tgt-redis", "")
	if len(redisMetrics) != 1 || redisMetrics[0].Key != "redis_memory" {
		t.Fatalf("unexpected redis metric templates: %+v", redisMetrics)
	}

	related := scopeRelatedTargets(targetList, "tgt-business")
	relatedIDs := map[string]bool{}
	for _, target := range related {
		relatedIDs[target.ID] = true
	}
	if !relatedIDs["tgt-business"] || !relatedIDs["tgt-redis"] || !relatedIDs["tgt-mysql"] || relatedIDs["tgt-other"] {
		t.Fatalf("unexpected scope targets: %+v", related)
	}
	redisRelated := scopeRelatedTargets(targetList, "tgt-redis")
	if len(redisRelated) != 2 || redisRelated[0].ID != "tgt-business" ||
		redisRelated[1].ID != "tgt-redis" {
		t.Fatalf("middleware scope should include only its cluster and itself: %+v", redisRelated)
	}
}

func TestAgentDiagnoseStepsDerivedFromToolEvents(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	incident := seedIncident(t, harness.repo, "steps from events", "open", "warning")
	contractRaw := `{"root_causes":[{"cause":"配置错误","confidence":0.9,"evidence":[]}],"steps_taken":[{"order":1,"title":"模型编造步骤","tool":"fabricated_tool","status":"completed"}],"remediation":[],"summary":"配置错误导致启动失败"}`
	payload, _ := json.Marshal(map[string]any{
		"message": map[string]any{
			"id": "msg-steps", "conversation_id": "conv-steps", "role": "assistant",
			"content": contractRaw, "status": "complete", "created_at": "2026-12-12T10:00:00Z",
		},
		"contract": json.RawMessage(contractRaw),
		"summary":  "配置错误导致启动失败",
	})
	harness.agentClient.stream = strings.Join([]string{
		`event: tool.started`,
		`data: {"tool_call_id":"tc-get","tool":"mcp__platform__k8s_get","params":{"kind":"Pod"},"status":"running","risk":"read","requires_approval":false}`,
		``,
		`event: tool.finished`,
		`data: {"tool_call_id":"tc-get","tool":"mcp__platform__k8s_get","params":{"kind":"Pod"},"status":"executed","summary":"读取 Pod 成功","requires_approval":false}`,
		``,
		`event: tool.started`,
		`data: {"tool_call_id":"tc-submit","tool":"mcp__platform__submit_diagnosis","params":{},"status":"running","risk":"read","requires_approval":false}`,
		``,
		`event: tool.finished`,
		`data: {"tool_call_id":"tc-submit","tool":"mcp__platform__submit_diagnosis","params":{},"status":"executed","summary":"诊断已提交","requires_approval":false}`,
		``,
		`event: run.completed`,
		`data: ` + string(payload),
		``,
	}, "\n")

	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", token,
		`{"mode":"diagnose","prompt":"诊断","incident_id":"`+incident.ID+`"}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start diagnose status = %d, body = %s", start.Code, start.Body.String())
	}
	var run store.AgentRun
	if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	waitForRunEvent(t, harness.repo, run.ID, "run.completed", nil)

	completedRun, err := harness.repo.GetAgentRunInternal(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("get completed run: %v", err)
	}
	if completedRun.ToolCallCount != 1 {
		t.Fatalf("tool_call_count = %d, want 1 (submit_diagnosis must not count toward the tool budget)", completedRun.ToolCallCount)
	}

	detail, err := harness.repo.GetIncident(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("get incident: %v", err)
	}
	if len(detail.Diagnoses) != 1 {
		t.Fatalf("diagnoses = %+v", detail.Diagnoses)
	}
	steps := detail.Diagnoses[0].Steps
	if len(steps) != 1 || steps[0].Tool != "k8s_get" || steps[0].Title != "调用 k8s_get" ||
		steps[0].Detail != "读取 Pod 成功" || steps[0].StartedAt == nil || steps[0].FinishedAt == nil {
		t.Fatalf("diagnosis steps were not derived from tool events: %+v", steps)
	}
	for _, step := range steps {
		if step.Tool == "submit_diagnosis" || step.Tool == "fabricated_tool" {
			t.Fatalf("unexpected diagnosis step: %+v", step)
		}
	}

	events, err := harness.repo.ListRunEventsAfter(context.Background(), run.ID, -1)
	if err != nil {
		t.Fatalf("list run events: %v", err)
	}
	for _, event := range events {
		if event.Type != "run.completed" {
			continue
		}
		var completed runCompletedData
		if err := json.Unmarshal(event.Payload, &completed); err != nil {
			t.Fatalf("decode run.completed event: %v", err)
		}
		var published []store.DiagnosisStep
		if err := json.Unmarshal(completed.StepsTaken, &published); err != nil {
			t.Fatalf("decode published steps: %v", err)
		}
		if len(published) != 1 || published[0].Tool != "k8s_get" {
			t.Fatalf("run.completed steps_taken = %+v", published)
		}
		return
	}
	t.Fatal("run.completed event not found")
}

func TestRunFailedAlwaysHasReadableReason(t *testing.T) {
	cases := []struct {
		name      string
		errorCode string
		wantText  string
	}{
		{name: "contract invalid", errorCode: "diagnosis_contract_invalid", wantText: "格式校验"},
		{name: "writeback failed", errorCode: "diagnosis_writeback_failed", wantText: "保存"},
		{name: "timeout", errorCode: "context deadline exceeded", wantText: "超时"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if message := readableRunFailure(testCase.errorCode); !strings.Contains(message, testCase.wantText) {
				t.Fatalf("readableRunFailure(%q) = %q, want %q", testCase.errorCode, message, testCase.wantText)
			}
			harness := newTestHarness(t, time.Hour, time.Now().UTC())
			incident := seedIncident(t, harness.repo, "readable failure", "open", "warning")
			harness.agentClient.stream = strings.Join([]string{
				`event: run.failed`,
				`data: {"error":"` + testCase.errorCode + `","message":""}`,
				``,
			}, "\n")
			token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
			start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", token,
				`{"mode":"diagnose","prompt":"诊断","incident_id":"`+incident.ID+`"}`)
			if start.Code != http.StatusAccepted {
				t.Fatalf("start diagnose status = %d, body = %s", start.Code, start.Body.String())
			}
			var run store.AgentRun
			if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
				t.Fatalf("decode run: %v", err)
			}
			waitForRunEvent(t, harness.repo, run.ID, "run.failed", func(event store.StoredRunEvent) bool {
				finished, _ := harness.repo.GetAgentRunInternal(context.Background(), run.ID)
				return finished.Status == "failed"
			})
			finished, err := harness.repo.GetAgentRunInternal(context.Background(), run.ID)
			if err != nil {
				t.Fatalf("get finished run: %v", err)
			}
			if finished.AbortedReason == "" || !strings.Contains(finished.AbortedReason, testCase.wantText) {
				t.Fatalf("aborted_reason = %q, want %q", finished.AbortedReason, testCase.wantText)
			}
			events, err := harness.repo.ListRunEventsAfter(context.Background(), run.ID, -1)
			if err != nil {
				t.Fatalf("list events: %v", err)
			}
			for _, event := range events {
				if event.Type != "run.failed" {
					continue
				}
				var payload runFailedData
				if err := json.Unmarshal(event.Payload, &payload); err != nil {
					t.Fatalf("decode run.failed event: %v", err)
				}
				if strings.TrimSpace(payload.Message) == "" {
					t.Fatalf("run.failed event has empty readable message: %s", event.Payload)
				}
				break
			}
		})
	}
}
