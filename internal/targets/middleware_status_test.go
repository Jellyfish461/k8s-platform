package targets

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	kubernetes "k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/middleware"
	"k8s-platform/internal/store"
)

type stubCredentialProvider struct {
	credentials middleware.Credentials
}

func (p stubCredentialProvider) Credentials(context.Context, store.Target) (middleware.Credentials, error) {
	return p.credentials, nil
}

type fixedClientProvider struct {
	client kubernetes.Interface
}

func (p fixedClientProvider) Client(string, ...string) (kubernetes.Interface, error) {
	return p.client, nil
}

type fixedTargetLookup struct {
	target store.Target
}

func (p fixedTargetLookup) GetTarget(context.Context, string) (store.Target, error) {
	return p.target, nil
}

type stubCollector struct {
	name                string
	checks              []store.TargetCheck
	details             map[string]any
	err                 error
	observedCredentials middleware.Credentials
}

func (c *stubCollector) Name() string {
	return c.name
}

func (c *stubCollector) Collect(_ context.Context, _ store.Target, credentials middleware.Credentials) ([]store.TargetCheck, map[string]any, error) {
	c.observedCredentials = credentials
	return c.checks, c.details, c.err
}

type statusTargetRepository struct {
	mu     sync.Mutex
	target store.Target
	status string
	error  string
}

func (r *statusTargetRepository) GetTarget(context.Context, string) (store.Target, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.target, nil
}

func (r *statusTargetRepository) UpdateTargetStatus(_ context.Context, _, status, lastError string, _ int, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
	r.error = lastError
	return nil
}

func (r *statusTargetRepository) ListTargets(context.Context, store.TargetFilter) (store.TargetPage, error) {
	return store.TargetPage{}, nil
}
func (r *statusTargetRepository) CreateTarget(context.Context, store.TargetInput) (store.Target, error) {
	return store.Target{}, nil
}
func (r *statusTargetRepository) UpdateTarget(context.Context, string, store.TargetInput) (store.Target, error) {
	return store.Target{}, nil
}
func (r *statusTargetRepository) DeleteTarget(context.Context, string) error {
	return nil
}
func (r *statusTargetRepository) EnsureClusterTarget(context.Context, store.BootstrapClusterTarget) error {
	return nil
}

func (r *statusTargetRepository) UpdateTargetAlertTokenHash(context.Context, string, string) error {
	return nil
}

func TestTargetServiceMiddlewareStatuses(t *testing.T) {
	types := []string{"redis", "kafka", "mysql", "nginx"}
	for _, middlewareType := range types {
		t.Run(middlewareType, func(t *testing.T) {
			secret := strings.Repeat("s", 32)
			collector := &stubCollector{
				name:    middlewareType,
				checks:  []store.TargetCheck{{Key: "collected", Label: "Collected", Status: "ok"}},
				details: map[string]any{"value": 42},
			}
			manager := middleware.NewManager(stubCredentialProvider{credentials: middleware.Credentials{"key": secret}}, collector)
			now := time.Now().UTC()
			repo := &statusTargetRepository{target: store.Target{
				ID:        "tgt-" + middlewareType,
				Name:      middlewareType,
				Kind:      "middleware",
				ClusterID: "tgt-business",
				Type:      middlewareType,
				Address:   "127.0.0.1",
				Port:      1000,
				SecretRef: &store.TargetSecretRef{Namespace: "middleware", Name: "middleware-credentials", Keys: []string{"key"}},
				Labels:    map[string]string{},
				CreatedAt: now,
				UpdatedAt: now,
			}}
			service := NewService(repo, kube.NewClientFactory(), nil, WithMiddleware(manager))
			status, err := service.Status(context.Background(), repo.target.ID)
			if err != nil {
				t.Fatalf("status: %v", err)
			}
			if status.Status != "connected" || len(status.Checks) != 1 || status.Details["value"] != 42 {
				t.Fatalf("unexpected status: %+v", status)
			}
			if repo.status != "connected" || repo.error != "" {
				t.Fatalf("unexpected persisted status: %q / %q", repo.status, repo.error)
			}
			if len(collector.observedCredentials) == 0 || collector.observedCredentials["key"] != secret {
				t.Fatal("collector did not receive credential at runtime")
			}
		})
	}
}

func TestTargetServiceSanitizesCredentialErrors(t *testing.T) {
	secret := strings.Repeat("s", 32)
	collector := &stubCollector{name: "redis", err: errors.New("connection failed with " + secret)}
	manager := middleware.NewManager(stubCredentialProvider{credentials: middleware.Credentials{"key": secret}}, collector)
	now := time.Now().UTC()
	repo := &statusTargetRepository{target: store.Target{
		ID: "tgt-redis", Kind: "middleware", ClusterID: "tgt-business", Type: "redis", Address: "127.0.0.1", Port: 6379,
		SecretRef: &store.TargetSecretRef{Namespace: "middleware", Name: "middleware-credentials", Keys: []string{"key"}},
		Labels:    map[string]string{}, CreatedAt: now, UpdatedAt: now,
	}}
	service := NewService(repo, kube.NewClientFactory(), nil, WithMiddleware(manager))
	status, err := service.Status(context.Background(), repo.target.ID)
	if err != nil {
		t.Fatalf("status returned error: %v", err)
	}
	if status.Status != "degraded" || !strings.Contains(status.Summary, "[REDACTED]") || strings.Contains(status.Summary, secret) {
		t.Fatalf("credential not redacted in API result: %+v", status)
	}
	if strings.Contains(repo.error, secret) || !strings.Contains(repo.error, "[REDACTED]") {
		t.Fatalf("credential not redacted before persistence: %q", repo.error)
	}
}

func TestTargetServiceMissingSecretStatusIsReadable(t *testing.T) {
	client := k8sfake.NewSimpleClientset()
	collector := &stubCollector{name: "redis"}
	manager := middleware.NewManager(
		middleware.NewSecretCredentialProvider(
			fixedClientProvider{client: client},
			fixedTargetLookup{target: store.Target{
				ID: "tgt-cluster", Kind: "cluster", KubeconfigPath: "/tmp/kubeconfig",
			}},
			time.Minute,
		),
		collector,
	)
	now := time.Now().UTC()
	repo := &statusTargetRepository{target: store.Target{
		ID: "tgt-redis", Kind: "middleware", ClusterID: "tgt-cluster", Type: "redis", Address: "127.0.0.1", Port: 6379,
		SecretRef: &store.TargetSecretRef{Namespace: "middleware", Name: "missing-secret", Keys: []string{"redis-password"}},
		Labels:    map[string]string{}, CreatedAt: now, UpdatedAt: now,
	}}
	service := NewService(repo, kube.NewClientFactory(), nil, WithMiddleware(manager))
	status, err := service.Status(context.Background(), repo.target.ID)
	if err != nil {
		t.Fatalf("missing secret returned transport error: %v", err)
	}
	if status.Status != "degraded" || !strings.Contains(status.Summary, "middleware/missing-secret") {
		t.Fatalf("missing secret not readable: %+v", status)
	}
	if repo.status != "degraded" || !strings.Contains(repo.error, "middleware/missing-secret") {
		t.Fatalf("missing secret not persisted safely: %q / %q", repo.status, repo.error)
	}
}
