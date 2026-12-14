package rules

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"k8s-platform/internal/store"
)

func TestEvaluateMatchesAllAnyLabelsAndFindings(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		match   MatchDefinition
		signal  store.Signal
		wantHit bool
	}{
		{
			name: "all requires every condition on the same signal",
			match: MatchDefinition{All: []MatchDefinition{
				{AlertNames: StringList{"KubePodCrashLooping"}},
				{Labels: map[string]string{"namespace": "business"}},
			}},
			signal: store.Signal{
				ID:        "sig-1",
				Kind:      "alert",
				Name:      "KubePodCrashLooping",
				Namespace: "business",
				LastSeen:  now,
			},
			wantHit: true,
		},
		{
			name: "all fails when a label is missing",
			match: MatchDefinition{All: []MatchDefinition{
				{AlertNames: StringList{"KubePodCrashLooping"}},
				{Labels: map[string]string{"namespace": "staging"}},
			}},
			signal: store.Signal{
				ID:        "sig-1",
				Kind:      "alert",
				Name:      "KubePodCrashLooping",
				Namespace: "business",
				LastSeen:  now,
			},
			wantHit: false,
		},
		{
			name: "any accepts an event reason with involved kind",
			match: MatchDefinition{Any: []MatchDefinition{
				{AlertNames: StringList{"KubePodCrashLooping"}},
				{All: []MatchDefinition{
					{EventReason: StringList{"BackOff"}},
					{Labels: map[string]string{"involved_kind": "Pod"}},
				}},
			}},
			signal: store.Signal{
				ID:       "sig-2",
				Kind:     "event",
				Name:     "BackOff",
				Labels:   map[string]string{"involved_kind": "Pod"},
				LastSeen: now,
			},
			wantHit: true,
		},
		{
			name: "label condition must equal exactly",
			match: MatchDefinition{Labels: map[string]string{
				"severity": "critical",
			}},
			signal: store.Signal{
				ID:       "sig-3",
				Kind:     "alert",
				Name:     "KubePodCrashLooping",
				Labels:   map[string]string{"severity": "warning"},
				LastSeen: now,
			},
			wantHit: false,
		},
		{
			name: "finding matches target type and check item",
			match: MatchDefinition{
				TargetTypes: StringList{"cluster"},
				CheckItems:  StringList{"disk_usage"},
			},
			signal: store.Signal{
				ID:   "sig-4",
				Kind: "finding",
				Name: "DiskUsageHigh",
				Labels: map[string]string{
					"target_type": "cluster",
					"check_item":  "disk_usage",
				},
				LastSeen: now,
			},
			wantHit: true,
		},
		{
			name: "finding check item mismatch falls through",
			match: MatchDefinition{
				TargetTypes: StringList{"cluster"},
				CheckItems:  StringList{"disk_usage"},
			},
			signal: store.Signal{
				ID:   "sig-5",
				Kind: "finding",
				Name: "KafkaLagHigh",
				Labels: map[string]string{
					"target_type": "cluster",
					"check_item":  "kafka_lag",
				},
				LastSeen: now,
			},
			wantHit: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rule := Rule{
				ID:         "rule-test",
				Name:       "测试规则",
				Enabled:    boolPointer(true),
				Match:      test.match,
				Cause:      "测试根因",
				Confidence: 0.7,
				Summary:    "测试摘要",
			}
			diagnosis := Evaluate(store.IncidentDetail{
				Incident: store.Incident{ID: "inc-test"},
				Signals:  []store.Signal{test.signal},
			}, []Rule{rule}, now)
			if got := len(diagnosis.RootCauses) > 0; got != test.wantHit {
				t.Fatalf("hit = %v, want %v; diagnosis = %+v", got, test.wantHit, diagnosis)
			}
		})
	}
}

