package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/store"
)

type EventSink interface {
	SubmitEvent(ctx context.Context, signal convergence.EventSignal) (store.AlertIngest, error)
}

type EventWatcher struct {
	clients  ClientProvider
	resolver *PodResolver
	sink     EventSink
	changes  ChangeRecorder
	logger   *slog.Logger
	lookback time.Duration
}

func NewEventWatcher(
	clients ClientProvider,
	resolver *PodResolver,
	sink EventSink,
	logger *slog.Logger,
	options ...func(*EventWatcher),
) *EventWatcher {
	if logger == nil {
		logger = slog.Default()
	}
	watcher := &EventWatcher{
		clients:  clients,
		resolver: resolver,
		sink:     sink,
		logger:   logger,
		lookback: 15 * time.Minute,
	}
	for _, option := range options {
		if option != nil {
			option(watcher)
		}
	}
	return watcher
}

func WithEventLookback(lookback time.Duration) func(*EventWatcher) {
	return func(watcher *EventWatcher) {
		watcher.lookback = lookback
	}
}

func WithChangeRecorder(recorder ChangeRecorder) func(*EventWatcher) {
	return func(watcher *EventWatcher) {
		watcher.changes = recorder
	}
}

func (w *EventWatcher) Clients() ClientProvider {
	return w.clients
}

func (w *EventWatcher) Run(ctx context.Context, target store.Target) error {
	if target.Kind != "cluster" || strings.TrimSpace(target.KubeconfigPath) == "" {
		return nil
	}
	client, err := w.clients.Client(target.KubeconfigPath, target.KubeContext)
	if err != nil {
		return err
	}
	informer := newEventInformer(ctx, client)
	cutoff := time.Now().UTC().Add(-w.lookback)
	if _, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			w.handle(ctx, target, obj, cutoff)
		},
		UpdateFunc: func(_, obj any) {
			w.handle(ctx, target, obj, cutoff)
		},
	}); err != nil {
		return fmt.Errorf("register event handler: %w", err)
	}

	go informer.Run(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), informer.HasSynced) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("event informer did not sync")
	}
	w.logger.Info("kubernetes event informer synced", "target", target.Name)
	<-ctx.Done()
	return nil
}

func newEventInformer(ctx context.Context, client kubernetes.Interface) cache.SharedIndexInformer {
	listWatch := &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, options metav1.ListOptions) (runtime.Object, error) {
			return client.CoreV1().Events(metav1.NamespaceAll).List(ctx, options)
		},
		WatchFuncWithContext: func(ctx context.Context, options metav1.ListOptions) (watch.Interface, error) {
			return client.CoreV1().Events(metav1.NamespaceAll).Watch(ctx, options)
		},
	}
	return cache.NewSharedIndexInformer(
		listWatch,
		&corev1.Event{},
		5*time.Minute,
		cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc},
	)
}

func (w *EventWatcher) handle(ctx context.Context, target store.Target, obj any, cutoff time.Time) {
	event, ok := obj.(*corev1.Event)
	if !ok || event == nil {
		return
	}
	if w.lookback > 0 && eventLastSeen(event).Before(cutoff) {
		return
	}
	if event.Type != corev1.EventTypeWarning {
		if w.changes != nil && isWatchedEventChange(event) {
			if _, err := w.changes.RecordChange(ctx, changeEventInput(target, event)); err != nil {
				w.logger.Warn("record normal event change clue failed",
					"target", target.Name,
					"namespace", event.Namespace,
					"event", event.Reason,
					"error", err,
				)
			}
		}
		return
	}
	input := eventInput(ctx, target, event, w.resolver, w.logger)
	if _, err := w.sink.SubmitEvent(ctx, convergence.NewEventSignal(input)); err != nil {
		w.logger.Warn("ingest kubernetes warning event failed",
			"target", target.Name,
			"namespace", input.Namespace,
			"event", input.Name,
			"error", err,
		)
	}
}

