package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"

	"k8s-platform/internal/store"
)

type fixedTargetProvider struct {
	client kubernetes.Interface
}

func (p fixedTargetProvider) Client(string, ...string) (kubernetes.Interface, error) {
	return p.client, nil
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
		`{"name":"second-cluster","kind":"cluster","kubeconfig_path":"/tmp/fake","port":6443,"profile":{"purpose":"订单主集群","environment":"production","owner":"SRE","oncall":"sre@example.invalid","key_workloads":["checkout-api"],"dependencies":["Redis 订单缓存"],"known_quirks":["发布后需预热"],"maintenance_plan":"周日 02:00"}}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create target status = %d, body = %s", created.Code, created.Body.String())
	}
	var target store.Target
	if err := json.Unmarshal(created.Body.Bytes(), &target); err != nil {
		t.Fatalf("decode created target: %v", err)
	}
	if target.Profile == nil || target.Profile.Purpose != "订单主集群" ||
		len(target.Profile.KeyWorkloads) != 1 || target.Profile.KeyWorkloads[0] != "checkout-api" {
		t.Fatalf("created target profile = %+v", target.Profile)
	}

	updated := performRequest(harness.router, http.MethodPatch, "/api/v1/targets/"+target.ID, admin,
		`{"name":"renamed","kind":"cluster","kubeconfig_path":"/tmp/fake-2","port":6443,"profile":{"purpose":"更新后的用途"}}`)
	if updated.Code != http.StatusOK {
		t.Fatalf("update target status = %d, body = %s", updated.Code, updated.Body.String())
	}
	var renamed store.Target
	if err := json.Unmarshal(updated.Body.Bytes(), &renamed); err != nil {
		t.Fatalf("decode updated target: %v", err)
	}
	if renamed.Profile == nil || renamed.Profile.Purpose != "更新后的用途" {
		t.Fatalf("updated target profile = %+v", renamed.Profile)
	}
	invalid := performRequest(harness.router, http.MethodPost, "/api/v1/targets", admin,
		`{"name":"invalid-profile","kind":"cluster","kubeconfig_path":"/tmp/fake","profile":{"purpose":"`+strings.Repeat("长", 1001)+`"}}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("oversized profile status = %d, body = %s", invalid.Code, invalid.Body.String())
	}
	deleted := performRequest(harness.router, http.MethodDelete, "/api/v1/targets/"+target.ID, admin, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete target status = %d, body = %s", deleted.Code, deleted.Body.String())
	}
}
