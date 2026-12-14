package knowledge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

type goldenSet struct {
	Entries []goldenEntry `json:"entries"`
	Cases   []goldenCase  `json:"cases"`
}

type goldenEntry struct {
	Key            string   `json:"key"`
	Type           string   `json:"type"`
	Title          string   `json:"title"`
	Summary        string   `json:"summary"`
	Body           string   `json:"body"`
	Tags           []string `json:"tags"`
	MiddlewareType string   `json:"middleware_type"`
}

type goldenCase struct {
	ID          string         `json:"id"`
	Description string         `json:"description"`
	Signals     []goldenSignal `json:"signals"`
	Expected    string         `json:"expected"`
}

type goldenSignal struct {
	Kind    string            `json:"kind"`
	Name    string            `json:"name"`
	Message string            `json:"message"`
	Labels  map[string]string `json:"labels"`
}

func TestKnowledgeGoldenBaseline(t *testing.T) {
	fixture := loadGoldenSet(t)
	if len(fixture.Cases) < 30 {
		t.Fatalf("golden set has %d cases, want at least 30", len(fixture.Cases))
	}
	repository := teststore.Repository(t)
	ctx := context.Background()
	service := NewService(repository, nil, time.Second)
	rerankConfigured := false
	rerankBaseURL := strings.TrimSpace(os.Getenv("RERANK_BASE_URL"))
	if rerankBaseURL == "" {
		rerankBaseURL = strings.TrimSpace(os.Getenv("EMBEDDING_BASE_URL"))
	}
	rerankModel := strings.TrimSpace(os.Getenv("RERANK_MODEL"))
	if rerankModel == "" {
		rerankModel = "BAAI/bge-reranker-v2-m3"
	}
	if rerankBaseURL != "" {
		rerankAPIKey := strings.TrimSpace(os.Getenv("RERANK_API_KEY"))
		if rerankAPIKey == "" {
			rerankAPIKey = strings.TrimSpace(os.Getenv("EMBEDDING_API_KEY"))
		}
		reranker := NewOpenAIReranker(rerankBaseURL, rerankAPIKey, rerankModel)
		if rawTimeout := strings.TrimSpace(os.Getenv("RERANK_TIMEOUT")); rawTimeout != "" {
			rerankAwait, err := time.ParseDuration(rawTimeout)
			if err != nil || rerankAwait <= 0 {
				t.Fatalf("invalid RERANK_TIMEOUT %q", rawTimeout)
			}
			reranker.client.Timeout = rerankAwait
			service.rerankAwait = rerankAwait
		}
		service.WithReranker(reranker)
		rerankConfigured = true
	}
	t.Logf("knowledge golden rerank: enabled=%v model=%s", rerankConfigured, rerankModel)
	ids := make(map[string]string, len(fixture.Entries))
	for _, entry := range fixture.Entries {
		created, err := service.Create(ctx, store.KnowledgeInput{
			Type:           entry.Type,
			Title:          entry.Title,
			Summary:        entry.Summary,
			Body:           entry.Body,
			Tags:           entry.Tags,
			MiddlewareType: entry.MiddlewareType,
			Status:         StatusPublished,
		})
		if err != nil {
			t.Fatalf("create golden entry %s: %v", entry.Key, err)
		}
		ids[entry.Key] = created.ID
	}
	overview, err := repository.ListKnowledgeEntries(ctx, store.KnowledgeFilter{
		Status:   StatusPublished,
		Page:     1,
		PageSize: 1,
	})
	if err != nil {
		t.Fatalf("count golden corpus: %v", err)
	}
	missRank := overview.Total + 1

	ranks := make([]int, 0, len(fixture.Cases))
	misses := 0
	for _, goldenCase := range fixture.Cases {
		expectedID, ok := ids[goldenCase.Expected]
		if !ok {
			t.Fatalf("case %s references unknown entry %s", goldenCase.ID, goldenCase.Expected)
		}
		signals := make([]store.Signal, 0, len(goldenCase.Signals))
		for _, signal := range goldenCase.Signals {
			signals = append(signals, store.Signal{
				Kind:    signal.Kind,
				Name:    signal.Name,
				Message: signal.Message,
				Labels:  signal.Labels,
			})
		}
		alerts, keywords, rootCauseTags, middlewareType := QueryFromSignals(signals)
		page, err := service.Search(ctx, store.KnowledgeFilter{
			Query:               goldenQuery(goldenCase),
			AlertNames:          alerts,
			Keywords:            keywords,
			RootCauseTags:       rootCauseTags,
			QueryMiddlewareType: middlewareType,
			Status:              StatusPublished,
			Page:                1,
			PageSize:            200,
		})
		if err != nil {
			t.Fatalf("search golden case %s: %v", goldenCase.ID, err)
		}
		if rerankConfigured && strings.Contains(page.Warning, "重排") {
			t.Fatalf("rerank failed for golden case %s: %s", goldenCase.ID, page.Warning)
		}
		rank := 0
		for index, entry := range page.Items {
			if entry.ID == expectedID {
				rank = index + 1
				break
			}
		}
		if rank == 0 {
			rank = missRank
			misses++
			t.Logf("golden miss: case=%s expected=%s query=%q", goldenCase.ID, goldenCase.Expected, goldenQuery(goldenCase))
		}
		ranks = append(ranks, rank)
	}

	recall := func(k int) float64 {
		hits := 0
		for _, rank := range ranks {
			if rank <= k {
				hits++
			}
		}
		return float64(hits) / float64(len(ranks))
	}
	meanRank := 0.0
	reciprocal := 0.0
	for _, rank := range ranks {
		meanRank += float64(rank)
		if rank < missRank {
			reciprocal += 1 / float64(rank)
		}
	}
	meanRank /= float64(len(ranks))
	reciprocal /= float64(len(ranks))
	t.Logf(
		"knowledge golden baseline: cases=%d corpus=%d misses=%d recall@1=%.3f recall@3=%.3f recall@5=%.3f mrr=%.3f mean_first_rank=%.2f",
		len(ranks), overview.Total, misses, recall(1), recall(3), recall(5), reciprocal, meanRank,
	)
}

func loadGoldenSet(t *testing.T) goldenSet {
	t.Helper()
	path := filepath.Join("testdata", "golden", "knowledge_golden_set.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden set: %v", err)
	}
	var fixture goldenSet
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode golden set: %v", err)
	}
	return fixture
}

func goldenQuery(goldenCase goldenCase) string {
	parts := []string{goldenCase.Description}
	for _, signal := range goldenCase.Signals {
		parts = append(parts, signal.Kind, signal.Name, signal.Message)
		keys := make([]string, 0, len(signal.Labels))
		for key := range signal.Labels {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			parts = append(parts, key, signal.Labels[key])
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}
