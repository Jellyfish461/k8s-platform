package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

const (
	TypeSOP  = "sop"
	TypeCase = "case"

	StatusDraft     = "draft"
	StatusPublished = "published"

	promptBodyRunes = 6000
)

type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}

type DraftGenerator interface {
	Draft(ctx context.Context, detail store.IncidentDetail) (string, error)
}

type Store interface {
	ListKnowledgeEntries(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error)
	GetKnowledgeEntry(ctx context.Context, id string) (store.KnowledgeEntry, error)
	CreateKnowledgeEntry(ctx context.Context, input store.KnowledgeInput) (store.KnowledgeEntry, error)
	UpdateKnowledgeEntry(ctx context.Context, id string, input store.KnowledgeInput) (store.KnowledgeEntry, error)
	DeleteKnowledgeEntry(ctx context.Context, id string) error
	SearchKnowledge(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error)
	ListKnowledgeEntriesByIDs(ctx context.Context, ids []string) ([]store.KnowledgeEntry, error)
	SetKnowledgeEmbedding(ctx context.Context, id string, expectedUpdatedAt time.Time, embedding []float32, errorMessage string) (store.KnowledgeEntry, error)
	ReplaceKnowledgeChunks(ctx context.Context, entryID string, inputs []store.KnowledgeChunkInput) ([]store.KnowledgeChunk, error)
	ListKnowledgeChunks(ctx context.Context, entryID string) ([]store.KnowledgeChunk, error)
	SetKnowledgeChunkEmbedding(ctx context.Context, chunkID string, embedding []float32, errorMessage string) (store.KnowledgeEntry, error)
}

type Service struct {
	repo           Store
	embedder       Embedder
	embeddingAwait time.Duration
	drafter        DraftGenerator
	incidents      IncidentReader
}

func NewService(repo Store, embedder Embedder, embeddingAwait time.Duration) *Service {
	if embeddingAwait <= 0 {
		embeddingAwait = 5 * time.Second
	}
	return &Service{repo: repo, embedder: embedder, embeddingAwait: embeddingAwait}
}

func (s *Service) WithDrafter(drafter DraftGenerator) *Service {
	s.drafter = drafter
	return s
}

func (s *Service) List(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error) {
	normalizeFilter(&filter)
	result, err := s.repo.ListKnowledgeEntries(ctx, filter)
	if err != nil {
		return store.KnowledgePage{}, err
	}
	return result, nil
}

func (s *Service) Get(ctx context.Context, id string) (store.KnowledgeEntry, error) {
	entry, err := s.repo.GetKnowledgeEntry(ctx, id)
	if err != nil {
		return store.KnowledgeEntry{}, err
	}
	chunks, err := s.repo.ListKnowledgeChunks(ctx, id)
	if err == nil {
		entry.Chunks = chunks
	}
	return entry, nil
}

func (s *Service) Create(ctx context.Context, input store.KnowledgeInput) (store.KnowledgeEntry, error) {
	if err := validateInput(&input); err != nil {
		return store.KnowledgeEntry{}, err
	}
	DeriveStructuredKeys(&input)
	entry, err := s.repo.CreateKnowledgeEntry(ctx, input)
	if err != nil {
		return store.KnowledgeEntry{}, err
	}
	return s.indexEntry(ctx, entry), nil
}

func (s *Service) Update(ctx context.Context, id string, input store.KnowledgeInput) (store.KnowledgeEntry, error) {
	if err := validateInput(&input); err != nil {
		return store.KnowledgeEntry{}, err
	}
	DeriveStructuredKeys(&input)
	entry, err := s.repo.UpdateKnowledgeEntry(ctx, id, input)
	if err != nil {
		return store.KnowledgeEntry{}, err
	}
	return s.indexEntry(ctx, entry), nil
}

func (s *Service) Delete(ctx context.Context, id string) error {
	return s.repo.DeleteKnowledgeEntry(ctx, id)
}

func (s *Service) Search(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error) {
	normalizeFilter(&filter)
	warning := ""
	if strings.TrimSpace(filter.Query) != "" && s.embedder != nil {
		embedCtx, cancel := context.WithTimeout(ctx, s.embeddingAwait)
		embedding, err := s.embedder.Embed(embedCtx, searchInput(filter.Query))
		cancel()
		if err != nil {
			warning = "语义检索暂不可用，已降级为结构化与全文召回"
		} else {
			filter.Embedding = embedding
		}
	}
	result, err := s.repo.SearchKnowledge(ctx, filter)
	if err != nil {
		return store.KnowledgePage{}, err
	}
	if warning != "" {
		result.Warning = warning
	}
	return result, nil
}

