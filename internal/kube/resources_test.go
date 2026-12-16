package kube

import (
	"strings"
	"testing"
	"time"
)

func TestResolveResourceKindAliases(t *testing.T) {
	cases := map[string]string{
		"pvc":                   "persistentvolumeclaims",
		"persistentvolumeclaim": "persistentvolumeclaims",
		"deploy":                "deployments",
		"svc":                   "services",
		"cm":                    "configmaps",
		"pod":                   "pods",
		"nodes":                 "nodes",
		"hpa":                   "horizontalpodautoscalers",
		"event":                 "events",
	}
	for input, want := range cases {
		gvr, _, err := resolveResourceKind(input)
		if err != nil {
			t.Fatalf("resolveResourceKind(%q) error: %v", input, err)
		}
		if gvr.Resource != want {
			t.Fatalf("resolveResourceKind(%q).Resource = %q, want %q", input, gvr.Resource, want)
		}
	}
}

func TestResourceRowRendersEventFields(t *testing.T) {
	row := resourceRow(map[string]any{
		"metadata": map[string]any{"name": "checkout-backoff", "namespace": "business"},
		"involvedObject": map[string]any{
			"kind": "Pod", "namespace": "business", "name": "checkout-api-1",
		},
		"type":          "Warning",
		"reason":        "BackOff",
		"message":       "Back-off restarting failed container",
		"count":         float64(4),
		"lastTimestamp": time.Now().UTC().Format(time.RFC3339),
	}, "events")
	if row.Status != "Warning" || row.Reason != "BackOff" ||
		row.Object != "Pod/business/checkout-api-1" ||
		row.Message != "Back-off restarting failed container" || row.Count != 4 {
		t.Fatalf("unexpected event row: %+v", row)
	}
}

func TestResolveResourceKindErrorListsSupportedKinds(t *testing.T) {
	_, _, err := resolveResourceKind("secrets")
	if err == nil {
		t.Fatal("resolveResourceKind(secrets) should fail")
	}
	for _, kind := range []string{"pods", "deployments", "persistentvolumeclaims", "nodes", "configmaps"} {
		if !strings.Contains(err.Error(), kind) {
			t.Fatalf("error %q missing supported kind %q", err, kind)
		}
	}
}
