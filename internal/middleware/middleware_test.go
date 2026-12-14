package middleware

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubernetes "k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/store"
)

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

type mapClientProvider struct {
	clients map[string]kubernetes.Interface
}

func (p mapClientProvider) Client(path string, contextName ...string) (kubernetes.Interface, error) {
	contextValue := ""
	if len(contextName) > 0 {
		contextValue = strings.TrimSpace(contextName[0])
	}
	client, ok := p.clients[path+"|"+contextValue]
	if !ok {
		return nil, errors.New("missing fake client")
	}
	return client, nil
}

type mapTargetLookup struct {
	targets map[string]store.Target
}

func (p mapTargetLookup) GetTarget(_ context.Context, id string) (store.Target, error) {
	target, ok := p.targets[id]
	if !ok {
		return store.Target{}, store.ErrNotFound
	}
	return target, nil
}

type recordedCollector struct {
	name string
	err  error
}

func (c *recordedCollector) Name() string { return c.name }
func (c *recordedCollector) Collect(context.Context, store.Target, Credentials) ([]store.TargetCheck, map[string]any, error) {
	return []store.TargetCheck{{Key: c.name, Status: "ok"}}, map[string]any{"collected": true}, c.err
}

type recordedModule struct {
	*recordedCollector
}

func (m *recordedModule) Inspect(
	context.Context,
	store.Target,
	Credentials,
	ThresholdResolver,
) ([]store.InspectionCheck, map[string]any, error) {
	return []store.InspectionCheck{{Key: m.name, Status: "ok"}}, map[string]any{"inspected": true}, nil
}

var (
	_ Module = NewRedisCollector()
	_ Module = NewKafkaCollector()
	_ Module = NewMySQLCollector()
	_ Module = NewNginxCollector(nil, nil)
)

func TestManagerCollectsFourMiddlewareTypes(t *testing.T) {
	manager := NewManager(
		stubCredentials{value: strings.Repeat("s", 32)},
		&recordedCollector{name: "redis"},
		&recordedCollector{name: "kafka"},
		&recordedCollector{name: "mysql"},
		&recordedCollector{name: "nginx"},
	)
	for _, middlewareType := range []string{"redis", "kafka", "mysql", "nginx"} {
		checks, details, err := manager.Collect(context.Background(), store.Target{Type: middlewareType})
		if err != nil || len(checks) != 1 || checks[0].Key != middlewareType || details["collected"] != true {
			t.Fatalf("%s collector result: checks=%+v details=%+v err=%v", middlewareType, checks, details, err)
		}
	}
}

func TestManagerRedactsCollectorError(t *testing.T) {
	secret := strings.Repeat("s", 32)
	manager := NewManager(
		stubCredentials{value: secret},
		&recordedCollector{name: "redis", err: errors.New("failed password=" + secret)},
	)
	_, _, err := manager.Collect(context.Background(), store.Target{Type: "redis"})
	if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("secret was not redacted: %v", err)
	}
}

func TestManagerInspectUsesMiddlewareModules(t *testing.T) {
	manager := NewManager(
		stubCredentials{value: "unused"},
		&recordedModule{recordedCollector: &recordedCollector{name: "redis"}},
	)
	target := store.Target{Type: "redis"}
	thresholds := func(string) store.InspectionThreshold { return store.InspectionThreshold{} }
	checks, details, err := manager.Inspect(context.Background(), target, thresholds)
	if err != nil || len(checks) != 1 || checks[0].Key != "redis" || details["inspected"] != true {
		t.Fatalf("manager inspect redis: checks=%+v details=%+v err=%v", checks, details, err)
	}
}

type stubCredentials struct {
	value string
}

func (p stubCredentials) Credentials(context.Context, store.Target) (Credentials, error) {
	return Credentials{"redis-password": p.value}, nil
}