func TestEvaluateSortsByConfidenceAndDeduplicates(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	signal := store.Signal{
		ID:        "sig-crashloop",
		Kind:      "alert",
		Name:      "KubePodCrashLooping",
		Message:   "container keeps restarting",
		Namespace: "business",
		Workload:  "checkout-api",
		FirstSeen: now.Add(-3 * time.Minute),
		LastSeen:  now,
	}
	makeRule := func(id string, confidence float64, priority int, summary string, kbRefs ...string) Rule {
		return Rule{
			ID:         id,
			Name:       id,
			Enabled:    boolPointer(true),
			Match:      MatchDefinition{AlertNames: StringList{"KubePodCrashLooping"}},
			Cause:      "根因 " + id,
			Confidence: confidence,
			Priority:   priority,
			Summary:    summary,
			Steps: []StepDefinition{
				{Title: "共同步骤", Detail: "只保留一次"},
				{Title: "步骤 " + id, Detail: "规则独有"},
			},
			Remediation: []RemediationDefinition{
				{Title: "共同建议", Description: "只保留一次"},
				{Title: "建议 " + id, Description: "规则独有"},
			},
			KBRefs: kbRefs,
		}
	}
	diagnosis := Evaluate(store.IncidentDetail{
		Incident: store.Incident{ID: "inc-test"},
		Signals:  []store.Signal{signal},
	}, []Rule{
		makeRule("rule-low", 0.5, 100, "低置信度", "SOP-LOW"),
		makeRule("rule-a", 0.9, 10, "高置信度 A", "SOP-A"),
		makeRule("rule-b", 0.9, 20, "高置信度 B", "SOP-COMMON"),
	}, now)

	if len(diagnosis.RootCauses) != 3 {
		t.Fatalf("root causes = %d, want 3", len(diagnosis.RootCauses))
	}
	gotOrder := []string{
		diagnosis.RootCauses[0].Cause,
		diagnosis.RootCauses[1].Cause,
		diagnosis.RootCauses[2].Cause,
	}
	wantOrder := []string{"根因 rule-b", "根因 rule-a", "根因 rule-low"}
	for index := range wantOrder {
		if gotOrder[index] != wantOrder[index] {
			t.Fatalf("root cause order = %v, want %v", gotOrder, wantOrder)
		}
	}
	if !strings.HasPrefix(diagnosis.Summary, "高置信度 B") ||
		!strings.Contains(diagnosis.Summary, "另有 2 条规则命中") {
		t.Fatalf("summary = %q", diagnosis.Summary)
	}
	if len(diagnosis.Steps) != 4 {
		t.Fatalf("steps = %d, want 4 after dedupe: %+v", len(diagnosis.Steps), diagnosis.Steps)
	}
	if len(diagnosis.Remediation) != 4 {
		t.Fatalf("remediation = %d, want 4 after dedupe: %+v", len(diagnosis.Remediation), diagnosis.Remediation)
	}
	if len(diagnosis.KBRefs) != 3 {
		t.Fatalf("kb_refs = %v, want 3 unique refs", diagnosis.KBRefs)
	}
	if len(diagnosis.RootCauses[0].Evidence) != 1 {
		t.Fatalf("evidence = %+v, want one signal", diagnosis.RootCauses[0].Evidence)
	}
	if diagnosis.RootCauses[0].Evidence[0].Kind != "signal" {
		t.Fatalf("evidence kind = %q, want signal", diagnosis.RootCauses[0].Evidence[0].Kind)
	}
}

