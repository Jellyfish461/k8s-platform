package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/store"
)

type fakeEmbedder struct {
	mu       sync.Mutex
	requests []string
	err      error
}

func (f *fakeEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, text)
	if f.err != nil {
		return nil, f.err
	}
	return make([]float32, 1024), nil
}

func (f *fakeEmbedder) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeEmbedder) setEmbeddingError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeRepository) ListKnowledgeEntries(_ context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := make([]store.KnowledgeEntry, 0)
	for _, entry := range f.knowledge {
		if filter.Type != "" && entry.Type != filter.Type {
			continue
		}
		if filter.Query != "" && !strings.Contains(strings.ToLower(entry.Title+" "+entry.Summary+" "+entry.Body), strings.ToLower(filter.Query)) {
			continue
		}
		items = append(items, entry)
	}
	return store.KnowledgePage{Items: items, Total: len(items), Page: filter.Page, PageSize: filter.PageSize}, nil
}

func (f *fakeRepository) GetKnowledgeEntry(_ context.Context, id string) (store.KnowledgeEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, found := f.knowledge[id]
	if !found {
		return store.KnowledgeEntry{}, store.ErrNotFound
	}
	return entry, nil
}

func (f *fakeRepository) CreateKnowledgeEntry(_ context.Context, input store.KnowledgeInput) (store.KnowledgeEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry := store.KnowledgeEntry{
		ID: "kb-created", Type: input.Type, Title: input.Title, Summary: input.Summary,
		Body: input.Body, Tags: input.Tags, MiddlewareType: input.MiddlewareType,
		IncidentRef: input.IncidentRef, Status: input.Status, EmbeddingStatus: "pending",
		ReferencedByRules: []string{}, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if input.CreatedBy == "admin-1" {
		entry.CreatedBy = &store.UserSummary{ID: input.CreatedBy, Email: "admin@example.invalid", DisplayName: "Admin", Role: auth.RoleAdmin}
	}
	f.knowledge[entry.ID] = entry
	return entry, nil
}

func (f *fakeRepository) UpdateKnowledgeEntry(_ context.Context, id string, input store.KnowledgeInput) (store.KnowledgeEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, found := f.knowledge[id]
	if !found {
		return store.KnowledgeEntry{}, store.ErrNotFound
	}
	entry.Type, entry.Title, entry.Summary, entry.Body = input.Type, input.Title, input.Summary, input.Body
	entry.Tags, entry.Status = input.Tags, input.Status
	entry.EmbeddingStatus, entry.EmbeddingError = "pending", ""
	f.knowledge[id] = entry
	return entry, nil
}

func (f *fakeRepository) DeleteKnowledgeEntry(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, found := f.knowledge[id]
	if !found {
		return store.ErrNotFound
	}
	if len(entry.ReferencedByRules) > 0 {
		return store.ErrConflict
	}
	delete(f.knowledge, id)
	return nil
}

func (f *fakeRepository) SearchKnowledge(_ context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error) {
	page, err := f.ListKnowledgeEntries(context.Background(), filter)
	if err != nil {
		return store.KnowledgePage{}, err
	}
	if len(filter.Embedding) == 0 && filter.Query == "语义" {
		page.Warning = "语义检索暂不可用，已降级为仅关键词检索"
	}
	return page, nil
}

func (f *fakeRepository) SetKnowledgeEmbedding(_ context.Context, id string, expectedUpdatedAt time.Time, embedding []float32, errorMessage string) (store.KnowledgeEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, found := f.knowledge[id]
	if !found {
		return store.KnowledgeEntry{}, store.ErrNotFound
	}
	if !entry.UpdatedAt.Equal(expectedUpdatedAt) {
		return store.KnowledgeEntry{}, store.ErrConflict
	}
	if errorMessage != "" {
		entry.EmbeddingStatus, entry.EmbeddingError = "failed", errorMessage
	} else {
		entry.EmbeddingStatus, entry.EmbeddingError = "ready", ""
	}
	_ = embedding
	f.knowledge[id] = entry
	return entry, nil
}

func (f *fakeRepository) ListKnowledgeEntriesByIDs(_ context.Context, ids []string) ([]store.KnowledgeEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]store.KnowledgeEntry, 0)
	for _, id := range ids {
		if entry, found := f.knowledge[id]; found && entry.Status == "published" {
			result = append(result, entry)
		}
	}
	return result, nil
}

