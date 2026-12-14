package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestReleaseRecordsHTTPLifecycle(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	viewer := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	admin := loginToken(t, harness.router, "admin@example.invalid", "correct-password")

	forbidden := performRequest(harness.router, http.MethodPost, "/api/v1/releases", viewer,
		`{"kind":"order-system","version":"v1","image_sha":"abc123"}`)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("viewer start release status = %d, want 403", forbidden.Code)
	}

	created := performRequest(harness.router, http.MethodPost, "/api/v1/releases", admin,
		`{"kind":"order-system","version":"v1","image_sha":"abc123","previous_version":"v0"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("start release status = %d, body = %s", created.Code, created.Body.String())
	}
	var record store.ReleaseRecord
	if err := json.Unmarshal(created.Body.Bytes(), &record); err != nil {
		t.Fatalf("decode release record: %v", err)
	}
	if record.Status != "running" || record.Operator == "" || record.PreviousVersion != "v0" {
		t.Fatalf("unexpected release record: %+v", record)
	}

	finished := performRequest(harness.router, http.MethodPost,
		"/api/v1/releases/"+record.ID+"/complete", admin,
		`{"status":"succeeded","detail":"helm converged"}`)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish release status = %d, body = %s", finished.Code, finished.Body.String())
	}
	var done store.ReleaseRecord
	if err := json.Unmarshal(finished.Body.Bytes(), &done); err != nil {
		t.Fatalf("decode finished release: %v", err)
	}
	if done.Status != "succeeded" || done.FinishedAt == nil || done.Detail != "helm converged" {
		t.Fatalf("unexpected finished release: %+v", done)
	}

	list := performRequest(harness.router, http.MethodGet, "/api/v1/releases?kind=order-system", viewer, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list releases status = %d, body = %s", list.Code, list.Body.String())
	}
	var page store.ReleaseRecordPage
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode release page: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != record.ID {
		t.Fatalf("unexpected release page: %+v", page)
	}

	invalid := performRequest(harness.router, http.MethodPost,
		"/api/v1/releases/"+record.ID+"/complete", admin, `{"status":"running"}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid finish status = %d, want 400", invalid.Code)
	}

	missing := performRequest(harness.router, http.MethodPost,
		"/api/v1/releases/rel-missing/complete", admin, `{"status":"failed"}`)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing release status = %d, want 404", missing.Code)
	}
}