func TestEvaluateChangeConditionUsesIncidentWindow(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rule := Rule{
		ID:         "change-before-failure",
		Name:       "故障前存在变更",
		Cause:      "故障前存在相关变更",
		Confidence: 0.55,
		Match: MatchDefinition{
			ChangeWithinMinutes: 60,
			ChangeKinds:         StringList{"workload"},
		},
	}
	change := store.ChangeEvent{
		ID: "chg-1", Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api",
		Summary: "镜像 checkout-api: v1 -> v2", OccurredAt: now.Add(-10 * time.Minute),
	}
	detail := store.IncidentDetail{
		Incident: store.Incident{ID: "inc-change", OpenedAt: now},
		Changes:  []store.ChangeEvent{change},
	}
	diagnosis := Evaluate(detail, []Rule{rule}, now)
	if len(diagnosis.RootCauses) != 1 || len(diagnosis.RootCauses[0].Evidence) != 1 {
		t.Fatalf("change rule did not hit: %+v", diagnosis)
	}
	if diagnosis.RootCauses[0].Evidence[0].Kind != "change" || diagnosis.RootCauses[0].Evidence[0].Ref != "chg-1" {
		t.Fatalf("change evidence = %+v", diagnosis.RootCauses[0].Evidence)
	}

	detail.Changes[0].OccurredAt = now.Add(-2 * time.Hour)
	if diagnosis := Evaluate(detail, []Rule{rule}, now); len(diagnosis.RootCauses) != 0 {
		t.Fatalf("outside-window change matched: %+v", diagnosis)
	}

	rule.Match.AlertNames = StringList{"DeploymentUnavailable"}
	detail.Changes[0].OccurredAt = now.Add(-10 * time.Minute)
	if diagnosis := Evaluate(detail, []Rule{rule}, now); len(diagnosis.RootCauses) != 0 {
		t.Fatalf("change rule matched without the signal condition: %+v", diagnosis)
	}
	detail.Signals = []store.Signal{{
		ID: "sig-1", Kind: "alert", Name: "DeploymentUnavailable", LastSeen: now,
	}}
	diagnosis = Evaluate(detail, []Rule{rule}, now)
	if len(diagnosis.RootCauses) != 1 || len(diagnosis.RootCauses[0].Evidence) != 2 {
		t.Fatalf("signal+change rule evidence = %+v", diagnosis)
	}
}

func TestEvaluateCollectsAlertAndEventEvidence(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	rule := Rule{
		ID:         "app-crashloop",
		Name:       "应用 CrashLoop",
		Enabled:    boolPointer(true),
		Cause:      "容器反复退出",
		Confidence: 0.82,
		Summary:    "应用 CrashLoop",
		Match: MatchDefinition{Any: []MatchDefinition{
			{AlertNames: StringList{"KubePodCrashLooping"}},
			{All: []MatchDefinition{
				{EventReason: StringList{"BackOff"}},
				{Labels: map[string]string{"involved_kind": "Pod"}},
			}},
		}},
	}
	diagnosis := Evaluate(store.IncidentDetail{
		Incident: store.Incident{ID: "inc-test"},
		Signals: []store.Signal{
			{
				ID:        "sig-alert",
				Kind:      "alert",
				Name:      "KubePodCrashLooping",
				Namespace: "business",
				Workload:  "checkout-api",
				LastSeen:  now,
			},
			{
				ID:       "sig-event",
				Kind:     "event",
				Name:     "BackOff",
				Message:  "Back-off restarting failed container",
				Labels:   map[string]string{"involved_kind": "Pod"},
				LastSeen: now,
			},
		},
	}, []Rule{rule}, now)

	if len(diagnosis.RootCauses) != 1 {
		t.Fatalf("root causes = %d, want 1", len(diagnosis.RootCauses))
	}
	evidence := diagnosis.RootCauses[0].Evidence
	if len(evidence) != 2 {
		t.Fatalf("evidence = %+v, want alert and event", evidence)
	}
	if evidence[0].Kind != "signal" || evidence[1].Kind != "event" {
		t.Fatalf("evidence kinds = %q, %q", evidence[0].Kind, evidence[1].Kind)
	}
}

func TestEvaluateZeroMatchProducesFallbackDiagnosis(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	diagnosis := Evaluate(store.IncidentDetail{
		Incident: store.Incident{ID: "inc-unknown"},
		Signals: []store.Signal{{
			ID:       "sig-unknown",
			Kind:     "alert",
			Name:     "MysteryAlert",
			LastSeen: now,
		}},
	}, nil, now)

	if diagnosis.Source != "rules" {
		t.Fatalf("source = %q, want rules", diagnosis.Source)
	}
	if len(diagnosis.RootCauses) != 0 {
		t.Fatalf("root causes = %+v, want empty", diagnosis.RootCauses)
	}
	if len(diagnosis.Steps) != 4 {
		t.Fatalf("steps = %+v, want 4 fallback steps", diagnosis.Steps)
	}
	if !strings.Contains(diagnosis.Summary, "原因未知") {
		t.Fatalf("summary = %q, want unknown cause", diagnosis.Summary)
	}
	for _, step := range diagnosis.Steps {
		if step.Status != "skipped" {
			t.Fatalf("step status = %q, want skipped", step.Status)
		}
	}
}