func newKnowledgeServer(t *testing.T, embedder knowledge.Embedder) (*gin.Engine, *fakeRepository, *fakeEmbedder) {
	t.Helper()
	_, repo, signer, _, _ := newTestServer(t, time.Hour)
	repo.knowledge = map[string]store.KnowledgeEntry{
		"SOP-CrashLoop": {
			ID: "SOP-CrashLoop", Type: "sop", Title: "Pod CrashLoopBackOff 排查 SOP",
			Summary: "排查容器反复重启", Body: "查看退出码和最近变更", Tags: []string{"Pod"},
			Status: "published", EmbeddingStatus: "ready", ReferencedByRules: []string{"app-crashloop"},
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		},
	}
	service := knowledge.NewService(repo, embedder, time.Second)
	router := NewServer(repo, signer, Options{Knowledge: service})
	return router, repo, embedder.(*fakeEmbedder)
}

func TestKnowledgeAPICRUDAndRuleMetadata(t *testing.T) {
	embedder := &fakeEmbedder{}
	router, _, _ := newKnowledgeServer(t, embedder)
	token := loginToken(t, router, "admin@example.invalid", "correct-password")

	created := performRequest(router, http.MethodPost, "/api/v1/knowledge", token, `{"type":"sop","title":"Kafka 消费延迟","summary":"排查积压","body":"先看热点分区","tags":["Kafka"],"middleware_type":"kafka","status":"published"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", created.Code, created.Body.String())
	}
	var entry store.KnowledgeEntry
	if err := json.Unmarshal(created.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode created entry: %v", err)
	}
	if entry.EmbeddingStatus != "pending" || entry.CreatedBy == nil || entry.CreatedBy.Role != auth.RoleAdmin {
		t.Fatalf("unexpected created entry: %+v", entry)
	}
	createdID := entry.ID

	updated := performRequest(router, http.MethodPut, "/api/v1/knowledge/"+entry.ID, token, `{"type":"sop","title":"Kafka 消费延迟 SOP","summary":"排查积压","body":"先看热点分区，再看消费者吞吐","tags":["Kafka"],"middleware_type":"kafka","status":"published"}`)
	if updated.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", updated.Code, updated.Body.String())
	}
	if err := json.Unmarshal(updated.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode updated entry: %v", err)
	}
	if entry.Title != "Kafka 消费延迟 SOP" || entry.EmbeddingStatus != "pending" {
		t.Fatalf("unexpected updated entry: %+v", entry)
	}
	updateRequests := time.Now().Add(time.Second)
	for time.Now().Before(updateRequests) && embedder.requestCount() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if embedder.requestCount() != 2 {
		t.Fatalf("embedding requests = %d, want 2", embedder.requestCount())
	}
	ready := waitForEmbedding(t, router, token, createdID)
	if ready.EmbeddingStatus != "ready" || embedder.requestCount() != 2 {
		t.Fatalf("async embedding status = %+v, requests = %d", ready.EmbeddingStatus, embedder.requestCount())
	}

	referenced := performRequest(router, http.MethodGet, "/api/v1/knowledge/SOP-CrashLoop", token, "")
	if referenced.Code != http.StatusOK {
		t.Fatalf("get status = %d", referenced.Code)
	}
	if err := json.Unmarshal(referenced.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode referenced entry: %v", err)
	}
	if len(entry.ReferencedByRules) != 1 || entry.ReferencedByRules[0] != "app-crashloop" {
		t.Fatalf("referenced rules = %+v", entry.ReferencedByRules)
	}

	forbidden := performRequest(router, http.MethodDelete, "/api/v1/knowledge/SOP-CrashLoop", token, "")
	if forbidden.Code != http.StatusConflict {
		t.Fatalf("referenced delete status = %d, want 409", forbidden.Code)
	}
	deleted := performRequest(router, http.MethodDelete, "/api/v1/knowledge/"+createdID, token, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", deleted.Code)
	}

	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	createViewer := performRequest(router, http.MethodPost, "/api/v1/knowledge", viewer, `{"type":"sop","title":"x","body":"y","tags":[],"status":"draft"}`)
	if createViewer.Code != http.StatusForbidden {
		t.Fatalf("viewer create status = %d, want 403", createViewer.Code)
	}
}

func TestKnowledgeHybridSearchAndEmbeddingDegradation(t *testing.T) {
	embedder := &fakeEmbedder{}
	router, _, _ := newKnowledgeServer(t, embedder)
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")

	response := performRequest(router, http.MethodPost, "/api/v1/knowledge/search", token, `{"q":"退出码","type":"sop"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("hybrid search status = %d, body = %s", response.Code, response.Body.String())
	}
	var page store.KnowledgePage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode hybrid search: %v", err)
	}
	if page.Warning != "" || len(page.Items) != 1 || page.Items[0].ID != "SOP-CrashLoop" {
		t.Fatalf("unexpected hybrid search: %+v", page)
	}
	if embedder.requestCount() != 1 {
		t.Fatalf("hybrid embedding requests = %d", embedder.requestCount())
	}

	embedder.setEmbeddingError(errors.New("endpoint unavailable"))
	degraded := performRequest(router, http.MethodPost, "/api/v1/knowledge/search", token, `{"q":"语义"}`)
	if degraded.Code != http.StatusOK {
		t.Fatalf("degraded search status = %d", degraded.Code)
	}
	var degradedPage store.KnowledgePage
	if err := json.Unmarshal(degraded.Body.Bytes(), &degradedPage); err != nil {
		t.Fatalf("decode degraded search: %v", err)
	}
	if degradedPage.Warning != "语义检索暂不可用，已降级为仅关键词检索" {
		t.Fatalf("missing degradation warning: %+v", degradedPage)
	}
}

