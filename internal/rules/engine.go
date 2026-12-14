package rules

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

type ruleHit struct {
	rule     Rule
	evidence []store.RootCauseEvidence
}

func Evaluate(detail store.IncidentDetail, definitions []Rule, now time.Time) store.Diagnosis {
	return EvaluateForScope(detail, definitions, now, "")
}

func EvaluateForScope(detail store.IncidentDetail, definitions []Rule, now time.Time, environment string) store.Diagnosis {
	now = now.UTC()
	views := signalViews(detail)
	changes := detail.RuleChanges
	if changes == nil {
		changes = detail.Changes
	}
	hits := make([]ruleHit, 0)
	for _, rule := range definitions {
		if !rule.EnabledValue() {
			continue
		}
		if !rule.Scope.Matches(detail.Incident.TargetID, environment) {
			continue
		}
		hit := matchRule(rule, views, changes, detail.Incident.OpenedAt)
		if len(hit.evidence) == 0 {
			continue
		}
		hits = append(hits, hit)
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].rule.Confidence != hits[j].rule.Confidence {
			return hits[i].rule.Confidence > hits[j].rule.Confidence
		}
		if hits[i].rule.Priority != hits[j].rule.Priority {
			return hits[i].rule.Priority > hits[j].rule.Priority
		}
		return hits[i].rule.ID < hits[j].rule.ID
	})

	diagnosis := store.Diagnosis{
		IncidentID:  detail.Incident.ID,
		Source:      "rules",
		RootCauses:  make([]store.RootCauseCandidate, 0, len(hits)),
		Steps:       make([]store.DiagnosisStep, 0),
		Remediation: make([]store.Remediation, 0),
		KBRefs:      make([]string, 0),
		CreatedAt:   now,
	}
	if len(hits) == 0 {
		diagnosis.Summary = "原因未知：没有规则命中当前故障信号。"
		diagnosis.Steps = fallbackSteps()
		return diagnosis
	}

	diagnosis.Summary = diagnosisSummary(hits)
	seenSteps := map[string]struct{}{}
	seenRemediation := map[string]struct{}{}
	seenKBRefs := map[string]struct{}{}
	for _, hit := range hits {
		diagnosis.RootCauses = append(diagnosis.RootCauses, store.RootCauseCandidate{
			Cause:      hit.rule.Cause,
			Confidence: hit.rule.Confidence,
			Evidence:   hit.evidence,
		})
		for _, step := range hit.rule.Steps {
			key := strings.ToLower(strings.TrimSpace(step.Title))
			if _, ok := seenSteps[key]; ok {
				continue
			}
			seenSteps[key] = struct{}{}
			diagnosis.Steps = append(diagnosis.Steps, store.DiagnosisStep{
				Order:  len(diagnosis.Steps) + 1,
				Title:  step.Title,
				Detail: step.Detail,
				Status: "skipped",
			})
		}
		for index, remediation := range hit.rule.Remediation {
			key := strings.ToLower(strings.TrimSpace(remediation.Title + "|" + remediation.Description))
			if _, ok := seenRemediation[key]; ok {
				continue
			}
			seenRemediation[key] = struct{}{}
			remediationID := strings.TrimSpace(remediation.ID)
			if remediationID == "" {
				remediationID = fmt.Sprintf("rem-%s-%d", hit.rule.ID, index+1)
			}
			diagnosis.Remediation = append(diagnosis.Remediation, store.Remediation{
				ID:               remediationID,
				Title:            remediation.Title,
				Description:      remediation.Description,
				Tool:             remediation.Tool,
				Params:           remediation.Params,
				Risk:             remediationRisk(remediation),
				RequiresApproval: remediationNeedsApproval(remediation),
				Status:           "proposed",
			})
		}
		for _, ref := range hit.rule.KBRefs {
			if _, ok := seenKBRefs[ref]; ok {
				continue
			}
			seenKBRefs[ref] = struct{}{}
			diagnosis.KBRefs = append(diagnosis.KBRefs, ref)
		}
	}
	return diagnosis
}

type signalView struct {
	signal store.Signal
	labels map[string]string
}

func signalViews(detail store.IncidentDetail) []signalView {
	views := make([]signalView, 0, len(detail.Signals))
	for _, signal := range detail.Signals {
		if signal.Suppressed {
			continue
		}
		views = append(views, signalView{
			signal: signal,
			labels: signalLabels(detail.Incident, signal),
		})
	}
	return views
}

func signalLabels(incident store.Incident, signal store.Signal) map[string]string {
	labels := make(map[string]string, len(signal.Labels)+12)
	for key, value := range signal.Labels {
		labels[key] = value
	}
	setIfEmpty(labels, "namespace", firstNonEmpty(signal.Namespace, incident.Namespace))
	setIfEmpty(labels, "workload", firstNonEmpty(signal.Workload, incident.Workload))
	setIfEmpty(labels, "node", firstNonEmpty(signal.Node, incident.Node))
	setIfEmpty(labels, "pod", signal.Pod)
	setIfEmpty(labels, "target_id", firstNonEmpty(signal.TargetID, incident.TargetID))
	setIfEmpty(labels, "signal_kind", signal.Kind)
	setIfEmpty(labels, "signal_source", signal.Source)
	setIfEmpty(labels, "signal_severity", signal.Severity)
	setIfEmpty(labels, "signal_message", signal.Message)
	if signal.Kind == "alert" {
		setIfEmpty(labels, "alertname", signal.Name)
	}
	if signal.Kind == "event" {
		setIfEmpty(labels, "event_reason", signal.Name)
	}
	return labels
}

