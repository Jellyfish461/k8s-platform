package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// IndexClosedIncidentCorpus makes the factual record of a closed incident
// searchable. The refined case draft remains a separate knowledge entry.
func (p *Postgres) IndexClosedIncidentCorpus(ctx context.Context, incidentID string) error {
	detail, err := p.GetIncident(ctx, incidentID)
	if err != nil {
		return err
	}
	entryID := "kb-corpus-" + detail.Incident.ID
	body := incidentCorpusBody(detail)
	tags, _ := json.Marshal([]string{"故障语料", detail.Incident.Severity})
	alerts, _ := json.Marshal(incidentCorpusAlerts(detail.Signals))
	rootTags, _ := json.Marshal(detail.Incident.RootCauseTags)
	scope := ScopeRef{TargetID: detail.Incident.TargetID}
	summary := fmt.Sprintf("故障 %s 已关闭；严重级别 %s；结论：%s", detail.Incident.ID, detail.Incident.Severity, detail.Incident.Resolution)
	title := detail.Incident.Title + " 故障语料"

	result, err := p.db.ExecContext(ctx, `
		INSERT INTO knowledge_entries (
			id, type, title, summary, body, tags, alert_names, root_cause_tags,
			incident_ref, scope, status, embedding_status
		)
		VALUES ($1, 'case', $2, $3, $4, $5, $6, $7, $8, $9, 'published', 'pending')
		ON CONFLICT (id) DO NOTHING
	`, entryID, title, summary, body, tags, alerts, rootTags, detail.Incident.ID, encodeJSON(scope))
	if err != nil {
		return fmt.Errorf("index incident corpus entry: %w", err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return nil
	}
	if _, err := p.db.ExecContext(ctx, `
		INSERT INTO knowledge_chunks (id, entry_id, ordinal, heading, content)
		VALUES ($1, $2, 0, '故障语料', $3)
		ON CONFLICT (entry_id, ordinal) DO NOTHING
	`, "kbc-corpus-"+detail.Incident.ID, entryID, body); err != nil {
		return fmt.Errorf("index incident corpus chunk: %w", err)
	}
	return nil
}

func incidentCorpusAlerts(signals []Signal) []string {
	set := make(map[string]struct{}, len(signals))
	for _, signal := range signals {
		if value := strings.TrimSpace(signal.Name); value != "" {
			set[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func incidentCorpusBody(detail IncidentDetail) string {
	var body strings.Builder
	body.WriteString("# " + detail.Incident.Title + " 故障语料\n\n")
	body.WriteString("## 症状\n\n")
	fmt.Fprintf(&body, "- 故障：%s\n- 严重级别：%s\n- 状态：%s\n", detail.Incident.ID, detail.Incident.Severity, detail.Incident.Status)
	for _, signal := range detail.Signals {
		fmt.Fprintf(&body, "- %s / %s：%s（%s，%s，count=%d）\n", signal.Kind, signal.Name, signal.Message, signal.Severity, signal.Status, signal.Count)
	}
	body.WriteString("\n## 根因\n\n")
	if len(detail.Incident.RootCauseTags) > 0 {
		body.WriteString("- 根因标签：" + strings.Join(detail.Incident.RootCauseTags, "、") + "\n")
	}
	for _, diagnosis := range detail.Diagnoses {
		fmt.Fprintf(&body, "- %s：%s\n", diagnosis.Source, diagnosis.Summary)
		for _, cause := range diagnosis.RootCauses {
			fmt.Fprintf(&body, "  - %s（置信度 %.2f）\n", cause.Cause, cause.Confidence)
		}
	}
	body.WriteString("\n## 证据\n\n")
	for _, signal := range detail.Signals {
		fmt.Fprintf(&body, "- %s：%s\n", signal.Name, signal.Message)
	}
	body.WriteString("\n## 处置\n\n")
	for _, operation := range detail.Operations {
		summary := ""
		if operation.ResultSummary != nil {
			summary = *operation.ResultSummary
		}
		fmt.Fprintf(&body, "- %s：%s（%s，生效性 %s）\n", operation.Tool, summary, operation.Status, operation.Effectiveness)
	}
	body.WriteString("\n## 结果\n\n")
	fmt.Fprintf(&body, "- 关闭结论：%s\n", detail.Incident.Resolution)
	if detail.Incident.ClosedAt != nil {
		fmt.Fprintf(&body, "- 关闭时间：%s\n", detail.Incident.ClosedAt.Format(timeRFC3339))
	}
	return body.String()
}

const timeRFC3339 = "2006-01-02T15:04:05Z07:00"
