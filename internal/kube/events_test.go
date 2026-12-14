package kube

import (
	"context"
	"log/slog"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/store"
)

type fixedProvider struct {
	client kubernetes.Interface
}

func (p fixedProvider) Client(string, ...string) (kubernetes.Interface, error) {
	return p.client, nil
}

type eventCapture struct {
	events chan store.AlertInput
}

func (c *eventCapture) SubmitEvent(_ context.Context, event convergence.EventSignal) (store.AlertIngest, error) {
	c.events <- event.AlertInput()
	return store.AlertIngest{}, nil
}

func TestEventWatcherFiltersWarningsAndSyncsCount(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "checkout-api-1",
			Namespace: "business",
			Labels:    map[string]string{"app.kubernetes.io/name": "checkout-api"},
		},
		Spec: corev1.PodSpec{NodeName: "worker1"},
	}
	warning := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "checkout-api-1.backoff",
			Namespace: "business",
			UID:       "event-warning",
		},
		Type:           corev1.EventTypeWarning,
		Reason:         "BackOff",
		Message:        "Back-off restarting failed container",
		Count:          1,
		FirstTimestamp: metav1.NewTime(now.Add(-time.Minute)),
		LastTimestamp:  metav1.NewTime(now),
		InvolvedObject: corev1.ObjectReference{
			Kind:       "Pod",
			Namespace:  "business",
			Name:       "checkout-api-1",
			UID:        "pod-uid",
			APIVersion: "v1",
		},
	}
	normal := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "checkout-api-1.scheduled",
			Namespace: "business",
			UID:       "event-normal",
		},
		Type:   corev1.EventTypeNormal,
		Reason: "Scheduled",
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: "business",
			Name:      "checkout-api-1",
		},
	}
	staleWarning := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "checkout-api-1.stale-backoff",
			Namespace: "business",
			UID:       "event-stale-warning",
		},
		Type:           corev1.EventTypeWarning,
		Reason:         "BackOff",
		Message:        "historical back-off",
		Count:          9,
		FirstTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
		LastTimestamp:  metav1.NewTime(now.Add(-time.Hour)),
		InvolvedObject: corev1.ObjectReference{
			Kind:       "Pod",
			Namespace:  "business",
			Name:       "checkout-api-1",
			UID:        "pod-uid",
			APIVersion: "v1",
		},
	}

	client := fake.NewSimpleClientset(pod, warning, normal, staleWarning)
	provider := fixedProvider{client: client}
	capture := &eventCapture{events: make(chan store.AlertInput, 10)}
	watcher := NewEventWatcher(
		provider,
		NewPodResolver(provider),
		capture,
		slog.Default(),
		WithEventLookback(15*time.Minute),
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = watcher.Run(ctx, store.Target{
			ID:             "tgt-business",
			Name:           "business",
			Kind:           "cluster",
			KubeconfigPath: "/fake/kubeconfig",
		})
	}()

	first := waitEvent(t, capture.events)
	if first.Kind != "event" || first.Source != "kubernetes" {
		t.Fatalf("event source = %s/%s", first.Kind, first.Source)
	}
	if first.Workload != "checkout-api" || first.Node != "worker1" || first.Pod != "checkout-api-1" {
		t.Fatalf("resolved event metadata = %+v", first)
	}
	if first.Count != 1 {
		t.Fatalf("initial count = %d, want 1", first.Count)
	}
	select {
	case stale := <-capture.events:
		t.Fatalf("stale warning was ingested: %+v", stale)
	case <-time.After(300 * time.Millisecond):
	}

	current, err := client.CoreV1().Events("business").Get(ctx, warning.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get warning event: %v", err)
	}
	current.Count = 3
	current.LastTimestamp = metav1.NewTime(now.Add(time.Minute))
	current.Series = &corev1.EventSeries{Count: 3, LastObservedTime: metav1.NewMicroTime(now.Add(time.Minute))}
	if _, err := client.CoreV1().Events("business").Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update warning event: %v", err)
	}

	updated := waitEvent(t, capture.events)
	if updated.Fingerprint != first.Fingerprint {
		t.Fatalf("fingerprint changed: %s != %s", updated.Fingerprint, first.Fingerprint)
	}
	if updated.Count != 3 {
		t.Fatalf("updated count = %d, want 3", updated.Count)
	}
}

func TestEventInputNodeEventHasNoNamespace(t *testing.T) {
	event := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "k8s-worker1.free-disk",
			Namespace: "default",
		},
		Type:   corev1.EventTypeWarning,
		Reason: "FreeDiskSpaceFailed",
		InvolvedObject: corev1.ObjectReference{
			Kind: "Node",
			Name: "k8s-worker1",
		},
	}
	input := eventInput(context.Background(), store.Target{ID: "tgt-business"}, event, nil, nil)
	if input.Namespace != "" {
		t.Fatalf("node event namespace = %q, want empty", input.Namespace)
	}
	if input.Node != "k8s-worker1" {
		t.Fatalf("node event node = %q, want k8s-worker1", input.Node)
	}
}

func waitEvent(t *testing.T, events <-chan store.AlertInput) store.AlertInput {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event")
		return store.AlertInput{}
	}
}
