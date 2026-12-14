package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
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

func newKnowledgeServer(t *testing.T, embedder knowledge.Embedder) (*gin.Engine, *store.Postgres, *fakeEmbedder, string) {
	t.Helper()
	_, repo, signer, _, _ := newTestServer(t, time.Hour)
	entry, err := repo.GetKnowledgeEntry(context.Background(), "SOP-CrashLoop")
	if err != nil {
		t.Fatalf("create knowledge entry: %v", err)
	}
	ruleRefs, err := json.Marshal([]string{entry.ID})
	if err != nil {
		t.Fatalf("marshal rule refs: %v", err)
	}
	_, err = repo.UpsertRules(context.Background(), []store.RuleRecord{{
		ID:          "app-crashloop",
		Name:        "Pod CrashLoopBackOff",
		Description: "Detect CrashLoopBackOff",
		Enabled:     true,
		Priority:    10,
		Match:       json.RawMessage(`{}`),
		Cause:       "container crash loop",
		Confidence:  0.9,
		Summary:     "容器反复重启",
		Steps:       json.RawMessage(`[]`),
		Remediation: json.RawMessage(`[]`),
		KBRefs:      ruleRefs,
		SourceFile:  "app-crashloop.yaml",
		YAML:        "id: app-crashloop",
	}})
	if err != nil {
		t.Fatalf("upsert rule: %v", err)
	}
	service := knowledge.NewService(repo, embedder, time.Second).WithIncidentReader(repo)
	router := NewServer(repo, signer, Options{Knowledge: service})
	return router, repo, embedder.(*fakeEmbedder), entry.ID
}

