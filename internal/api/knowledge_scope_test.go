package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestKnowledgeSearchEnforcesClusterScopeOverHTTP(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	targetA, err := harness.repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "cluster-a", Kind: "cluster", KubeconfigPath: "/tmp/cluster-a",
		Profile: &store.ClusterProfile{Environment: "prod"},
	})
	if err != nil {
		t.Fatalf("create cluster a: %v", err)
	}
	targetB, err := harness.repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "cluster-b", Kind: "cluster", KubeconfigPath: "/tmp/cluster-b",
		Profile: &store.ClusterProfile{Environment: "staging"},
	})
	if err != nil {
		t.Fatalf("create cluster b: %v", err)
	}
	targetC, err := harness.repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "cluster-c", Kind: "cluster", KubeconfigPath: "/tmp/cluster-c",
		Profile: &store.ClusterProfile{Environment: "prod"},
	})
	if err != nil {
		t.Fatalf("create cluster c: %v", err)
	}
	token := loginToken(t, harness.router, "admin@example.invalid", "correct-password")

	create := func(title string, scope store.ScopeRef) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"type": "sop", "title": title, "summary": "scope test",
			"body": "检查 Redis 连接与内存。", "tags": []string{"redis"},
			"status": "published", "scope": scope,
		})
		if err != nil {
			t.Fatalf("marshal knowledge entry: %v", err)
		}
		response := performRequest(harness.router, http.MethodPost, "/api/v1/knowledge", token, string(body))
		if response.Code != http.StatusCreated {
			t.Fatalf("create knowledge %s status = %d, body = %s", title, response.Code, response.Body.String())
		}
	}
	create("Redis 集群 A 专属 SOP", store.ScopeRef{TargetID: targetA.ID})
	create("Redis 集群 A Prod SOP", store.ScopeRef{TargetID: targetA.ID, Environment: "prod"})
	create("Redis 全局 SOP", store.ScopeRef{})

	search := func(targetID string) []string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"q": "Redis", "target_id": targetID, "page_size": 20})
		if err != nil {
			t.Fatalf("marshal search: %v", err)
		}
		response := performRequest(harness.router, http.MethodPost, "/api/v1/knowledge/search", token, string(body))
		if response.Code != http.StatusOK {
			t.Fatalf("search status = %d, body = %s", response.Code, response.Body.String())
		}
		var page store.KnowledgePage
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode search page: %v", err)
		}
		titles := make([]string, 0, len(page.Items))
		for _, entry := range page.Items {
			titles = append(titles, entry.Title)
		}
		return titles
	}

	titlesA := search(targetA.ID)
	if !containsTitle(titlesA, "Redis 集群 A 专属 SOP") || !containsTitle(titlesA, "Redis 全局 SOP") {
		t.Fatalf("cluster A search = %v", titlesA)
	}
	if !containsTitle(titlesA, "Redis 集群 A Prod SOP") {
		t.Fatalf("cluster A missing combined-scope knowledge: %v", titlesA)
	}
	titlesB := search(targetB.ID)
	if containsTitle(titlesB, "Redis 集群 A 专属 SOP") {
		t.Fatalf("cluster B leaked cluster A knowledge: %v", titlesB)
	}
	if !containsTitle(titlesB, "Redis 全局 SOP") {
		t.Fatalf("cluster B missing global knowledge: %v", titlesB)
	}
	titlesC := search(targetC.ID)
	if containsTitle(titlesC, "Redis 集群 A Prod SOP") {
		t.Fatalf("same environment leaked another cluster's knowledge: %v", titlesC)
	}

	list := performRequest(
		harness.router,
		http.MethodGet,
		"/api/v1/knowledge?target_id="+targetA.ID+"&page_size=20",
		token,
		"",
	)
	if list.Code != http.StatusOK {
		t.Fatalf("list knowledge status = %d, body = %s", list.Code, list.Body.String())
	}
	var page store.KnowledgePage
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode knowledge list: %v", err)
	}
	titles := make([]string, 0, len(page.Items))
	for _, entry := range page.Items {
		titles = append(titles, entry.Title)
	}
	if !containsTitle(titles, "Redis 集群 A Prod SOP") {
		t.Fatalf("cluster A list missing combined-scope knowledge: %v", titles)
	}
}

func containsTitle(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
