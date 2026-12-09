package kube

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPodResolverCachesNodeAndInvalidates(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "checkout-api-1",
			Namespace: "business",
			Labels:    map[string]string{"app.kubernetes.io/name": "checkout-api"},
		},
		Spec: corev1.PodSpec{NodeName: "worker1"},
	}
	client := fake.NewSimpleClientset(pod)
	resolver := NewPodResolver(fixedProvider{client: client})
	ctx := context.Background()

	first, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "checkout-api-1")
	if err != nil {
		t.Fatalf("resolve pod: %v", err)
	}
	if first.Node != "worker1" || first.Workload != "checkout-api" {
		t.Fatalf("unexpected metadata: %+v", first)
	}
	if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "checkout-api-1"); err != nil {
		t.Fatalf("resolve cached pod: %v", err)
	}
	if actions := len(client.Actions()); actions != 1 {
		t.Fatalf("API actions = %d, want 1 cached lookup", actions)
	}

	resolver.Invalidate("/tmp/kubeconfig", "business", "checkout-api-1")
	if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "checkout-api-1"); err != nil {
		t.Fatalf("resolve after invalidation: %v", err)
	}
	if actions := len(client.Actions()); actions != 2 {
		t.Fatalf("API actions after invalidation = %d, want 2", actions)
	}
}

func TestPodResolverExpiresCache(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "business"},
		Spec:       corev1.PodSpec{NodeName: "worker2"},
	}
	client := fake.NewSimpleClientset(pod)
	resolver := NewPodResolver(fixedProvider{client: client}, WithPodCacheTTL(time.Nanosecond))
	ctx := context.Background()

	if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "pod-1"); err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	time.Sleep(time.Millisecond)
	if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "pod-1"); err != nil {
		t.Fatalf("second resolve: %v", err)
	}
	if actions := len(client.Actions()); actions != 2 {
		t.Fatalf("API actions = %d, want cache expiry to force 2 lookups", actions)
	}
}

func TestPodResolverDoesNotCacheUnscheduledPod(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "business"},
	}
	client := fake.NewSimpleClientset(pod)
	resolver := NewPodResolver(fixedProvider{client: client})
	ctx := context.Background()

	for attempt := 0; attempt < 2; attempt++ {
		if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "pod-1"); err != nil {
			t.Fatalf("resolve attempt %d: %v", attempt, err)
		}
	}
	if actions := len(client.Actions()); actions != 2 {
		t.Fatalf("API actions = %d, want unscheduled pod to bypass cache", actions)
	}
}

func TestPodResolverInvalidateRefreshesMovedPod(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "business"},
		Spec:       corev1.PodSpec{NodeName: "worker1"},
	}
	client := fake.NewSimpleClientset(pod)
	resolver := NewPodResolver(fixedProvider{client: client})
	ctx := context.Background()

	if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "pod-1"); err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	current, err := client.CoreV1().Pods("business").Get(ctx, "pod-1", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get pod: %v", err)
	}
	current.Spec.NodeName = "worker2"
	if _, err := client.CoreV1().Pods("business").Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("move pod: %v", err)
	}
	resolver.Invalidate("/tmp/kubeconfig", "business", "pod-1")
	metadata, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "pod-1")
	if err != nil {
		t.Fatalf("resolve moved pod: %v", err)
	}
	if metadata.Node != "worker2" {
		t.Fatalf("node = %q, want worker2 after invalidation", metadata.Node)
	}
}

func TestPodResolverPurgesExpiredCacheEntries(t *testing.T) {
	client := fake.NewSimpleClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "business"},
			Spec:       corev1.PodSpec{NodeName: "worker1"},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-2", Namespace: "business"},
			Spec:       corev1.PodSpec{NodeName: "worker2"},
		},
	)
	resolver := NewPodResolver(fixedProvider{client: client}, WithPodCacheTTL(time.Nanosecond))
	ctx := context.Background()

	if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "pod-1"); err != nil {
		t.Fatalf("resolve first pod: %v", err)
	}
	time.Sleep(time.Millisecond)
	if _, err := resolver.Resolve(ctx, "/tmp/kubeconfig", "business", "pod-2"); err != nil {
		t.Fatalf("resolve second pod: %v", err)
	}
	if cached := len(resolver.cache); cached != 1 {
		t.Fatalf("cached entries = %d, want expired entries purged", cached)
	}
}

func TestPodResolverReturnsLookupError(t *testing.T) {
	resolver := NewPodResolver(fixedProvider{client: fake.NewSimpleClientset()})
	if _, err := resolver.Resolve(context.Background(), "/tmp/kubeconfig", "business", "missing"); err == nil {
		t.Fatal("expected resolve error for missing pod")
	}
}