func TestSecretCredentialProviderCachesAndReportsReadableErrors(t *testing.T) {
	secret := strings.Repeat("s", 32)
	client := k8sfake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "middleware", Name: "middleware-credentials"},
		Data:       map[string][]byte{"redis-password": []byte(secret)},
	})
	current := time.Now()
	provider := NewSecretCredentialProvider(
		fixedClientProvider{client: client},
		fixedTargetLookup{target: store.Target{
			ID: "tgt-cluster", Kind: "cluster", KubeconfigPath: "/tmp/kubeconfig",
		}},
		time.Minute,
	)
	provider.now = func() time.Time { return current }
	target := store.Target{ClusterID: "tgt-cluster", SecretRef: &store.TargetSecretRef{
		Namespace: "middleware", Name: "middleware-credentials", Keys: []string{"redis-password"},
	}}

	first, err := provider.Credentials(context.Background(), target)
	if err != nil || first["redis-password"] != secret {
		t.Fatalf("first credentials: err=%v", err)
	}
	_, _ = client.CoreV1().Secrets("middleware").Update(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "middleware", Name: "middleware-credentials"},
		Data:       map[string][]byte{"redis-password": []byte(strings.Repeat("n", 32))},
	}, metav1.UpdateOptions{})
	cached, err := provider.Credentials(context.Background(), target)
	if err != nil || cached["redis-password"] != secret {
		t.Fatalf("short cache did not serve first credential: err=%v", err)
	}
	current = current.Add(2 * time.Minute)
	refreshed, err := provider.Credentials(context.Background(), target)
	if err != nil || refreshed["redis-password"] != strings.Repeat("n", 32) {
		t.Fatalf("expired cache did not refresh: err=%v", err)
	}

	missingKey := target
	missingKey.SecretRef.Keys = []string{"missing-password"}
	_, err = provider.Credentials(context.Background(), missingKey)
	if err == nil || !strings.Contains(err.Error(), "missing-password") || strings.Contains(err.Error(), strings.Repeat("n", 32)) {
		t.Fatalf("missing key error not readable/safe: %v", err)
	}

	missingSecret := target
	missingSecret.SecretRef.Name = "does-not-exist"
	_, err = provider.Credentials(context.Background(), missingSecret)
	if err == nil || !strings.Contains(err.Error(), "middleware/does-not-exist") {
		t.Fatalf("missing secret error not readable: %v", err)
	}
}

func TestSecretCredentialProviderReadsFromOwningCluster(t *testing.T) {
	clusterA := k8sfake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "middleware", Name: "shared"},
		Data:       map[string][]byte{"password": []byte("cluster-a-secret")},
	})
	clusterB := k8sfake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "middleware", Name: "shared"},
		Data:       map[string][]byte{"password": []byte("cluster-b-secret")},
	})
	provider := NewSecretCredentialProvider(
		mapClientProvider{clients: map[string]kubernetes.Interface{
			"/tmp/a|ctx-a": clusterA,
			"/tmp/b|ctx-b": clusterB,
		}},
		mapTargetLookup{targets: map[string]store.Target{
			"tgt-a": {ID: "tgt-a", Kind: "cluster", KubeconfigPath: "/tmp/a", KubeContext: "ctx-a"},
			"tgt-b": {ID: "tgt-b", Kind: "cluster", KubeconfigPath: "/tmp/b", KubeContext: "ctx-b"},
		}},
		time.Minute,
	)
	for clusterID, expected := range map[string]string{"tgt-a": "cluster-a-secret", "tgt-b": "cluster-b-secret"} {
		target := store.Target{ID: "mw-" + clusterID, ClusterID: clusterID, SecretRef: &store.TargetSecretRef{
			Namespace: "middleware", Name: "shared", Keys: []string{"password"},
		}}
		credentials, err := provider.Credentials(context.Background(), target)
		if err != nil {
			t.Fatalf("credentials for %s: %v", clusterID, err)
		}
		if credentials["password"] != expected {
			t.Fatalf("credentials for %s = %q, want %q", clusterID, credentials["password"], expected)
		}
	}
}
