package knowledge

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

type fakeDrafter struct {
	body string
}

func (f fakeDrafter) Draft(context.Context, store.IncidentDetail) (string, error) {
	return f.body, nil
}

func TestValidCaseDraftRequiresFiveSections(t *testing.T) {
	valid := "## 症状\n\n连接失败。\n\n## 根因\n\n未确认。\n\n## 证据\n\nconnection refused\n\n## 有效处置\n\n恢复实例。\n\n## 预防\n\n增加探活。"
	if !validCaseDraft(valid) {
		t.Fatal("expected complete draft to be valid")
	}
	if validCaseDraft("## 症状\n\n只有一段") {
		t.Fatal("draft missing four sections must be rejected")
	}
}

func TestCreateCaseDraftFallsBackAndKeepsStructuredKeys(t *testing.T) {
	repository := teststore.Repository(t)
	service := NewService(repository, nil, time.Second).WithDrafter(fakeDrafter{body: "## 症状\n\n不完整"})
	incident, _, err := repository.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "case-draft-keys",
		Name:        "RedisConnectionRefused",
		Message:     "redis connection refused",
		Severity:    "critical",
		Status:      "firing",
		Labels:      map[string]string{"middleware_type": "redis"},
	}, "case-draft-keys", nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	if _, err := repository.CloseIncident(context.Background(), incident.ID, "恢复 Redis 实例"); err != nil {
		t.Fatalf("close incident: %v", err)
	}
	detail, err := repository.GetIncident(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("get incident: %v", err)
	}
	entry, err := service.CreateCaseDraft(context.Background(), detail, store.KnowledgeInput{})
	if err != nil {
		t.Fatalf("create case draft: %v", err)
	}
	if !strings.Contains(entry.Body, "## 信号") || !strings.Contains(entry.Body, "## 诊断") || !strings.Contains(entry.Body, "## 处置") {
		t.Fatalf("invalid draft was not replaced by template: %s", entry.Body)
	}
	if entry.MiddlewareType != "redis" {
		t.Fatalf("middleware type = %q, want redis", entry.MiddlewareType)
	}
	if len(entry.AlertNames) != 1 || entry.AlertNames[0] != "redisconnectionrefused" {
		t.Fatalf("alert names = %+v", entry.AlertNames)
	}
	if len(entry.RootCauseTags) == 0 {
		t.Fatal("root cause tags were not derived")
	}
}

func TestIndexClosedIncidentCorpusIsIdempotentAndChunked(t *testing.T) {
	repository := teststore.Repository(t)
	service := NewService(repository, nil, time.Second).WithIncidentReader(repository)
	incident, _, err := repository.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "corpus-retry",
		Name:        "MySQLConnectionRefused",
		Message:     "mysql connection refused",
		Severity:    "warning",
		Status:      "firing",
		Labels:      map[string]string{"middleware_type": "mysql"},
	}, "corpus-retry", nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	if _, err := repository.CloseIncident(context.Background(), incident.ID, "恢复 MySQL 实例"); err != nil {
		t.Fatalf("close incident: %v", err)
	}
	indexed, err := service.IndexMissingClosedIncidentCorpora(context.Background(), 10)
	if err != nil {
		t.Fatalf("index missing corpora: %v", err)
	}
	if indexed != 1 {
		t.Fatalf("indexed = %d, want 1", indexed)
	}
	entry, err := service.Get(context.Background(), "kb-corpus-"+incident.ID)
	if err != nil {
		t.Fatalf("get corpus: %v", err)
	}
	if entry.Status != StatusPublished || len(entry.Chunks) < 3 {
		t.Fatalf("unexpected corpus entry: %+v", entry)
	}
	for _, chunk := range entry.Chunks {
		if chunk.EmbeddingStatus != "failed" {
			t.Fatalf("chunk %s embedding status = %s, want failed", chunk.ID, chunk.EmbeddingStatus)
		}
	}
	indexed, err = service.IndexMissingClosedIncidentCorpora(context.Background(), 10)
	if err != nil {
		t.Fatalf("reindex missing corpora: %v", err)
	}
	if indexed != 0 {
		t.Fatalf("reindexed = %d, want 0", indexed)
	}
}