func (s *Service) PromptRefs(ctx context.Context, refs []string) ([]store.KnowledgeEntry, error) {
	return s.repo.ListKnowledgeEntriesByIDs(ctx, refs)
}

func (s *Service) CreateCaseDraft(
	ctx context.Context,
	detail store.IncidentDetail,
	request store.KnowledgeInput,
) (store.KnowledgeEntry, error) {
	if detail.Incident.Status != "closed" {
		return store.KnowledgeEntry{}, store.ErrConflict
	}
	if request.Title == "" {
		request.Title = detail.Incident.Title + " 案例复盘"
	}
	request.Summary = strings.TrimSpace(request.Summary)
	if request.Summary == "" {
		request.Summary = fmt.Sprintf(
			"故障 %s 于 %s 关闭，严重级别 %s。",
			detail.Incident.ID,
			closedAt(detail.Incident.ClosedAt),
			detail.Incident.Severity,
		)
	}
	request.Body = incidentCaseBody(detail, request.Body)
	if s.drafter != nil {
		draftCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		draft, err := s.drafter.Draft(draftCtx, detail)
		cancel()
		if err == nil && validCaseDraft(draft) {
			request.Body = draft
		}
	}
	request.EffectiveRemediation = effectiveRemediations(detail)
	alerts, _, rootCauseTags, middlewareHint := QueryFromSignals(detail.Signals)
	request.AlertNames = alerts
	request.RootCauseTags = rootCauseTags
	request.MiddlewareType = middlewareHint
	request.Type = TypeCase
	request.Status = StatusDraft
	request.IncidentRef = detail.Incident.ID
	if request.Scope.TargetID == "" {
		request.Scope.TargetID = detail.Incident.TargetID
	}
	return s.Create(ctx, request)
}

func (s *Service) indexEntry(ctx context.Context, entry store.KnowledgeEntry) store.KnowledgeEntry {
	chunks, err := s.repo.ReplaceKnowledgeChunks(ctx, entry.ID, ChunkKnowledge(entry.Title, entry.Body))
	if err != nil {
		s.markChunksFailed(entry, "knowledge chunk rebuild failed")
		return entry
	}
	entry.Chunks = chunks
	entry.EmbeddingStatus = "pending"
	entry.EmbeddingError = ""
	if s.embedder == nil {
		s.markChunksFailed(entry, "embedding endpoint is not configured")
		return s.refreshEntry(entry)
	}
	go func() {
		for _, chunk := range chunks {
			embedCtx, cancel := context.WithTimeout(context.Background(), s.embeddingAwait)
			embedding, embedErr := s.embedder.Embed(embedCtx, searchInput(entry.Title+"\n"+chunk.Heading+"\n"+chunk.Content))
			cancel()
			message := ""
			if embedErr != nil {
				message = "embedding endpoint unavailable: " + truncateEmbeddingError(embedErr)
				embedding = nil
			}
			_, _ = s.repo.SetKnowledgeChunkEmbedding(context.Background(), chunk.ID, embedding, message)
		}
	}()
	return entry
}

func (s *Service) markChunksFailed(entry store.KnowledgeEntry, message string) {
	for _, chunk := range entry.Chunks {
		_, _ = s.repo.SetKnowledgeChunkEmbedding(context.Background(), chunk.ID, nil, message)
	}
}

func (s *Service) refreshEntry(entry store.KnowledgeEntry) store.KnowledgeEntry {
	refreshed, err := s.repo.GetKnowledgeEntry(context.Background(), entry.ID)
	if err != nil {
		return entry
	}
	if chunks, chunkErr := s.repo.ListKnowledgeChunks(context.Background(), entry.ID); chunkErr == nil {
		refreshed.Chunks = chunks
	}
	return refreshed
}

func truncateEmbeddingError(err error) string {
	message := strings.TrimSpace(err.Error())
	runes := []rune(message)
	if len(runes) > 240 {
		return string(runes[:240])
	}
	return message
}

func searchInput(text string) string {
	return strings.TrimSpace(text)
}

var caseDraftSectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^#{1,6}\s*症状\s*[：:]?\s*$`),
	regexp.MustCompile(`(?m)^#{1,6}\s*根因\s*[：:]?\s*$`),
	regexp.MustCompile(`(?m)^#{1,6}\s*证据\s*[：:]?\s*$`),
	regexp.MustCompile(`(?m)^#{1,6}\s*有效处置\s*[：:]?\s*$`),
	regexp.MustCompile(`(?m)^#{1,6}\s*预防\s*[：:]?\s*$`),
}

func validCaseDraft(body string) bool {
	body = strings.TrimSpace(body)
	if body == "" {
		return false
	}
	for _, pattern := range caseDraftSectionPatterns {
		if !pattern.MatchString(body) {
			return false
		}
	}
	return true
}

