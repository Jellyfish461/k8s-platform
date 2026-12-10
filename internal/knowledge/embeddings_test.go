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
