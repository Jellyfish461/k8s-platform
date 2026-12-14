package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/testsupport"
)

func newPostgres(t *testing.T) (*Postgres, string) {
	t.Helper()
	dsn := testsupport.Postgres(t)
	repository, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open isolated pgvector store: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	return repository, dsn
}

func TestKnowledgeDraftVisibilityIsDecidedByRole(t *testing.T) {
	repository, _ := newPostgres(t)
	ctx := context.Background()
	ownerID := "00000000-0000-0000-0000-0000000000a1"
	otherViewerID := "00000000-0000-0000-0000-0000000000a2"
	created, err := repository.CreateKnowledgeEntry(ctx, KnowledgeInput{
		Type: "case", Title: "draft visibility", Body: "draft body",
		Status: "draft", CreatedBy: ownerID,
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	for _, tt := range []struct {
		name string
		role auth.Role
		user string
		want bool
	}{
		{name: "admin", role: auth.RoleAdmin, want: true},
		{name: "approver", role: auth.RoleApprover, want: true},
		{name: "owner viewer", role: auth.RoleViewer, user: ownerID, want: true},
		{name: "other viewer", role: auth.RoleViewer, user: otherViewerID, want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			page, err := repository.ListKnowledgeEntries(ctx, KnowledgeFilter{
				Role: string(tt.role), UserID: tt.user, Page: 1, PageSize: 100,
			})
			if err != nil {
				t.Fatalf("list drafts: %v", err)
			}
			if containsKnowledge(page, created.ID) != tt.want {
				t.Fatalf("list visibility = %v, want %v", containsKnowledge(page, created.ID), tt.want)
			}
			searched, err := repository.SearchKnowledge(ctx, KnowledgeFilter{
				Role: string(tt.role), UserID: tt.user, Query: "draft visibility", Page: 1, PageSize: 100,
			})
			if err != nil {
				t.Fatalf("search drafts: %v", err)
			}
			if containsKnowledge(searched, created.ID) != tt.want {
				t.Fatalf("search visibility = %v, want %v", containsKnowledge(searched, created.ID), tt.want)
			}
		})
	}
}

func containsKnowledge(page KnowledgePage, id string) bool {
	for _, entry := range page.Items {
		if entry.ID == id {
			return true
		}
	}
	return false
}

func TestKnowledgeStoreMigrationHybridAndSeedIdempotence(t *testing.T) {
	repository, dsn := newPostgres(t)
	ctx := context.Background()

	page, err := repository.ListKnowledgeEntries(ctx, KnowledgeFilter{Role: string(auth.RoleSystem), Page: 1, PageSize: 100})
	if err != nil {
		t.Fatalf("list seeded entries: %v", err)
	}
	if page.Total != 5 || len(page.Items) != 5 {
		t.Fatalf("seeded entries = %d/%d, want 5", len(page.Items), page.Total)
	}

	kafka := KnowledgeInput{
		Type: "sop", Title: "Kafka 排查", Body: "这是一个完全不同的主题",
		Tags: []string{"Kafka"}, Status: "published",
	}
	created, err := repository.CreateKnowledgeEntry(ctx, kafka)
	if err != nil {
		t.Fatalf("create semantic-only entry: %v", err)
	}
	semanticVector := make([]float32, 1024)
	semanticVector[0] = 1
	if _, err := repository.SetKnowledgeEmbedding(ctx, created.ID, created.UpdatedAt, semanticVector, ""); err != nil {
		t.Fatalf("set semantic embedding: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	updated, err := repository.UpdateKnowledgeEntry(ctx, created.ID, KnowledgeInput{
		Type: "sop", Title: "Kafka 排查（修订）", Body: "修订后的正文",
		Tags: []string{"Kafka"}, Status: "published",
	})
	if err != nil {
		t.Fatalf("update entry for stale embedding test: %v", err)
	}
	if _, err := repository.SetKnowledgeEmbedding(ctx, created.ID, created.UpdatedAt, semanticVector, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale embedding error = %v, want ErrConflict", err)
	}
	if _, err := repository.SetKnowledgeEmbedding(ctx, created.ID, updated.UpdatedAt, semanticVector, ""); err != nil {
		t.Fatalf("set current embedding: %v", err)
	}

	keyword := KnowledgeInput{
		Type: "sop", Title: "退出码检查", Body: "先查看容器退出码",
		Tags: []string{"Pod"}, Status: "published",
	}
	if _, err := repository.CreateKnowledgeEntry(ctx, keyword); err != nil {
		t.Fatalf("create keyword entry: %v", err)
	}

	queryVector := make([]float32, 1024)
	queryVector[0] = 1
	hybrid, err := repository.SearchKnowledge(ctx, KnowledgeFilter{
		Query: "退出码", Role: string(auth.RoleSystem), Status: "published",
		Embedding: queryVector, Page: 1, PageSize: 100,
	})
	if err != nil {
		t.Fatalf("hybrid search: %v", err)
	}
	found := map[string]bool{}
	for _, entry := range hybrid.Items {
		found[entry.ID] = true
	}
	if !found[created.ID] {
		t.Fatalf("semantic hit missing from hybrid result: %+v", hybrid.Items)
	}
	keywordOnly, err := repository.SearchKnowledge(ctx, KnowledgeFilter{
		Query: "退出码", Role: string(auth.RoleSystem), Status: "published", Page: 1, PageSize: 100,
	})
	if err != nil {
		t.Fatalf("keyword search: %v", err)
	}
	if len(keywordOnly.Items) == 0 {
		t.Fatal("keyword-only search returned no items")
	}
	chinese, err := repository.ListKnowledgeEntries(ctx, KnowledgeFilter{
		Query: "消费延迟", Role: string(auth.RoleSystem), Page: 1, PageSize: 100,
	})
	if err != nil {
		t.Fatalf("Chinese search: %v", err)
	}
	if chinese.Total == 0 {
		t.Fatal("Chinese-friendly generated search text did not match")
	}

	existing, err := repository.GetKnowledgeEntry(ctx, "SOP-CrashLoop")
	if err != nil {
		t.Fatalf("get seeded entry: %v", err)
	}
	existing.Title = "用户修改过的 CrashLoop SOP"
	existing.Summary = "用户编辑保留"
	existing.Body = "用户正文保留"
	if _, err := repository.UpdateKnowledgeEntry(ctx, existing.ID, KnowledgeInput{
		Type: existing.Type, Title: existing.Title, Summary: existing.Summary, Body: existing.Body,
		Tags: existing.Tags, MiddlewareType: existing.MiddlewareType, IncidentRef: existing.IncidentRef,
		Status: existing.Status,
	}); err != nil {
		t.Fatalf("simulate user edit: %v", err)
	}

	reopened, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("reopen store to rerun idempotent migrations: %v", err)
	}
	_ = reopened.Close()
	seeded, err := repository.ListKnowledgeEntries(ctx, KnowledgeFilter{Role: string(auth.RoleSystem), Page: 1, PageSize: 100})
	if err != nil {
		t.Fatalf("list entries after reopen migration: %v", err)
	}
	for _, entry := range seeded.Items {
		if entry.ID == "SOP-CrashLoop" {
			if entry.Title != existing.Title || entry.Body != existing.Body {
				t.Fatalf("seed overwrote user edit: %+v", entry)
			}
			return
		}
	}
	t.Fatalf("seeded entry missing: %+v", seeded.Items)
}