func matchRule(rule Rule, views []signalView, changes []store.ChangeEvent, incidentAt time.Time) ruleHit {
	hit := ruleHit{rule: rule, evidence: make([]store.RootCauseEvidence, 0)}
	changeEvidence := matchRuleChanges(rule.Match, changes, incidentAt)
	if rule.Match.hasChangeCondition() && len(changeEvidence) == 0 {
		return hit
	}
	seen := map[string]struct{}{}
	if rule.Match.hasSignalLeaf() {
		for _, view := range views {
			if !rule.Match.Matches(view.labels) {
				continue
			}
			if _, ok := seen[view.signal.ID]; ok {
				continue
			}
			seen[view.signal.ID] = struct{}{}
			hit.evidence = append(hit.evidence, evidenceFor(view.signal))
			if len(hit.evidence) == 10 {
				break
			}
		}
		if len(hit.evidence) == 0 {
			return hit
		}
	}
	hit.evidence = append(hit.evidence, changeEvidence...)
	return hit
}

func matchRuleChanges(match MatchDefinition, changes []store.ChangeEvent, incidentAt time.Time) []store.RootCauseEvidence {
	if !match.hasChangeCondition() {
		return nil
	}
	window := time.Duration(match.ChangeWithinMinutes) * time.Minute
	from := incidentAt.Add(-window)
	kinds := make(map[string]struct{}, len(match.ChangeKinds))
	for _, kind := range match.ChangeKinds {
		kinds[kind] = struct{}{}
	}
	evidence := make([]store.RootCauseEvidence, 0, 5)
	for _, change := range changes {
		if change.OccurredAt.Before(from) || change.OccurredAt.After(incidentAt) {
			continue
		}
		if len(kinds) > 0 {
			if _, ok := kinds[change.Kind]; !ok {
				continue
			}
		}
		observed := change.OccurredAt.UTC()
		summary := fmt.Sprintf("变更 %s %s/%s：%s", change.Kind, change.Namespace, change.Name, change.Summary)
		if change.Namespace == "" {
			summary = fmt.Sprintf("变更 %s %s：%s", change.Kind, change.Name, change.Summary)
		}
		evidence = append(evidence, store.RootCauseEvidence{
			Kind:       "change",
			Summary:    truncate(summary, 220),
			Ref:        change.ID,
			ObservedAt: &observed,
		})
		if len(evidence) == 5 {
			break
		}
	}
	return evidence
}

func evidenceFor(signal store.Signal) store.RootCauseEvidence {
	kind := "signal"
	if signal.Kind == "event" {
		kind = "event"
	}
	parts := make([]string, 0, 4)
	switch signal.Kind {
	case "event":
		parts = append(parts, "事件 "+signal.Name)
	case "finding":
		parts = append(parts, "巡检发现 "+signal.Name)
	default:
		parts = append(parts, "告警 "+signal.Name)
	}
	if signal.Namespace != "" {
		parts = append(parts, "namespace="+signal.Namespace)
	}
	if signal.Workload != "" {
		parts = append(parts, "workload="+signal.Workload)
	}
	if signal.Node != "" {
		parts = append(parts, "node="+signal.Node)
	}
	summary := strings.Join(parts, " · ")
	if message := strings.TrimSpace(signal.Message); message != "" && message != signal.Name {
		summary += "：" + truncate(message, 180)
	}
	observed := signal.LastSeen
	if observed.IsZero() {
		observed = signal.FirstSeen
	}
	observed = observed.UTC()
	return store.RootCauseEvidence{
		Kind:       kind,
		Summary:    summary,
		Ref:        signal.ID,
		ObservedAt: &observed,
	}
}

func diagnosisSummary(hits []ruleHit) string {
	summary := hits[0].rule.Summary
	if summary == "" {
		summary = hits[0].rule.Cause
	}
	if len(hits) > 1 {
		summary += fmt.Sprintf("（另有 %d 条规则命中）", len(hits)-1)
	}
	return summary
}

func fallbackSteps() []store.DiagnosisStep {
	definitions := []StepDefinition{
		{
			Title:  "确认故障影响范围",
			Detail: "核对故障内信号、namespace / workload / node 与最近一次变更时间。",
		},
		{
			Title:  "查看 Kubernetes Warning 事件",
			Detail: "关注调度失败、镜像拉取、探针失败、重启与资源驱逐等事件。",
		},
		{
			Title:  "查询故障时间窗内的指标与日志",
			Detail: "对比 CPU、内存、延迟、错误率与容器日志，寻找异常起点。",
		},
		{
			Title:  "收集证据后再决定处置",
			Detail: "规则未命中时不要直接执行写入操作；必要时发起只读一键诊断。",
		},
	}
	steps := make([]store.DiagnosisStep, 0, len(definitions))
	for index, definition := range definitions {
		steps = append(steps, store.DiagnosisStep{
			Order:  index + 1,
			Title:  definition.Title,
			Detail: definition.Detail,
			Status: "skipped",
		})
	}
	return steps
}

func remediationRisk(remediation RemediationDefinition) string {
	if remediation.Tool == "" {
		return ""
	}
	if remediation.Risk != "" {
		return remediation.Risk
	}
	return "high_risk"
}

func remediationNeedsApproval(remediation RemediationDefinition) bool {
	if remediation.Tool == "" {
		return false
	}
	if remediation.RequiresApproval != nil {
		return *remediation.RequiresApproval
	}
	return remediationRisk(remediation) != "read"
}

func setIfEmpty(labels map[string]string, key, value string) {
	if strings.TrimSpace(labels[key]) != "" {
		return
	}
	if value = strings.TrimSpace(value); value != "" {
		labels[key] = value
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}
