package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAIEmbedderRequestsCompatibleEndpoint(t *testing.T) {
	var path string
	var authorization string
	var payload embeddingRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		authorization = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		embedding := make([]float32, 1024)
		_ = json.NewEncoder(w).Encode(embeddingResponse{Data: []struct {
			Embedding []float32 `json:"embedding"`
		}{{Embedding: embedding}}})
	}))
	t.Cleanup(server.Close)

	embedding, err := NewOpenAIEmbedder(server.URL, "test-key", "test-model").Embed(context.Background(), "测试")
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if path != "/embeddings" || authorization != "Bearer test-key" {
		t.Fatalf("unexpected request path/auth: %s %s", path, authorization)
	}
	if payload.Model != "test-model" || len(payload.Input) != 1 || payload.Input[0] != "测试" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if len(embedding) != 1024 {
		t.Fatalf("embedding dimensions = %d, want 1024", len(embedding))
	}
}

func TestOpenAIRerankerRequestsCompatibleEndpoint(t *testing.T) {
	var path string
	var authorization string
	var payload rerankRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		authorization = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(`{"results":[{"index":1,"relevance_score":0.9},{"index":0,"relevance_score":0.2}]}`))
	}))
	t.Cleanup(server.Close)

	scores, err := NewOpenAIReranker(server.URL, "test-key", "BAAI/bge-reranker-v2-m3").Rerank(
		context.Background(),
		"查询",
		[]string{"文档一", "文档二"},
	)
	if err != nil {
		t.Fatalf("rerank: %v", err)
	}
	if path != "/rerank" || authorization != "Bearer test-key" {
		t.Fatalf("unexpected request path/auth: %s %s", path, authorization)
	}
	if payload.Model != "BAAI/bge-reranker-v2-m3" || payload.Query != "查询" ||
		len(payload.Documents) != 2 || payload.ReturnDocuments {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if len(scores) != 2 || scores[0] != 0.2 || scores[1] != 0.9 {
		t.Fatalf("unexpected scores: %+v", scores)
	}
}