func TestEvaluateIgnoresSuppressedSignals(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	rule := Rule{
		ID:         "app-crashloop",
		Name:       "应用 CrashLoop",
		Enabled:    boolPointer(true),
		Match:      MatchDefinition{AlertNames: StringList{"KubePodCrashLooping"}},
		Cause:      "容器反复退出",
		Confidence: 0.82,
	}
	suppressed := store.Signal{
		ID:         "sig-suppressed",
		Kind:       "alert",
		Name:       "KubePodCrashLooping",
		Suppressed: true,
		LastSeen:   now,
	}
	diagnosis := Evaluate(store.IncidentDetail{
		Incident: store.Incident{ID: "inc-test"},
		Signals:  []store.Signal{suppressed},
	}, []Rule{rule}, now)
	if len(diagnosis.RootCauses) != 0 {
		t.Fatalf("suppressed signal produced root causes: %+v", diagnosis.RootCauses)
	}

	active := suppressed
	active.ID = "sig-active"
	active.Suppressed = false
	diagnosis = Evaluate(store.IncidentDetail{
		Incident: store.Incident{ID: "inc-test"},
		Signals:  []store.Signal{suppressed, active},
	}, []Rule{rule}, now)
	if len(diagnosis.RootCauses) != 1 {
		t.Fatalf("active signal did not produce root cause: %+v", diagnosis)
	}
	if evidence := diagnosis.RootCauses[0].Evidence; len(evidence) != 1 || evidence[0].Ref != "sig-active" {
		t.Fatalf("evidence = %+v, want only active signal", evidence)
	}
}

func TestBuiltinCrashLoopRuleRejectsImagePullBackOff(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ruleStore := &memoryRuleStore{}
	if _, err := Seed(context.Background(), ruleStore, BuiltinDiagnosisFS()); err != nil {
		t.Fatalf("seed builtin rules: %v", err)
	}
	definitions := make([]Rule, 0, len(ruleStore.records))
	for _, record := range ruleStore.records {
		rule, err := RuleFromRecord(record)
		if err != nil {
			t.Fatalf("decode rule %s: %v", record.ID, err)
		}
		definitions = append(definitions, rule)
	}

	imagePull := store.Signal{
		ID:       "sig-image-pull",
		Kind:     "event",
		Name:     "BackOff",
		Message:  `Back-off pulling image "busybox:1.36"`,
		Labels:   map[string]string{"involved_kind": "Pod"},
		LastSeen: now,
	}
	diagnosis := Evaluate(store.IncidentDetail{
		Incident: store.Incident{ID: "inc-image-pull"},
		Signals:  []store.Signal{imagePull},
	}, definitions, now)
	if len(diagnosis.RootCauses) != 0 {
		t.Fatalf("image pull backoff matched CrashLoop: %+v", diagnosis.RootCauses)
	}

	crashLoop := imagePull
	crashLoop.ID = "sig-crashloop"
	crashLoop.Message = "Back-off restarting failed container app in pod checkout-api"
	diagnosis = Evaluate(store.IncidentDetail{
		Incident: store.Incident{ID: "inc-crashloop"},
		Signals:  []store.Signal{crashLoop},
	}, definitions, now)
	if len(diagnosis.RootCauses) == 0 ||
		!strings.Contains(diagnosis.RootCauses[0].Cause, "CrashLoopBackOff") {
		t.Fatalf("restart backoff did not match CrashLoop: %+v", diagnosis)
	}
}