func validateInput(input *store.KnowledgeInput) error {
	input.Scope.TargetID = strings.TrimSpace(input.Scope.TargetID)
	input.Scope.Environment = strings.TrimSpace(input.Scope.Environment)
	if input.Type != TypeSOP && input.Type != TypeCase {
		return errors.New("type must be sop or case")
	}
	if input.Title == "" || strings.TrimSpace(input.Body) == "" {
		return errors.New("title and body are required")
	}
	if input.Status != StatusDraft && input.Status != StatusPublished {
		return errors.New("status must be draft or published")
	}
	switch input.MiddlewareType {
	case "", "redis", "kafka", "mysql", "nginx":
	default:
		return errors.New("middleware_type is invalid")
	}
	if len(input.Scope.TargetID) > 200 {
		return errors.New("scope target_id must be at most 200 characters")
	}
	if len(input.Scope.Environment) > 100 {
		return errors.New("scope environment must be at most 100 characters")
	}
	return nil
}

func normalizeFilter(filter *store.KnowledgeFilter) {
	filter.TargetID = strings.TrimSpace(filter.TargetID)
	filter.Environment = strings.TrimSpace(filter.Environment)
	if filter.TargetID != "" || filter.Environment != "" {
		filter.EnforceScope = true
	}
}

func incidentCaseBody(detail store.IncidentDetail, extra string) string {
	var body strings.Builder
	body.WriteString("# 故障复盘案例\n\n## 概要\n\n")
	fmt.Fprintf(
		&body,
		"- 故障：%s\n- 状态：%s\n- 严重级别：%s\n- 开启：%s\n- 关闭：%s\n- 处置说明：%s\n",
		detail.Incident.ID,
		detail.Incident.Status,
		detail.Incident.Severity,
		detail.Incident.OpenedAt.Format(time.RFC3339),
		closedAt(detail.Incident.ClosedAt),
		detail.Incident.Resolution,
	)

	body.WriteString("\n## 信号\n\n")
	for _, signal := range detail.Signals {
		fmt.Fprintf(
			&body,
			"- %s / %s：%s（%s，%s，count=%d）\n",
			signal.Kind,
			signal.Name,
			signal.Message,
			signal.Severity,
			signal.Status,
			signal.Count,
		)
	}

	body.WriteString("\n## 诊断\n\n")
	for _, diagnosis := range detail.Diagnoses {
		fmt.Fprintf(&body, "### %s\n\n%s\n\n", diagnosis.Source, diagnosis.Summary)
		for _, cause := range diagnosis.RootCauses {
			fmt.Fprintf(&body, "- 根因候选：%s（置信度 %.2f）\n", cause.Cause, cause.Confidence)
		}
	}

	body.WriteString("\n## 处置\n\n")
	for _, operation := range detail.Operations {
		summary := ""
		if operation.ResultSummary != nil {
			summary = *operation.ResultSummary
		}
		fmt.Fprintf(&body, "- %s：%s（%s，发起者 %s）\n", operation.Tool, summary, operation.Status, operation.Initiator)
	}
	body.WriteString("\n## 当时有效的处置\n\n")
	effective := effectiveRemediations(detail)
	if len(effective) == 0 {
		body.WriteString("- 无\n")
	}
	for _, item := range effective {
		fmt.Fprintf(&body, "- %s：%s（操作 %s）\n", item.Tool, item.Summary, item.OperationID)
	}
	if strings.TrimSpace(extra) != "" {
		body.WriteString("\n## 补充说明\n\n")
		body.WriteString(strings.TrimSpace(extra))
		body.WriteString("\n")
	}
	return body.String()
}

func effectiveRemediations(detail store.IncidentDetail) []store.EffectiveRemediation {
	result := make([]store.EffectiveRemediation, 0)
	for _, operation := range detail.Operations {
		if operation.Effectiveness != "effective" {
			continue
		}
		var params map[string]any
		_ = json.Unmarshal(operation.Params, &params)
		summary := ""
		if operation.ResultSummary != nil {
			summary = *operation.ResultSummary
		}
		result = append(result, store.EffectiveRemediation{
			OperationID:   operation.ID,
			Tool:          operation.Tool,
			Params:        params,
			Summary:       summary,
			Effectiveness: operation.Effectiveness,
		})
	}
	return result
}

func closedAt(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.Format(time.RFC3339)
}

func TruncatePromptBody(body string) string {
	runes := []rune(strings.TrimSpace(body))
	if len(runes) <= promptBodyRunes {
		return strings.TrimSpace(body)
	}
	return strings.TrimSpace(string(runes[:promptBodyRunes])) + "\n\n[已截断]"
}
