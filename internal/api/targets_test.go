package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"

	"k8s-platform/internal/store"
)

type fixedTargetProvider struct {
	client kubernetes.Interface
}

func (p fixedTargetProvider) Client(string) (kubernetes.Interface, error) {
	return p.client, nil
}

type fakeTargetRepository struct {
	mu      sync.Mutex
	targets map[string]store.Target
	seq     int
}

func newFakeTargetRepository() *fakeTargetRepository {
	now := time.Now().UTC()
	return &fakeTargetRepository{
		targets: map[string]store.Target{
			"tgt-business": {
				ID:             "tgt-business",
				Name:           "business",
				Kind:           "cluster",
				KubeconfigPath: "/run/secrets/kubeconfig",
				Status:         "unknown",
				Labels:         map[string]string{},
				CreatedAt:      now,
				UpdatedAt:      now,
			},
		},
	}
}

func (f *fakeTargetRepository) ListTargets(_ context.Context, filter store.TargetFilter) (store.TargetPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := make([]store.Target, 0)
	for _, target := range f.targets {
		if filter.Kind != "" && target.Kind != filter.Kind {
			continue
		}
		if filter.Type != "" && target.Type != filter.Type {
			continue
		}
		if filter.Status != "" && target.Status != filter.Status {
			continue
		}
		items = append(items, target)
	}
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = 20
	}
	total := len(items)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return store.TargetPage{Items: items[start:end], Total: total, Page: page, PageSize: pageSize}, nil
}

func (f *fakeTargetRepository) GetTarget(_ context.Context, id string) (store.Target, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target, ok := f.targets[id]
	if !ok {
		return store.Target{}, store.ErrNotFound
	}
	return target, nil
}

func (f *fakeTargetRepository) CreateTarget(_ context.Context, input store.TargetInput) (store.Target, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	now := time.Now().UTC()
	target := store.Target{
		ID:             "tgt-test-" + string(rune('0'+f.seq)),
		Name:           input.Name,
		Kind:           input.Kind,
		Type:           input.Type,
		Address:        input.Address,
		Port:           input.Port,
		SecretRef:      input.SecretRef,
		KubeconfigPath: input.KubeconfigPath,
		PrometheusURL:  input.PrometheusURL,
		LokiURL:        input.LokiURL,
		Status:         "unknown",
		Labels:         input.Labels,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	f.targets[target.ID] = target
	return target, nil
}

func (f *fakeTargetRepository) UpdateTarget(_ context.Context, id string, input store.TargetInput) (store.Target, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target, ok := f.targets[id]
	if !ok {
		return store.Target{}, store.ErrNotFound
	}
	target.Name = input.Name
	target.Kind = input.Kind
	target.Type = input.Type
	target.Address = input.Address
	target.Port = input.Port
	target.SecretRef = input.SecretRef
	target.KubeconfigPath = input.KubeconfigPath
	target.PrometheusURL = input.PrometheusURL
	target.LokiURL = input.LokiURL
	target.Labels = input.Labels
	target.UpdatedAt = time.Now().UTC()
	f.targets[id] = target
	return target, nil
}

func (f *fakeTargetRepository) DeleteTarget(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.targets[id]; !ok {
		return store.ErrNotFound
	}
	delete(f.targets, id)
	return nil
}

func (f *fakeTargetRepository) UpdateTargetStatus(
	_ context.Context,
	id, status, lastError string,
	latencyMS int,
	checkedAt time.Time,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	target, ok := f.targets[id]
	if !ok {
		return store.ErrNotFound
	}
	target.Status = status
	target.LastError = lastError
	target.LastLatencyMS = latencyMS
	target.LastCheckedAt = &checkedAt
	target.UpdatedAt = time.Now().UTC()
	f.targets[id] = target
	return nil
}

func (f *fakeTargetRepository) EnsureBusinessTarget(_ context.Context, path, prometheusURL, lokiURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	target := f.targets["tgt-business"]
	if strings.TrimSpace(path) != "" {
		target.KubeconfigPath = path
	}
	target.PrometheusURL = prometheusURL
	target.LokiURL = lokiURL
	f.targets[target.ID] = target
	return nil
}

func TestTargetAPIListAndConnectionStatus(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	token := loginToken(t, harness.router, "admin@example.invalid", "correct-password")

	list := performRequest(harness.router, http.MethodGet, "/api/v1/targets", token, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list targets status = %d, body = %s", list.Code, list.Body.String())
	}
	var page store.TargetPage
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode target page: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Name != "business" {
		t.Fatalf("unexpected target page: %+v", page)
	}

	status := performRequest(harness.router, http.MethodGet, "/api/v1/targets/tgt-business/status", token, "")
	if status.Code != http.StatusOK {
		t.Fatalf("target status = %d, body = %s", status.Code, status.Body.String())
	}
	var targetStatus store.TargetStatus
	if err := json.Unmarshal(status.Body.Bytes(), &targetStatus); err != nil {
		t.Fatalf("decode target status: %v", err)
	}
	if targetStatus.Status != "connected" || len(targetStatus.Checks) != 1 {
		t.Fatalf("unexpected target status: %+v", targetStatus)
	}

	connection := performRequest(harness.router, http.MethodPost, "/api/v1/targets/tgt-business/test-connection", token, "")
	if connection.Code != http.StatusOK {
		t.Fatalf("test connection status = %d, body = %s", connection.Code, connection.Body.String())
	}
}

func TestTargetAPIRoleAndCRUD(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	viewer := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	forbidden := performRequest(harness.router, http.MethodPost, "/api/v1/targets", viewer,
		`{"name":"viewer-target","kind":"cluster","kubeconfig_path":"/tmp/fake"}`)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("viewer create target status = %d, want 403", forbidden.Code)
	}

	admin := loginToken(t, harness.router, "admin@example.invalid", "correct-password")
	created := performRequest(harness.router, http.MethodPost, "/api/v1/targets", admin,
		`{"name":"second-cluster","kind":"cluster","kubeconfig_path":"/tmp/fake"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create target status = %d, body = %s", created.Code, created.Body.String())
	}
	var target store.Target
	if err := json.Unmarshal(created.Body.Bytes(), &target); err != nil {
		t.Fatalf("decode created target: %v", err)
	}

	updated := performRequest(harness.router, http.MethodPatch, "/api/v1/targets/"+target.ID, admin,
		`{"name":"renamed","kind":"cluster","kubeconfig_path":"/tmp/fake-2"}`)
	if updated.Code != http.StatusOK {
		t.Fatalf("update target status = %d, body = %s", updated.Code, updated.Body.String())
	}
	deleted := performRequest(harness.router, http.MethodDelete, "/api/v1/targets/"+target.ID, admin, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete target status = %d, body = %s", deleted.Code, deleted.Body.String())
	}
}