func TestKnowledgeCaseDraftFromClosedIncident(t *testing.T) {
	embedder := &fakeEmbedder{}
	router, repo, _ := newKnowledgeServer(t, embedder)
	closedAt := time.Now()
	closed := store.Incident{
		ID: "inc-test-1", Title: "Checkout API 崩溃", Status: "closed", Severity: "critical",
		OpenedAt: closedAt.Add(-time.Hour), LastSignalAt: closedAt.Add(-time.Minute),
		ClosedAt: &closedAt, Resolution: "回滚了错误配置",
	}
	repo.incidents = append(repo.incidents, closed)
	repo.signals["inc-test-1"] = []store.Signal{{
		ID: "sig-test-1", IncidentID: "inc-test-1", Kind: "alert", Name: "KubePodCrashLooping",
		Message: "Pod 反复重启", Severity: "critical", Status: "resolved", Count: 12,
	}}
	repo.diagnoses["inc-test-1"] = []store.Diagnosis{{
		ID: "diag-test-1", IncidentID: "inc-test-1", Source: "rules",
		Summary: "容器持续崩溃重启", KBRefs: []string{"SOP-CrashLoop"},
		RootCauses: []store.RootCauseCandidate{}, Steps: []store.DiagnosisStep{}, Remediation: []store.Remediation{},
	}}
	now := time.Now()
	closed.ClosedAt = &now
	repo.incidents[0] = closed
	token := loginToken(t, router, "approver@example.invalid", "approver-password")

	response := performRequest(router, http.MethodPost, "/api/v1/incidents/inc-test-1/case-draft", token, `{"title":"崩溃复盘"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("case draft status = %d, body = %s", response.Code, response.Body.String())
	}
	var entry store.KnowledgeEntry
	if err := json.Unmarshal(response.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode case draft: %v", err)
	}
	if entry.Type != "case" || entry.Status != "draft" || entry.IncidentRef != "inc-test-1" ||
		!strings.Contains(entry.Body, "## 信号") || !strings.Contains(entry.Body, "inc-test-1") {
		t.Fatalf("unexpected case draft: %+v", entry)
	}
}

func waitForEmbedding(t *testing.T, router *gin.Engine, token, id string) store.KnowledgeEntry {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		response := performRequest(router, http.MethodGet, "/api/v1/knowledge/"+id, token, "")
		if response.Code == http.StatusOK {
			var entry store.KnowledgeEntry
			if err := json.Unmarshal(response.Body.Bytes(), &entry); err == nil && entry.EmbeddingStatus == "ready" {
				return entry
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("embedding did not become ready")
	return store.KnowledgeEntry{}
}
