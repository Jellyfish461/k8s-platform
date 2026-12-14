package targets

import (
	"testing"

	"k8s-platform/internal/store"
)

func TestValidateInput(t *testing.T) {
	tests := []struct {
		name    string
		input   store.TargetInput
		wantErr bool
	}{
		{
			name: "valid cluster",
			input: store.TargetInput{
				Name:           "business",
				Kind:           "cluster",
				KubeconfigPath: "/run/secrets/kubeconfig",
				PrometheusURL:  "https://prometheus.example.invalid",
				LokiURL:        "http://loki.example.invalid:3100",
			},
		},
		{
			name: "cluster URL must not embed credentials",
			input: store.TargetInput{
				Name:           "business",
				Kind:           "cluster",
				KubeconfigPath: "/run/secrets/kubeconfig",
				PrometheusURL:  "https://user:pass@prometheus.example.invalid",
			},
			wantErr: true,
		},
		{
			name: "middleware requires address",
			input: store.TargetInput{
				Name: "cache",
				Kind: "middleware",
				Type: "redis",
				Port: 6379,
			},
			wantErr: true,
		},
		{
			name: "middleware requires port",
			input: store.TargetInput{
				Name:    "cache",
				Kind:    "middleware",
				Type:    "redis",
				Address: "redis.middleware.svc",
			},
			wantErr: true,
		},
		{
			name: "middleware address must not embed credentials",
			input: store.TargetInput{
				Name:    "cache",
				Kind:    "middleware",
				Type:    "redis",
				Address: "user:pass@redis.middleware.svc",
				Port:    6379,
			},
			wantErr: true,
		},
		{
			name: "valid middleware",
			input: store.TargetInput{
				Name:      "cache",
				Kind:      "middleware",
				ClusterID: "tgt-business",
				Type:      "redis",
				Address:   "redis.middleware.svc",
				Port:      6379,
				SecretRef: &store.TargetSecretRef{
					Namespace: "middleware",
					Name:      "redis-auth",
					Keys:      []string{"redis-password"},
				},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateInput(test.input)
			if test.wantErr && err == nil {
				t.Fatal("expected validation error")
			}
			if !test.wantErr && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}

func TestNormalizeAndValidateDependencyEdges(t *testing.T) {
	profile := normalizeClusterProfile(&store.ClusterProfile{
		DependencyEdges: []store.DependencyEdge{
			{Namespace: " business ", Workload: " checkout-api ", UpstreamKind: " MIDDLEWARE ", Upstream: " order-mysql "},
			{Namespace: "business", Workload: "checkout-api", UpstreamKind: "middleware", Upstream: "order-mysql"},
			{Namespace: "business", Workload: "checkout-api", UpstreamKind: "workload", Upstream: "order-api"},
		},
	})
	if profile == nil || len(profile.DependencyEdges) != 2 {
		t.Fatalf("normalized edges = %+v", profile)
	}
	if profile.DependencyEdges[0].UpstreamKind != "middleware" {
		t.Fatalf("upstream kind = %q", profile.DependencyEdges[0].UpstreamKind)
	}
	if profile.DependencyEdges[1].UpstreamNamespace != "business" {
		t.Fatalf("workload upstream namespace = %q", profile.DependencyEdges[1].UpstreamNamespace)
	}
	if err := validateClusterProfile(profile); err != nil {
		t.Fatalf("valid profile rejected: %v", err)
	}
	profile.DependencyEdges[0].UpstreamKind = "database"
	if err := validateClusterProfile(profile); err == nil {
		t.Fatal("expected unsupported upstream kind to be rejected")
	}
}
