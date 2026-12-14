package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s-platform/internal/store"
)

func TestOpenAIDraftGeneratorCreatesStructuredCase(t *testing.T) {
	var received chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer draft-key" {
			t.Fatalf("unexpected authorization: %s", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]string{
					"role":    "assistant",
					"content": "## 症状\n\n连接被拒绝。\n\n## 根因\n\n实例未监听。\n\n## 证据\n\nconnection refused\n\n## 有效处置\n\n恢复实例。\n\n## 预防\n\n增加端口探活。",
				},
			}},
		})
	}))
	defer server.Close()

	generator := NewOpenAIDraftGenerator(server.URL, "draft-key", "draft-model")
	draft, err := generator.Draft(context.Background(), store.IncidentDetail{
		Incident: store.Incident{ID: "inc-1", Title: "Redis 不可用", Severity: "critical", Status: "closed"},
		Signals:  []store.Signal{{Kind: "alert", Name: "RedisConnectionRefused", Message: "connection refused"}},
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if !strings.Contains(draft, "## 根因") || !strings.Contains(draft, "## 预防") {
		t.Fatalf("draft missing sections: %s", draft)
	}
	if received.Model != "draft-model" || len(received.Messages) != 2 {
		t.Fatalf("unexpected request: %+v", received)
	}
	if !strings.Contains(received.Messages[1].Content, "RedisConnectionRefused") {
		t.Fatalf("draft prompt missing signal facts: %s", received.Messages[1].Content)
	}
}