func TestBuiltinDiagnosisRulesSeed(t *testing.T) {
	store := &memoryRuleStore{}
	count, err := Seed(context.Background(), store, BuiltinDiagnosisFS())
	if err != nil {
		t.Fatalf("seed builtin rules: %v", err)
	}
	if count != 11 {
		t.Fatalf("seeded = %d, want 11", count)
	}
	want := map[string]bool{
		"app-crashloop":                true,
		"app-oomkilled":                true,
		"node-notready":                true,
		"deployment-replicas":          true,
		"kafka-consumer-lag":           true,
		"mysql-slow-query":             true,
		"redis-memory-high":            true,
		"nginx-config-error":           true,
		"pod-image-pull":               true,
		"node-storage-pressure":        true,
		"recent-change-before-failure": true,
	}
	for _, record := range store.records {
		if !want[record.ID] {
			t.Fatalf("unexpected builtin rule %q", record.ID)
		}
		delete(want, record.ID)
		if !record.Enabled {
			t.Fatalf("builtin rule %q should be enabled", record.ID)
		}
		if record.SourceFile == "" {
			t.Fatalf("builtin rule %q missing source file", record.ID)
		}
		if record.YAML == "" {
			t.Fatalf("builtin rule %q missing raw YAML", record.ID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing builtin rules: %v", want)
	}
}

func TestBuiltinMiddlewareAndStorageRulesMatch(t *testing.T) {
	ruleStore := &memoryRuleStore{}
	if _, err := Seed(context.Background(), ruleStore, BuiltinDiagnosisFS()); err != nil {
		t.Fatalf("seed builtin rules: %v", err)
	}
	definitions := make([]Rule, 0, len(ruleStore.records))
	for _, record := range ruleStore.records {
		rule, err := RuleFromRecord(record)
		if err != nil {
			t.Fatalf("decode rule %s: %v", record.ID, err)
		}
		definitions = append(definitions, rule)
	}
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		signal   store.Signal
		wantRule string
	}{
		{"kafka", store.Signal{Kind: "finding", Name: "KafkaConsumerLagHigh", Labels: map[string]string{"target_type": "kafka", "check_item": "kafka.consumer_group_lag"}}, "Kafka 消费者处理能力不足或消费组暂停"},
		{"mysql", store.Signal{Kind: "finding", Name: "MySQLSlowQueryHigh", Labels: map[string]string{"target_type": "mysql", "check_item": "mysql.slow_query_count"}}, "SQL 访问路径退化、数据量增长或数据库资源不足"},
		{"redis", store.Signal{Kind: "finding", Name: "RedisMemoryHigh", Labels: map[string]string{"target_type": "redis", "check_item": "redis.memory_used_ratio"}}, "Redis 键规模增长、TTL 缺失或 maxmemory 设置不足"},
		{"nginx", store.Signal{Kind: "finding", Name: "NginxConfigInvalid", Labels: map[string]string{"target_type": "nginx", "check_item": "nginx.config"}}, "Nginx 配置语法错误、证书/文件缺失或引用了不存在的 upstream"},
		{"image", store.Signal{Kind: "event", Name: "ImagePullBackOff", Labels: map[string]string{"involved_kind": "Pod"}}, "镜像不存在、仓库不可达或节点缺少 pull 凭据"},
		{"image-alert", store.Signal{Kind: "alert", Name: "KubePodImagePullBackOff"}, "镜像不存在、仓库不可达或节点缺少 pull 凭据"},
		{"disk", store.Signal{Kind: "alert", Name: "KubeNodeDiskPressure", Labels: map[string]string{"target_type": "cluster", "check_item": "node_disk_pressure"}}, "容器日志/镜像/临时文件增长或持久卷容量不足"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.signal.ID = "sig-" + test.name
			test.signal.LastSeen = now
			diagnosis := Evaluate(store.IncidentDetail{Incident: store.Incident{ID: "inc"}, Signals: []store.Signal{test.signal}}, definitions, now)
			if len(diagnosis.RootCauses) == 0 || diagnosis.RootCauses[0].Cause != test.wantRule {
				t.Fatalf("root causes = %+v, want rule %s", diagnosis.RootCauses, test.wantRule)
			}
		})
	}
}

