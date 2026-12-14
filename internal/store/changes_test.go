package store_test

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

func TestChangeEventsFilterAndIncidentWindow(t *testing.T) {
	repository := teststore.Repository(t)
	ctx := context.Background()
	target, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "change-cluster", Kind: "cluster", KubeconfigPath: "/tmp/change-cluster",
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	incident, _, err := repository.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "change-window",
		Name:        "DeploymentUnavailable",
		Message:     "deployment unavailable",
		Severity:    "warning",
		Status:      "firing",
		Namespace:   "business",
		Workload:    "checkout-api",
		TargetID:    target.ID,
	}, "change-window", nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	inside := incident.OpenedAt.Add(-30 * time.Minute)
	outside := incident.OpenedAt.Add(-2 * time.Hour)
	if _, err := repository.RecordChange(ctx, store.ChangeInput{
		TargetID: target.ID, Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "镜像 checkout-api: v1 -> v2", OccurredAt: inside,
		Labels: map[string]string{"workload": "checkout-api"},
	}); err != nil {
		t.Fatalf("record inside change: %v", err)
	}
	if _, err := repository.RecordChange(ctx, store.ChangeInput{
		TargetID: target.ID, Kind: "config", ObjectKind: "ConfigMap",
		Namespace: "middleware", Name: "mysql-config", ChangeType: "updated",
		Summary: "修改键 max_connections", OccurredAt: inside,
	}); err != nil {
		t.Fatalf("record unrelated change: %v", err)
	}
	if _, err := repository.RecordChange(ctx, store.ChangeInput{
		TargetID: target.ID, Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "catalog-api", ChangeType: "updated",
		Summary: "同命名空间其他工作负载变更", OccurredAt: inside,
	}); err != nil {
		t.Fatalf("record sibling workload change: %v", err)
	}
	if _, err := repository.RecordChange(ctx, store.ChangeInput{
		TargetID: target.ID, Kind: "node", ObjectKind: "Node",
		Name: "k8s-worker1", ChangeType: "updated",
		Summary: "节点 k8s-worker1 标记 unschedulable", OccurredAt: inside,
	}); err != nil {
		t.Fatalf("record node change: %v", err)
	}
	if _, err := repository.RecordChange(ctx, store.ChangeInput{
		TargetID: target.ID, Kind: "node", ObjectKind: "Node",
		Name: "k8s-worker2", ChangeType: "updated",
		Summary: "节点 k8s-worker2 标记 unschedulable", OccurredAt: inside,
	}); err != nil {
		t.Fatalf("record other node change: %v", err)
	}
	if _, err := repository.RecordChange(ctx, store.ChangeInput{
		TargetID: target.ID, Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "旧变更", OccurredAt: outside,
	}); err != nil {
		t.Fatalf("record outside change: %v", err)
	}

	page, err := repository.ListChanges(ctx, store.ChangeFilter{TargetID: target.ID, Kind: "workload", Limit: 10})
	if err != nil {
		t.Fatalf("list changes: %v", err)
	}
	if page.Total != 3 || len(page.Items) != 3 {
		t.Fatalf("unexpected workload changes: %+v", page)
	}

	changes, err := repository.ListIncidentChanges(ctx, incident, time.Hour, 10)
	if err != nil {
		t.Fatalf("list incident changes: %v", err)
	}
	if len(changes) != 1 || changes[0].Summary != "镜像 checkout-api: v1 -> v2" {
		t.Fatalf("incident changes = %+v", changes)
	}
	detail, err := repository.GetIncident(ctx, incident.ID)
	if err != nil {
		t.Fatalf("get incident detail: %v", err)
	}
	if len(detail.Changes) != 1 || detail.Changes[0].Summary != "镜像 checkout-api: v1 -> v2" {
		t.Fatalf("timeline changes = %+v, want only the one-hour window", detail.Changes)
	}
	if len(detail.RuleChanges) != 2 {
		t.Fatalf("rule changes = %+v, want changes within 24 hours", detail.RuleChanges)
	}

	nodeIncident := incident
	nodeIncident.Namespace = ""
	nodeIncident.Workload = ""
	nodeIncident.Node = "k8s-worker1"
	nodeChanges, err := repository.ListIncidentChanges(ctx, nodeIncident, time.Hour, 10)
	if err != nil {
		t.Fatalf("list node incident changes: %v", err)
	}
	if len(nodeChanges) != 1 || nodeChanges[0].Name != "k8s-worker1" {
		t.Fatalf("node incident changes = %+v", nodeChanges)
	}

	clusterIncident := incident
	clusterIncident.Namespace = ""
	clusterIncident.Workload = ""
	clusterIncident.Node = ""
	clusterChanges, err := repository.ListIncidentChanges(ctx, clusterIncident, time.Hour, 10)
	if err != nil {
		t.Fatalf("list cluster incident changes: %v", err)
	}
	if len(clusterChanges) != 0 {
		t.Fatalf("cluster incident changes = %+v, want none", clusterChanges)
	}

	deleted, err := repository.DeleteChangeEventsBefore(ctx, incident.OpenedAt.Add(-time.Hour))
	if err != nil {
		t.Fatalf("delete changes: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
}