func eventInput(
	ctx context.Context,
	target store.Target,
	event *corev1.Event,
	resolver *PodResolver,
	logger *slog.Logger,
) store.AlertInput {
	involved := event.InvolvedObject
	namespace := involved.Namespace
	if namespace == "" && involved.Kind != "Node" {
		namespace = event.Namespace
	}
	reason := strings.TrimSpace(event.Reason)
	if reason == "" {
		reason = "KubernetesWarning"
	}
	message := strings.TrimSpace(event.Message)
	if message == "" {
		message = reason
	}

	var metadata PodMetadata
	if involved.Kind == "Pod" && resolver != nil {
		resolved, err := resolver.Resolve(ctx, target.KubeconfigPath, namespace, involved.Name, target.KubeContext)
		if err != nil && logger != nil {
			logger.Warn("resolve event pod location failed",
				"target", target.Name,
				"namespace", namespace,
				"pod", involved.Name,
				"error", err,
			)
		}
		metadata = resolved
	}
	node := firstNonEmpty(metadata.Node, event.Labels["node"], event.Labels["kubernetes_node"])
	workload := firstNonEmpty(
		metadata.Workload,
		event.Labels["workload"],
		event.Labels["app.kubernetes.io/name"],
		event.Labels["app"],
	)
	if involved.Kind == "Node" {
		node = involved.Name
	}
	if workload == "" {
		switch involved.Kind {
		case "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob":
			workload = involved.Name
		}
	}
	pod := ""
	if involved.Kind == "Pod" {
		pod = involved.Name
	}

	firstSeen := firstEventTime(event.FirstTimestamp.Time, event.EventTime.Time, event.CreationTimestamp.Time)
	lastSeen := eventLastSeen(event)
	if lastSeen.Before(firstSeen) {
		lastSeen = firstSeen
	}
	count := int(event.Count)
	if event.Series != nil && int(event.Series.Count) > count {
		count = int(event.Series.Count)
	}
	if count < 1 {
		count = 1
	}

	labels := make(map[string]string, len(event.Labels)+4)
	for key, value := range event.Labels {
		labels[key] = value
	}
	labels["event_reason"] = reason
	labels["involved_kind"] = involved.Kind
	labels["involved_namespace"] = namespace
	labels["involved_name"] = involved.Name

	return store.AlertInput{
		Fingerprint: eventFingerprint(target.ID, event),
		Kind:        "event",
		Source:      "kubernetes",
		Count:       count,
		Name:        reason,
		Message:     message,
		Summary:     message,
		Severity:    eventSeverity(reason),
		Status:      "firing",
		Namespace:   namespace,
		Workload:    workload,
		Node:        node,
		Pod:         pod,
		TargetID:    target.ID,
		Labels:      labels,
		Annotations: map[string]string{},
		StartsAt:    firstSeen,
		LastSeen:    lastSeen,
		RawRef:      string(event.UID),
	}
}

func eventFingerprint(targetID string, event *corev1.Event) string {
	involved := event.InvolvedObject
	parts := []string{
		targetID,
		strings.TrimSpace(event.Reason),
		involved.APIVersion,
		involved.Kind,
		involved.Namespace,
		involved.Name,
		string(involved.UID),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return "event-" + hex.EncodeToString(sum[:])
}

func eventSeverity(reason string) string {
	lower := strings.ToLower(reason)
	switch {
	case strings.Contains(lower, "nodenotready"),
		strings.Contains(lower, "oomkill"),
		strings.Contains(lower, "evictionthresholdmet"):
		return "critical"
	default:
		return "warning"
	}
}

func firstEventTime(candidates ...time.Time) time.Time {
	for _, candidate := range candidates {
		if !candidate.IsZero() {
			return candidate.UTC()
		}
	}
	return time.Now().UTC()
}

func eventLastSeen(event *corev1.Event) time.Time {
	candidates := make([]time.Time, 0, 4)
	if event.Series != nil {
		candidates = append(candidates, event.Series.LastObservedTime.Time)
	}
	candidates = append(candidates,
		event.LastTimestamp.Time,
		event.EventTime.Time,
		event.CreationTimestamp.Time,
	)
	return firstEventTime(candidates...)
}