func TestPodImagePullRuleDoesNotMatchGenericPodNotReady(t *testing.T) {
	ruleStore := &memoryRuleStore{}
	if _, err := Seed(context.Background(), ruleStore, BuiltinDiagnosisFS()); err != nil {
		t.Fatalf("seed builtin rules: %v", err)
	}
	definitions := make([]Rule, 0, len(ruleStore.records))
	for _, record := range ruleStore.records {
		rule, err := RuleFromRecord(record)
		if err != nil {
			t.Fatalf("decode rule %s: %v", record.ID, err)
		}
		definitions = append(definitions, rule)
	}
	signal := store.Signal{
		ID: "sig-not-ready", Kind: "alert", Name: "KubePodNotReady",
		LastSeen: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
	}
	diagnosis := Evaluate(store.IncidentDetail{Incident: store.Incident{ID: "inc"}, Signals: []store.Signal{signal}}, definitions, signal.LastSeen)
	for _, cause := range diagnosis.RootCauses {
		if cause.Cause == "镜像不存在、仓库不可达或节点缺少 pull 凭据" {
			t.Fatalf("generic KubePodNotReady matched pod-image-pull: %+v", diagnosis.RootCauses)
		}
	}
}

func TestSeedRejectsDuplicateRuleIDs(t *testing.T) {
	store := &memoryRuleStore{}
	definition := `id: duplicate
name: Duplicate
match:
  alertname: KubePodCrashLooping
cause: duplicate
confidence: 0.5
`
	_, err := Seed(context.Background(), store, fstest.MapFS{
		"one.yaml": {Data: []byte(definition)},
		"two.yaml": {Data: []byte(definition)},
	})
	if err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("seed error = %v, want duplicate id error", err)
	}
}

func TestServiceDiagnoseWritesRuleDiagnosisAndFallback(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ruleStore := &memoryRuleStore{}
	if _, err := Seed(context.Background(), ruleStore, fstest.MapFS{
		"crashloop.yaml": {Data: []byte(`id: app-crashloop
name: 应用 CrashLoop
match:
  alertname: KubePodCrashLooping
cause: 容器反复退出
confidence: 0.82
summary: 应用 CrashLoop
steps:
  - title: 查看日志
remediation:
  - description: 回滚最近变更
kb_refs:
  - SOP-CrashLoop
`)},
	}); err != nil {
		t.Fatalf("seed rule: %v", err)
	}
	reader := &fakeIncidentReader{detail: store.IncidentDetail{
		Incident: store.Incident{ID: "inc-test"},
		Signals: []store.Signal{{
			ID:       "sig-test",
			Kind:     "alert",
			Name:     "KubePodCrashLooping",
			LastSeen: now,
		}},
	}}
	diagnoses := &fakeDiagnosisStore{}
	service := NewService(reader, ruleStore, diagnoses, WithClock(func() time.Time { return now }))

	diagnosis, err := service.Diagnose(context.Background(), "inc-test")
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	if diagnosis.Source != "rules" || len(diagnosis.RootCauses) != 1 {
		t.Fatalf("unexpected diagnosis: %+v", diagnosis)
	}
	if diagnoses.diagnosis.ID != "diag-test" {
		t.Fatalf("store did not receive diagnosis: %+v", diagnoses.diagnosis)
	}

	ruleStore.records = nil
	fallback, err := service.Diagnose(context.Background(), "inc-test")
	if err != nil {
		t.Fatalf("diagnose fallback: %v", err)
	}
	if len(fallback.RootCauses) != 0 || !strings.Contains(fallback.Summary, "原因未知") {
		t.Fatalf("unexpected fallback: %+v", fallback)
	}
}

func TestServiceBackfillWritesMissingDiagnoses(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ruleStore := &memoryRuleStore{}
	if _, err := Seed(context.Background(), ruleStore, fstest.MapFS{
		"crashloop.yaml": {Data: []byte(`id: app-crashloop
name: 应用 CrashLoop
match:
  alertname: KubePodCrashLooping
cause: 容器反复退出
confidence: 0.82
`)},
	}); err != nil {
		t.Fatalf("seed rule: %v", err)
	}
	reader := &fakeIncidentReader{detail: store.IncidentDetail{
		Incident: store.Incident{ID: "inc-backfill"},
		Signals: []store.Signal{{
			ID:       "sig-backfill",
			Kind:     "alert",
			Name:     "KubePodCrashLooping",
			LastSeen: now,
		}},
	}}
	lister := &fakeIncidentLister{ids: []string{"inc-backfill"}}
	diagnoses := &fakeDiagnosisStore{}
	service := NewService(reader, ruleStore, diagnoses, WithClock(func() time.Time { return now }))

	count, err := service.Backfill(context.Background(), lister, 1)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if count != 1 {
		t.Fatalf("backfilled = %d, want 1", count)
	}
	if lister.calls != 2 {
		t.Fatalf("list calls = %d, want 2", lister.calls)
	}
	if diagnoses.diagnosis.IncidentID != "inc-backfill" || len(diagnoses.diagnosis.RootCauses) != 1 {
		t.Fatalf("unexpected backfilled diagnosis: %+v", diagnoses.diagnosis)
	}
}

