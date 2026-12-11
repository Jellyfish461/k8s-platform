package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func newPostgres(t *testing.T) (*Postgres, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	t.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "pgvector/pgvector:pg16",
			ExposedPorts: []string{"5432/tcp"},
			Env: map[string]string{
				"POSTGRES_USER":     "postgres",
				"POSTGRES_PASSWORD": "postgres",
				"POSTGRES_DB":       "k8s_platform_test",
			},
			WaitingFor: wait.ForListeningPort("5432/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Skipf("testcontainers pgvector unavailable: %v", err)
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = container.Terminate(shutdownCtx)
	})
	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("get pgvector host: %v", err)
	}
	port, err := container.MappedPort(ctx, "5432/tcp")
	if err != nil {
		t.Fatalf("get pgvector port: %v", err)
	}
	repository, err := Open(context.Background(), "postgres://postgres:postgres@"+host+":"+port.Port()+"/k8s_platform_test?sslmode=disable")
	if err != nil {
		t.Fatalf("open pgvector store: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	return repository, "postgres://postgres:postgres@" + host + ":" + port.Port() + "/k8s_platform_test?sslmode=disable"
}

func TestKnowledgeStoreMigrationHybridAndSeedIdempotence(t *testing.T) {
	repository, dsn := newPostgres(t)
	ctx := context.Background()

	page, err := repository.ListKnowledgeEntries(ctx, KnowledgeFilter{Role: "system", Page: 1, PageSize: 100})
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
		Query: "退出码", Role: "system", Status: "published",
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
		Query: "退出码", Role: "system", Status: "published", Page: 1, PageSize: 100,
	})
	if err != nil {
		t.Fatalf("keyword search: %v", err)
	}
	if len(keywordOnly.Items) == 0 {
		t.Fatal("keyword-only search returned no items")
	}
	chinese, err := repository.ListKnowledgeEntries(ctx, KnowledgeFilter{
		Query: "消费延迟", Role: "system", Page: 1, PageSize: 100,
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
	seeded, err := repository.ListKnowledgeEntries(ctx, KnowledgeFilter{Role: "system", Page: 1, PageSize: 100})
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
