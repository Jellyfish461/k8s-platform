package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestHealthReportsVersionAndCommit(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())

	response := performRequest(harness.router, http.MethodGet, "/healthz", "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("health status = %d, body = %s", response.Code, response.Body.String())
	}
	var payload struct {
		Status  string `json:"status"`
		Service string `json:"service"`
		Version string `json:"version"`
		Commit  string `json:"commit"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if payload.Status != "ok" || payload.Service != "platform" ||
		payload.Version != "test-version" || payload.Commit != "test-commit" {
		t.Fatalf("unexpected health payload: %+v", payload)
	}
}
