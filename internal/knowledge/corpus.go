package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

type IncidentReader interface {
	GetIncident(ctx context.Context, id string) (store.IncidentDetail, error)
	ListClosedIncidentIDsMissingCorpus(ctx context.Context, limit int) ([]string, error)
}

func (s *Service) WithIncidentReader(reader IncidentReader) *Service {
	s.incidents = reader
	return s
}

// IndexClosedIncident turns a closed incident's factual record into a published
// corpus entry. The entry goes through the same chunking and embedding path as
// hand-written knowledge, so it never keeps a single permanently pending chunk.
func (s *Service) IndexClosedIncident(ctx context.Context, incidentID string) error {
	if s.incidents == nil {
		return errors.New("incident reader is not configured")
	}
	detail, err := s.incidents.GetIncident(ctx, strings.TrimSpace(incidentID))
	if err != nil {
		return err
	}
	if detail.Incident.Status != "closed" {
		return nil
	}
	input := incidentCorpusInput(detail)
	entryID := "kb-corpus-" + detail.Incident.ID
	if _, err := s.repo.GetKnowledgeEntry(ctx, entryID); err == nil {
		_, err = s.Update(ctx, entryID, input)
		return err
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	input.ID = entryID
	if _, err := s.Create(ctx, input); err != nil {
		if _, getErr := s.repo.GetKnowledgeEntry(ctx, entryID); getErr == nil {
			_, updateErr := s.Update(ctx, entryID, input)
			return updateErr
		}
		return err
	}
	return nil
}

// IndexMissingClosedIncidentCorpora retries corpus indexing for closed incidents
// whose entry is absent. It is safe to call repeatedly.
func (s *Service) IndexMissingClosedIncidentCorpora(ctx context.Context, limit int) (int, error) {
	if s.incidents == nil {
		return 0, errors.New("incident reader is not configured")
	}
	if limit < 1 {
		limit = 50
	}
	ids, err := s.incidents.ListClosedIncidentIDsMissingCorpus(ctx, limit)
	if err != nil {
		return 0, err
	}
	indexed := 0
	var indexErr error
	for _, id := range ids {
		if err := s.IndexClosedIncident(ctx, id); err != nil {
			indexErr = err
			continue
		}
		indexed++
	}
	return indexed, indexErr
}

func incidentCorpusInput(detail store.IncidentDetail) store.KnowledgeInput {
	alerts, _, rootCauseTags, middlewareHint := QueryFromSignals(detail.Signals)
	return store.KnowledgeInput{
		Type:           TypeCase,
		Title:          detail.Incident.Title + " 故障语料",
		Summary:        fmt.Sprintf("故障 %s 已关闭；严重级别 %s；结论：%s", detail.Incident.ID, detail.Incident.Severity, detail.Incident.Resolution),
		Body:           incidentCorpusBody(detail),
		Tags:           []string{"故障语料", detail.Incident.Severity},
		AlertNames:     alerts,
		RootCauseTags:  rootCauseTags,
		MiddlewareType: middlewareHint,
		IncidentRef:    detail.Incident.ID,
		Scope:          store.ScopeRef{TargetID: detail.Incident.TargetID},
		Status:         StatusPublished,
	}
}

func incidentCorpusBody(detail store.IncidentDetail) string {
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
		fmt.Fprintf(&body, "- 关闭时间：%s\n", detail.Incident.ClosedAt.Format(time.RFC3339))
	}
	return body.String()
}
