package knowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

type fakeReranker struct {
	promote string
	err     error
}

func (f fakeReranker) Rerank(_ context.Context, _ string, documents []string) ([]float64, error) {
	if f.err != nil {
		return nil, f.err
	}
	scores := make([]float64, len(documents))
	for index, document := range documents {
		scores[index] = 0.1
		if f.promote != "" && strings.Contains(document, f.promote) {
			scores[index] = 0.99
		}
	}
	return scores, nil
}

func TestKnowledgeSearchReranksTopCandidatesAndFallsBack(t *testing.T) {
	repository := teststore.Repository(t)
	ctx := context.Background()
	service := NewService(repository, nil, time.Second)
	entries := make([]store.KnowledgeEntry, 0, 3)
	for _, title := range []string{"Pod 退出码排查", "Pod 重启排查", "Pod 镜像排查"} {
		entry, err := service.Create(ctx, store.KnowledgeInput{
			Type: "sop", Title: title, Summary: "Pod 排障", Body: title + " 检查退出码与事件",
			Tags: []string{"pod"}, Status: StatusPublished,
		})
		if err != nil {
			t.Fatalf("create %s: %v", title, err)
		}
		entries = append(entries, entry)
	}
	service.WithReranker(fakeReranker{promote: "镜像排查"})
	page, err := service.Search(ctx, store.KnowledgeFilter{
		Query: "Pod 退出码", Status: StatusPublished, Page: 1, PageSize: 2,
	})
	if err != nil {
		t.Fatalf("search with rerank: %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != entries[2].ID || page.Items[0].Score != 0.99 {
		t.Fatalf("rerank order = %+v, want promoted entry %s", page.Items, entries[2].ID)
	}
	if page.Warning != "" {
		t.Fatalf("unexpected rerank warning: %s", page.Warning)
	}

	service.WithReranker(fakeReranker{err: errors.New("unavailable")})
	degraded, err := service.Search(ctx, store.KnowledgeFilter{
		Query: "Pod 退出码", Status: StatusPublished, Page: 1, PageSize: 2,
	})
	if err != nil {
		t.Fatalf("search with fallback: %v", err)
	}
	if len(degraded.Items) != 2 || !strings.Contains(degraded.Warning, "重排服务暂不可用") {
		t.Fatalf("unexpected degraded search: %+v", degraded)
	}
}
