package kube

import (
	"strings"
	"testing"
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