func TestKnowledgeAPICRUDAndRuleMetadata(t *testing.T) {
	embedder := &fakeEmbedder{}
	router, _, _, seededID := newKnowledgeServer(t, embedder)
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

	referenced := performRequest(router, http.MethodGet, "/api/v1/knowledge/"+seededID, token, "")
	if referenced.Code != http.StatusOK {
		t.Fatalf("get status = %d", referenced.Code)
	}
	if err := json.Unmarshal(referenced.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode referenced entry: %v", err)
	}
	if len(entry.ReferencedByRules) != 1 || entry.ReferencedByRules[0] != "app-crashloop" {
		t.Fatalf("referenced rules = %+v", entry.ReferencedByRules)
	}

	forbidden := performRequest(router, http.MethodDelete, "/api/v1/knowledge/"+seededID, token, "")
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
	router, _, _, seededID := newKnowledgeServer(t, embedder)
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")

	response := performRequest(router, http.MethodPost, "/api/v1/knowledge/search", token, `{"q":"退出码","type":"sop"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("hybrid search status = %d, body = %s", response.Code, response.Body.String())
	}
	var page store.KnowledgePage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode hybrid search: %v", err)
	}
	foundSeeded := false
	for _, item := range page.Items {
		foundSeeded = foundSeeded || item.ID == seededID
	}
	if page.Warning != "" || len(page.Items) == 0 || !foundSeeded {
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
	if degradedPage.Warning != "语义检索暂不可用，已降级为结构化与全文召回" {
		t.Fatalf("missing degradation warning: %+v", degradedPage)
	}
}

func TestKnowledgeCaseDraftFromClosedIncident(t *testing.T) {
	embedder := &fakeEmbedder{}
	router, repo, _, _ := newKnowledgeServer(t, embedder)
	incident := seedIncident(t, repo, "Checkout API 崩溃", "open", "critical")
	if _, err := repo.UpsertDiagnosis(context.Background(), store.Diagnosis{
		IncidentID: incident.ID,
		Source:     "rules",
		Summary:    "容器持续崩溃重启",
	}); err != nil {
		t.Fatalf("upsert diagnosis: %v", err)
	}
	if _, err := repo.CloseIncident(context.Background(), incident.ID, "回滚了错误配置"); err != nil {
		t.Fatalf("close incident: %v", err)
	}
	token := loginToken(t, router, "approver@example.invalid", "approver-password")

	response := performRequest(router, http.MethodPost, "/api/v1/incidents/"+incident.ID+"/case-draft", token, `{"title":"崩溃复盘"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("case draft status = %d, body = %s", response.Code, response.Body.String())
	}
	var entry store.KnowledgeEntry
	if err := json.Unmarshal(response.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode case draft: %v", err)
	}
	if entry.Type != "case" || entry.Status != "draft" || entry.IncidentRef != incident.ID ||
		!strings.Contains(entry.Body, "## 信号") || !strings.Contains(entry.Body, incident.ID) {
		t.Fatalf("unexpected case draft: %+v", entry)
	}
}

func TestIncidentCloseRecordsFeedbackAndIndexesCorpus(t *testing.T) {
	embedder := &fakeEmbedder{}
	router, repo, _, seededID := newKnowledgeServer(t, embedder)
	incident := seedIncident(t, repo, "Redis 连接被拒绝", "open", "critical")
	if err := repo.RecordIncidentKnowledgeRefs(context.Background(), incident.ID, []string{seededID}, "rule"); err != nil {
		t.Fatalf("record incident knowledge ref: %v", err)
	}
	if err := repo.RecordIncidentKnowledgeRefs(context.Background(), incident.ID, []string{seededID}, "agent_search"); err != nil {
		t.Fatalf("record agent knowledge ref: %v", err)
	}
	token := loginToken(t, router, "approver@example.invalid", "approver-password")
	body := `{"conclusion":"恢复 Redis 实例并验证连接","diagnosis_confirmed":true,"diagnosis_note":"根因证据充分","knowledge_useful":[{"entry_id":"` + seededID + `","source":"rule","useful":true}],"generate_case_draft":true}`
	response := performRequest(router, http.MethodPost, "/api/v1/incidents/"+incident.ID+"/close", token, body)
	if response.Code != http.StatusOK {
		t.Fatalf("close status = %d, body = %s", response.Code, response.Body.String())
	}

	detail, err := repo.GetIncident(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("get closed incident: %v", err)
	}
	if detail.Incident.DiagnosisConfirmed == nil || !*detail.Incident.DiagnosisConfirmed {
		t.Fatalf("diagnosis confirmation not recorded: %+v", detail.Incident)
	}
	if detail.Incident.DiagnosisFeedbackNote != "根因证据充分" {
		t.Fatalf("diagnosis note = %q", detail.Incident.DiagnosisFeedbackNote)
	}
	if len(detail.KnowledgeRefs) != 2 {
		t.Fatalf("knowledge feedback not recorded: %+v", detail.KnowledgeRefs)
	}
	for _, ref := range detail.KnowledgeRefs {
		switch ref.Source {
		case "rule":
			if ref.Useful == nil || !*ref.Useful {
				t.Fatalf("rule feedback not recorded: %+v", ref)
			}
		case "agent_search":
			if ref.Useful != nil {
				t.Fatalf("agent search feedback should stay unset: %+v", ref)
			}
		}
	}

	corpus, err := repo.GetKnowledgeEntry(context.Background(), "kb-corpus-"+incident.ID)
	if err != nil {
		t.Fatalf("get incident corpus: %v", err)
	}
	if corpus.Status != "published" || corpus.IncidentRef != incident.ID ||
		!strings.Contains(corpus.Body, "## 症状") || !slices.Contains(corpus.Tags, "故障语料") {
		t.Fatalf("unexpected incident corpus: %+v", corpus)
	}
	drafts, err := repo.ListKnowledgeEntries(context.Background(), store.KnowledgeFilter{
		IncidentRef: incident.ID,
		Status:      "draft",
		Role:        "admin",
		Page:        1,
		PageSize:    20,
	})
	if err != nil {
		t.Fatalf("list case drafts: %v", err)
	}
	if len(drafts.Items) != 1 || drafts.Items[0].Type != "case" {
		t.Fatalf("expected one structured case draft, got %+v", drafts.Items)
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
