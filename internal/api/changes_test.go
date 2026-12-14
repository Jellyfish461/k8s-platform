package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestListChangesEndpointFilters(t *testing.T) {
	router, repository, _, _, _ := newTestServer(t, time.Hour)
	target, err := repository.CreateTarget(context.Background(), store.TargetInput{
		Name: "changes-api-cluster", Kind: "cluster", KubeconfigPath: "/tmp/changes-api-cluster",
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := repository.RecordChange(context.Background(), store.ChangeInput{
		TargetID: target.ID, Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "镜像 checkout-api: v1 -> v2", OccurredAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("record change: %v", err)
	}
	if _, err := repository.RecordChange(context.Background(), store.ChangeInput{
		TargetID: target.ID, Kind: "config", ObjectKind: "ConfigMap",
		Namespace: "middleware", Name: "mysql-config", ChangeType: "updated",
		Summary: "修改键 max_connections", OccurredAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("record config: %v", err)
	}
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	response := performRequest(router, http.MethodGet,
		"/api/v1/changes?target_id="+target.ID+"&kind=workload", token, "")
	if response.Code != http.StatusOK {
		t.Fatalf("list changes status = %d, body = %s", response.Code, response.Body.String())
	}
	var page store.ChangePage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode changes: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Name != "checkout-api" {
		t.Fatalf("changes = %+v", page)
	}

	response = performRequest(router, http.MethodGet, "/api/v1/changes?limit=999", token, "")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit status = %d, body = %s", response.Code, response.Body.String())
	}
}