type memoryRuleStore struct {
	records []store.RuleRecord
}

func TestEvaluateForScopeFiltersRulesByTargetAndEnvironment(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	detail := store.IncidentDetail{
		Incident: store.Incident{ID: "inc-a", TargetID: "tgt-a", Title: "redis"},
		Signals: []store.Signal{{
			ID: "sig-a", Kind: "alert", Name: "RedisMemoryHigh",
			TargetID: "tgt-a", LastSeen: now,
		}},
	}
	match := MatchDefinition{AlertNames: StringList{"RedisMemoryHigh"}}
	definitions := []Rule{
		{ID: "global", Name: "global", Match: match, Cause: "global", Confidence: 0.5},
		{ID: "target-a", Name: "target-a", Match: match, Cause: "target-a", Confidence: 0.6, Scope: store.ScopeRef{TargetID: "tgt-a"}},
		{ID: "target-b", Name: "target-b", Match: match, Cause: "target-b", Confidence: 0.7, Scope: store.ScopeRef{TargetID: "tgt-b"}},
		{ID: "prod", Name: "prod", Match: match, Cause: "prod", Confidence: 0.8, Scope: store.ScopeRef{Environment: "prod"}},
		{ID: "staging", Name: "staging", Match: match, Cause: "staging", Confidence: 0.9, Scope: store.ScopeRef{Environment: "staging"}},
	}
	diagnosis := EvaluateForScope(detail, definitions, now, "prod")
	causes := make([]string, 0, len(diagnosis.RootCauses))
	for _, cause := range diagnosis.RootCauses {
		causes = append(causes, cause.Cause)
	}
	joined := strings.Join(causes, ",")
	for _, expected := range []string{"global", "target-a", "prod"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("missing scoped cause %s in %v", expected, causes)
		}
	}
	for _, rejected := range []string{"target-b", "staging"} {
		if strings.Contains(joined, rejected) {
			t.Fatalf("unexpected scoped cause %s in %v", rejected, causes)
		}
	}
}

func (rulesStore *memoryRuleStore) ListRules(context.Context) ([]store.RuleRecord, error) {
	return append([]store.RuleRecord{}, rulesStore.records...), nil
}

func (rulesStore *memoryRuleStore) UpsertRules(_ context.Context, records []store.RuleRecord) (int, error) {
	index := make(map[string]int, len(rulesStore.records))
	for position, record := range rulesStore.records {
		index[record.ID] = position
	}
	for _, record := range records {
		if position, ok := index[record.ID]; ok {
			rulesStore.records[position] = record
			continue
		}
		index[record.ID] = len(rulesStore.records)
		rulesStore.records = append(rulesStore.records, record)
	}
	return len(records), nil
}

type fakeIncidentReader struct {
	detail store.IncidentDetail
}

func (reader *fakeIncidentReader) GetIncident(context.Context, string) (store.IncidentDetail, error) {
	return reader.detail, nil
}

type fakeDiagnosisStore struct {
	diagnosis store.Diagnosis
}

func (diagnoses *fakeDiagnosisStore) UpsertDiagnosis(_ context.Context, diagnosis store.Diagnosis) (store.Diagnosis, error) {
	diagnosis.ID = "diag-test"
	diagnoses.diagnosis = diagnosis
	return diagnosis, nil
}

type fakeIncidentLister struct {
	ids   []string
	calls int
}

func (lister *fakeIncidentLister) ListIncidentIDsWithoutDiagnosis(context.Context, string, int) ([]string, error) {
	lister.calls++
	if lister.calls > 1 {
		return nil, nil
	}
	return append([]string{}, lister.ids...), nil
}

func boolPointer(value bool) *bool {
	return &value
}
