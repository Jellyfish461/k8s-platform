package store_test

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

func TestCreateInspectionReportSupportsClusterTarget(t *testing.T) {
	repository := teststore.Repository(t)
	ctx := context.Background()
	target, err := repository.CreateTarget(ctx, store.TargetInput{
		Name: "inspection-cluster", Kind: "cluster", KubeconfigPath: "/tmp/inspection-cluster",
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	now := time.Now().UTC()
	report, err := repository.CreateInspectionReport(ctx, store.InspectionReport{
		TargetID:           target.ID,
		TargetName:         target.Name,
		TargetType:         "cluster",
		Status:             "warn",
		StartedAt:          now,
		FinishedAt:         now,
		RetentionExpiresAt: now.Add(30 * 24 * time.Hour),
	}, []store.InspectionCheck{{
		Key:     "cluster.nodes_not_ready",
		Name:    "节点 NotReady 数",
		Status:  "warn",
		Summary: "1 个节点 NotReady：k8s-worker1",
		Unit:    "nodes",
	}})
	if err != nil {
		t.Fatalf("create cluster inspection report: %v", err)
	}
	if report.TargetType != "cluster" || len(report.Checks) != 1 {
		t.Fatalf("report = %+v", report)
	}
	page, err := repository.ListInspectionReports(ctx, store.InspectionReportFilter{
		TargetID: target.ID, Page: 1, PageSize: 10,
	})
	if err != nil {
		t.Fatalf("list inspection reports: %v", err)
	}
	if page.Total != 1 || page.Items[0].TargetType != "cluster" {
		t.Fatalf("page = %+v", page)
	}
}
