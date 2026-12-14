package convergence

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"k8s-platform/internal/store"
)

func TestEnrichAlertLocationResolvesPodNode(t *testing.T) {
	service := NewService(nil, nil, DefaultConfig(),
		WithPodResolver(fakePodResolver{node: "worker1", workload: "checkout-api"}),
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	alert := service.enrichAlertLocation(context.Background(), store.AlertInput{
		TargetID:  "tgt-a",
		Name:      "KubePodNotReady",
		Namespace: "business",
		Pod:       "checkout-api-1",
	})
	if alert.Node != "worker1" || alert.Workload != "checkout-api" {
		t.Fatalf("unexpected location: %+v", alert)
	}
	if alert.GroupKey != "tgt-a|business/checkout-api" {
		t.Fatalf("group key = %q, want tgt-a|business/checkout-api", alert.GroupKey)
	}
}

func TestEnrichAlertLocationKeepsExistingNode(t *testing.T) {
	service := NewService(nil, nil, DefaultConfig(),
		WithPodResolver(fakePodResolver{err: errors.New("must not be called")}),
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	alert := service.enrichAlertLocation(context.Background(), store.AlertInput{
		TargetID:  "tgt-a",
		Name:      "KubePodNotReady",
		Namespace: "business",
		Pod:       "checkout-api-1",
		Node:      "worker2",
		Workload:  "checkout-api",
		GroupKey:  "tgt-a|business/checkout-api",
	})
	if alert.Node != "worker2" || alert.GroupKey != "tgt-a|business/checkout-api" {
		t.Fatalf("unexpected location: %+v", alert)
	}
}

type fakePodResolver struct {
	node     string
	workload string
	err      error
}

func (r fakePodResolver) ResolvePod(context.Context, string, string, string) (string, string, error) {
	return r.node, r.workload, r.err
}