func TestKnowledgeStructuredKeysMatchExactly(t *testing.T) {
	repository, _ := newPostgres(t)
	ctx := context.Background()
	exact, err := repository.CreateKnowledgeEntry(ctx, KnowledgeInput{
		Type: "sop", Title: "Redis exact alert SOP", Body: "exact body",
		Tags: []string{}, AlertNames: []string{"RedisConnectionRefused"},
		RootCauseTags: []string{"connection-refused"}, Status: "published",
	})
	if err != nil {
		t.Fatalf("create exact entry: %v", err)
	}
	prefix, err := repository.CreateKnowledgeEntry(ctx, KnowledgeInput{
		Type: "sop", Title: "Redis prefix alert SOP", Body: "prefix body",
		Tags: []string{}, AlertNames: []string{"RedisConnectionRefusedTimeout"},
		RootCauseTags: []string{"connection-refused-timeout"}, Status: "published",
	})
	if err != nil {
		t.Fatalf("create prefix entry: %v", err)
	}
	page, err := repository.SearchKnowledge(ctx, KnowledgeFilter{
		AlertNames:    []string{"RedisConnectionRefused"},
		RootCauseTags: []string{"connection-refused"},
		Keywords:      []string{"no-such-keyword"},
		Status:        "published",
		Page:          1,
		PageSize:      50,
	})
	if err != nil {
		t.Fatalf("search exact structured keys: %v", err)
	}
	if !containsKnowledge(page, exact.ID) {
		t.Fatalf("exact structured entry missing: %+v", page.Items)
	}
	if containsKnowledge(page, prefix.ID) {
		t.Fatalf("prefix-only structured entry matched: %+v", page.Items)
	}
}
