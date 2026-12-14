package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	klabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/tools/cache"

	"k8s-platform/internal/store"
)

type ChangeRecorder interface {
	RecordChange(ctx context.Context, input store.ChangeInput) (store.ChangeEvent, error)
	DeleteChangeEventsBefore(ctx context.Context, before time.Time) (int, error)
}

// ChangeWatcher observes workload, config, HPA and node changes and records only
// compact summaries. It is deliberately independent from the warning-event
// signal path: changes are incident context, never signals.
type ChangeWatcher struct {
	clients  ClientProvider
	recorder ChangeRecorder
	logger   *slog.Logger
}

func NewChangeWatcher(clients ClientProvider, recorder ChangeRecorder, logger *slog.Logger) *ChangeWatcher {
	if logger == nil {
		logger = slog.Default()
	}
	return &ChangeWatcher{clients: clients, recorder: recorder, logger: logger}
}

func (w *ChangeWatcher) Run(ctx context.Context, target store.Target) error {
	if target.Kind != "cluster" || strings.TrimSpace(target.KubeconfigPath) == "" || w.recorder == nil {
		return nil
	}
	w.prune(ctx, target)
	client, err := w.clients.Client(target.KubeconfigPath, target.KubeContext)
	if err != nil {
		return err
	}
	factory := informers.NewSharedInformerFactory(client, 0)
	var synced atomic.Bool
	handleUpdate := func(kind, objectKind, namespace, name string, summary string, labels map[string]string, actor string) {
		if !synced.Load() || summary == "" {
			return
		}
		w.record(ctx, target, kind, objectKind, namespace, name, "updated", summary, labels, actor, "")
	}
	handleAdd := func(kind, objectKind, namespace, name, summary string, labels map[string]string, actor string) {
		if !synced.Load() || summary == "" {
			return
		}
		w.record(ctx, target, kind, objectKind, namespace, name, "created", summary, labels, actor, "")
	}
	handleDelete := func(kind, objectKind, namespace, name string, labels map[string]string, actor string) {
		if !synced.Load() {
			return
		}
		w.record(ctx, target, kind, objectKind, namespace, name, "deleted", objectKind+" 被删除", labels, actor, "")
	}

	deployments := factory.Apps().V1().Deployments().Informer()
	deploymentLister := factory.Apps().V1().Deployments().Lister()
	if _, err := deployments.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			value, ok := obj.(*appsv1.Deployment)
			if !ok || !watchNamespace(value.Namespace) {
				return
			}
			handleAdd("workload", "Deployment", value.Namespace, value.Name, workloadAddedSummary(value.Spec.Template, value.Spec.Replicas), workloadLabels(value.Labels), objectActor(value))
		},
		UpdateFunc: func(oldObj, newObj any) {
			oldValue, oldOK := oldObj.(*appsv1.Deployment)
			newValue, newOK := newObj.(*appsv1.Deployment)
			if !oldOK || !newOK || !watchNamespace(newValue.Namespace) {
				return
			}
			if summary := deploymentSummary(oldValue, newValue); summary != "" {
				handleUpdate("workload", "Deployment", newValue.Namespace, newValue.Name, summary, workloadLabels(newValue.Labels), objectActor(newValue))
			}
		},
		DeleteFunc: func(obj any) {
			if value, ok := obj.(*appsv1.Deployment); ok && watchNamespace(value.Namespace) {
				handleDelete("workload", "Deployment", value.Namespace, value.Name, workloadLabels(value.Labels), "")
			}
		},
	}); err != nil {
		return fmt.Errorf("watch deployments: %w", err)
	}

	statefulSets := factory.Apps().V1().StatefulSets().Informer()
	statefulSetLister := factory.Apps().V1().StatefulSets().Lister()
	if _, err := statefulSets.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			value, ok := obj.(*appsv1.StatefulSet)
			if !ok || !watchNamespace(value.Namespace) {
				return
			}
			handleAdd("workload", "StatefulSet", value.Namespace, value.Name, workloadAddedSummary(value.Spec.Template, value.Spec.Replicas), workloadLabels(value.Labels), objectActor(value))
		},
		UpdateFunc: func(oldObj, newObj any) {
			oldValue, oldOK := oldObj.(*appsv1.StatefulSet)
			newValue, newOK := newObj.(*appsv1.StatefulSet)
			if !oldOK || !newOK || !watchNamespace(newValue.Namespace) {
				return
			}
			if summary := statefulSetSummary(oldValue, newValue); summary != "" {
				handleUpdate("workload", "StatefulSet", newValue.Namespace, newValue.Name, summary, workloadLabels(newValue.Labels), objectActor(newValue))
			}
		},
		DeleteFunc: func(obj any) {
			if value, ok := obj.(*appsv1.StatefulSet); ok && watchNamespace(value.Namespace) {
				handleDelete("workload", "StatefulSet", value.Namespace, value.Name, workloadLabels(value.Labels), "")
			}
		},
	}); err != nil {
		return fmt.Errorf("watch statefulsets: %w", err)
	}

	referencingWorkloads := func(namespace, name string) []string {
		found := map[string]struct{}{}
		if values, err := deploymentLister.Deployments(namespace).List(klabels.Everything()); err == nil {
			for _, value := range values {
				if podTemplateReferencesConfigMap(value.Spec.Template, name) {
					found[value.Name] = struct{}{}
				}
			}
		}
		if values, err := statefulSetLister.StatefulSets(namespace).List(klabels.Everything()); err == nil {
			for _, value := range values {
				if podTemplateReferencesConfigMap(value.Spec.Template, name) {
					found[value.Name] = struct{}{}
				}
			}
		}
		result := make([]string, 0, len(found))
		for workload := range found {
			result = append(result, workload)
		}
		sort.Strings(result)
		return result
	}
	recordConfigMapChange := func(changeType, namespace, name, summary, actor string) {
		if !synced.Load() {
			return
		}
		workloads := referencingWorkloads(namespace, name)
		if len(workloads) == 0 {
			w.record(ctx, target, "config", "ConfigMap", namespace, name, changeType, summary, nil, actor, "")
			return
		}
		for _, workload := range workloads {
			w.record(ctx, target, "config", "ConfigMap", namespace, name, changeType, summary,
				map[string]string{"workload": workload}, actor, "")
		}
	}

	configMaps := factory.Core().V1().ConfigMaps().Informer()
	if _, err := configMaps.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			value, ok := obj.(*corev1.ConfigMap)
			if !ok || !watchNamespace(value.Namespace) || isSystemConfigMap(value) {
				return
			}
			recordConfigMapChange("created", value.Namespace, value.Name, configMapSummary(nil, value), objectActor(value))
		},
		UpdateFunc: func(oldObj, newObj any) {
			oldValue, oldOK := oldObj.(*corev1.ConfigMap)
			newValue, newOK := newObj.(*corev1.ConfigMap)
			if !oldOK || !newOK || !watchNamespace(newValue.Namespace) || isSystemConfigMap(newValue) {
				return
			}
			if summary := configMapSummary(oldValue, newValue); summary != "" {
				recordConfigMapChange("updated", newValue.Namespace, newValue.Name, summary, objectActor(newValue))
			}
		},
		DeleteFunc: func(obj any) {
			if value, ok := obj.(*corev1.ConfigMap); ok && watchNamespace(value.Namespace) && !isSystemConfigMap(value) {
				recordConfigMapChange("deleted", value.Namespace, value.Name, "ConfigMap 被删除", "")
			}
		},
	}); err != nil {
		return fmt.Errorf("watch configmaps: %w", err)
	}

	hpas := factory.Autoscaling().V2().HorizontalPodAutoscalers().Informer()
	if _, err := hpas.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			value, ok := obj.(*autoscalingv2.HorizontalPodAutoscaler)
			if !ok || !watchNamespace(value.Namespace) {
				return
			}
			handleAdd("hpa", "HorizontalPodAutoscaler", value.Namespace, value.Name, hpaSummary(nil, value), hpaLabels(value), objectActor(value))
		},
		UpdateFunc: func(oldObj, newObj any) {
			oldValue, oldOK := oldObj.(*autoscalingv2.HorizontalPodAutoscaler)
			newValue, newOK := newObj.(*autoscalingv2.HorizontalPodAutoscaler)
			if !oldOK || !newOK || !watchNamespace(newValue.Namespace) {
				return
			}
			if summary := hpaSummary(oldValue, newValue); summary != "" {
				handleUpdate("hpa", "HorizontalPodAutoscaler", newValue.Namespace, newValue.Name, summary, hpaLabels(newValue), objectActor(newValue))
			}
		},
		DeleteFunc: func(obj any) {
			if value, ok := obj.(*autoscalingv2.HorizontalPodAutoscaler); ok && watchNamespace(value.Namespace) {
				handleDelete("hpa", "HorizontalPodAutoscaler", value.Namespace, value.Name, hpaLabels(value), "")
			}
		},
	}); err != nil {
		return fmt.Errorf("watch hpas: %w", err)
	}

	nodes := factory.Core().V1().Nodes().Informer()
	if _, err := nodes.AddEventHandler(cache.ResourceEventHandlerFuncs{
		UpdateFunc: func(oldObj, newObj any) {
			oldValue, oldOK := oldObj.(*corev1.Node)
			newValue, newOK := newObj.(*corev1.Node)
			if !oldOK || !newOK {
				return
			}
			if summary := nodeSummary(oldValue, newValue); summary != "" {
				handleUpdate("node", "Node", "", newValue.Name, summary, nil, objectActor(newValue))
			}
		},
	}); err != nil {
		return fmt.Errorf("watch nodes: %w", err)
	}

	factory.Start(ctx.Done())
	if !cache.WaitForCacheSync(
		ctx.Done(),
		deployments.HasSynced,
		statefulSets.HasSynced,
		configMaps.HasSynced,
		hpas.HasSynced,
		nodes.HasSynced,
	) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("change informers did not sync")
	}
	synced.Store(true)
	w.logger.Info("kubernetes change informers synced", "target", target.Name)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			w.prune(ctx, target)
		}
	}
}

func (w *ChangeWatcher) prune(ctx context.Context, target store.Target) {
	if _, err := w.recorder.DeleteChangeEventsBefore(ctx, time.Now().UTC().Add(-30*24*time.Hour)); err != nil {
		w.logger.Warn("prune change events failed", "target", target.Name, "error", err)
	}
}

func (w *ChangeWatcher) record(
	ctx context.Context,
	target store.Target,
	kind, objectKind, namespace, name, changeType, summary string,
	labels map[string]string,
	actor string,
	rawRef string,
) {
	occurredAt := time.Now().UTC()
	workload := ""
	if labels != nil {
		workload = labels["workload"]
	}
	id := changeID(target.ID, kind, objectKind, namespace, name, changeType, workload, occurredAt, summary)
	if _, err := w.recorder.RecordChange(ctx, store.ChangeInput{
		ID:         id,
		TargetID:   target.ID,
		Kind:       kind,
		ObjectKind: objectKind,
		Namespace:  namespace,
		Name:       name,
		ChangeType: changeType,
		Summary:    summary,
		Actor:      strings.TrimSpace(actor),
		OccurredAt: occurredAt,
		Labels:     labels,
		RawRef:     rawRef,
	}); err != nil {
		w.logger.Warn("record change failed",
			"target", target.Name,
			"kind", kind,
			"namespace", namespace,
			"name", name,
			"error", err,
		)
	}
}

func watchNamespace(namespace string) bool {
	return strings.TrimSpace(namespace) != ""
}

func objectActor(meta metav1.Object) string {
	if meta == nil {
		return ""
	}
	best := ""
	var bestAt time.Time
	for _, field := range meta.GetManagedFields() {
		if strings.EqualFold(strings.TrimSpace(field.Subresource), "status") {
			continue
		}
		manager := strings.TrimSpace(field.Manager)
		if manager == "" {
			continue
		}
		at := time.Time{}
		if field.Time != nil {
			at = field.Time.Time.UTC()
		}
		if best == "" || at.After(bestAt) || (at.Equal(bestAt) && manager < best) {
			best = manager
			bestAt = at
		}
	}
	return best
}

func podTemplateReferencesConfigMap(template corev1.PodTemplateSpec, name string) bool {
	for _, volume := range template.Spec.Volumes {
		if volume.ConfigMap != nil && volume.ConfigMap.Name == name {
			return true
		}
	}
	containers := make([]corev1.Container, 0, len(template.Spec.InitContainers)+len(template.Spec.Containers))
	containers = append(containers, template.Spec.InitContainers...)
	containers = append(containers, template.Spec.Containers...)
	for _, container := range containers {
		for _, source := range container.EnvFrom {
			if source.ConfigMapRef != nil && source.ConfigMapRef.Name == name {
				return true
			}
		}
		for _, env := range container.Env {
			if env.ValueFrom != nil && env.ValueFrom.ConfigMapKeyRef != nil && env.ValueFrom.ConfigMapKeyRef.Name == name {
				return true
			}
		}
	}
	return false
}

func isSystemConfigMap(value *corev1.ConfigMap) bool {
	if value == nil {
		return true
	}
	if value.Name == "kube-root-ca.crt" {
		return true
	}
	return strings.HasPrefix(value.Name, "kube-")
}

func workloadLabels(labels map[string]string) map[string]string {
	result := make(map[string]string, len(labels)+1)
	for key, value := range labels {
		result[key] = value
	}
	if workload := firstNonEmpty(labels["app.kubernetes.io/name"], labels["app"]); workload != "" {
		result["workload"] = workload
	}
	return result
}

func changeID(parts ...any) string {
	text := fmt.Sprint(parts...)
	sum := sha256.Sum256([]byte(text))
	return "chg-" + hex.EncodeToString(sum[:12])
}

func workloadAddedSummary(template corev1.PodTemplateSpec, replicas *int32) string {
	images := containerImages(template)
	parts := make([]string, 0, len(images)+1)
	if replicas != nil {
		parts = append(parts, fmt.Sprintf("副本 %d", *replicas))
	}
	for _, value := range images {
		parts = append(parts, "镜像 "+value)
	}
	return strings.Join(parts, "；")
}

func deploymentSummary(oldValue, newValue *appsv1.Deployment) string {
	parts := make([]string, 0, 4)
	if replicas := replicasChange(oldValue.Spec.Replicas, newValue.Spec.Replicas); replicas != "" {
		parts = append(parts, replicas)
	}
	parts = append(parts, templateChangeSummary(oldValue.Spec.Template, newValue.Spec.Template)...)
	return strings.Join(parts, "；")
}

func statefulSetSummary(oldValue, newValue *appsv1.StatefulSet) string {
	parts := make([]string, 0, 4)
	if replicas := replicasChange(oldValue.Spec.Replicas, newValue.Spec.Replicas); replicas != "" {
		parts = append(parts, replicas)
	}
	parts = append(parts, templateChangeSummary(oldValue.Spec.Template, newValue.Spec.Template)...)
	return strings.Join(parts, "；")
}

func replicasChange(oldValue, newValue *int32) string {
	oldReplicas := int32(0)
	newReplicas := int32(0)
	if oldValue != nil {
		oldReplicas = *oldValue
	}
	if newValue != nil {
		newReplicas = *newValue
	}
	if oldReplicas == newReplicas {
		return ""
	}
	return fmt.Sprintf("副本 %d -> %d", oldReplicas, newReplicas)
}

func templateChangeSummary(oldTemplate, newTemplate corev1.PodTemplateSpec) []string {
	parts := make([]string, 0, 4)
	if !reflect.DeepEqual(oldTemplate.Annotations, newTemplate.Annotations) {
		parts = append(parts, "Pod 模板注解变更")
	}
	if !reflect.DeepEqual(oldTemplate.Spec.Volumes, newTemplate.Spec.Volumes) {
		parts = append(parts, "卷配置变更")
	}
	oldContainers := containersByName(oldTemplate.Spec.Containers)
	newContainers := containersByName(newTemplate.Spec.Containers)
	names := make([]string, 0, len(newContainers))
	for name := range newContainers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		oldContainer, existed := oldContainers[name]
		newContainer := newContainers[name]
		if !existed {
			parts = append(parts, "新增容器 "+name)
			continue
		}
		if oldContainer.Image != newContainer.Image {
			parts = append(parts, fmt.Sprintf("镜像 %s: %s -> %s", name, oldContainer.Image, newContainer.Image))
		}
		if !reflect.DeepEqual(oldContainer.Env, newContainer.Env) {
			parts = append(parts, "环境变量 "+name+" 变更")
		}
		if !reflect.DeepEqual(oldContainer.EnvFrom, newContainer.EnvFrom) {
			parts = append(parts, "配置引用 "+name+" 变更")
		}
		if !reflect.DeepEqual(oldContainer.Resources, newContainer.Resources) {
			parts = append(parts, "资源限制 "+name+" 变更")
		}
		if !reflect.DeepEqual(oldContainer.Command, newContainer.Command) || !reflect.DeepEqual(oldContainer.Args, newContainer.Args) {
			parts = append(parts, "启动命令 "+name+" 变更")
		}
	}
	for name := range oldContainers {
		if _, ok := newContainers[name]; !ok {
			parts = append(parts, "删除容器 "+name)
		}
	}
	if len(parts) > 4 {
		parts = parts[:4]
	}
	return parts
}

func containersByName(containers []corev1.Container) map[string]corev1.Container {
	result := make(map[string]corev1.Container, len(containers))
	for _, container := range containers {
		result[container.Name] = container
	}
	return result
}

func containerImages(template corev1.PodTemplateSpec) []string {
	images := make([]string, 0, len(template.Spec.Containers))
	for _, container := range template.Spec.Containers {
		images = append(images, container.Name+"="+container.Image)
	}
	return images
}

func configMapSummary(oldValue, newValue *corev1.ConfigMap) string {
	if newValue == nil {
		return ""
	}
	if oldValue == nil {
		return fmt.Sprintf("创建 %d 个数据键", len(newValue.Data))
	}
	oldKeys := sortedMapKeys(oldValue.Data)
	newKeys := sortedMapKeys(newValue.Data)
	if reflect.DeepEqual(oldKeys, newKeys) && reflect.DeepEqual(oldValue.Data, newValue.Data) && reflect.DeepEqual(oldValue.BinaryData, newValue.BinaryData) {
		return ""
	}
	added, removed, changed := diffKeys(oldValue.Data, newValue.Data)
	parts := make([]string, 0, 3)
	if len(added) > 0 {
		parts = append(parts, "新增键 "+strings.Join(limitStrings(added, 5), ","))
	}
	if len(removed) > 0 {
		parts = append(parts, "删除键 "+strings.Join(limitStrings(removed, 5), ","))
	}
	if len(changed) > 0 {
		parts = append(parts, "修改键 "+strings.Join(limitStrings(changed, 5), ","))
	}
	if len(parts) == 0 {
		parts = append(parts, "二进制数据变更")
	}
	return strings.Join(parts, "；")
}

func hpaSummary(oldValue, newValue *autoscalingv2.HorizontalPodAutoscaler) string {
	if newValue == nil {
		return ""
	}
	if oldValue == nil {
		return fmt.Sprintf("副本范围 %d-%d，%d 个指标", int32Value(newValue.Spec.MinReplicas), newValue.Spec.MaxReplicas, len(newValue.Spec.Metrics))
	}
	parts := make([]string, 0, 3)
	if int32Value(oldValue.Spec.MinReplicas) != int32Value(newValue.Spec.MinReplicas) || oldValue.Spec.MaxReplicas != newValue.Spec.MaxReplicas {
		parts = append(parts, fmt.Sprintf("副本范围 %d-%d -> %d-%d",
			int32Value(oldValue.Spec.MinReplicas), oldValue.Spec.MaxReplicas,
			int32Value(newValue.Spec.MinReplicas), newValue.Spec.MaxReplicas))
	}
	if !reflect.DeepEqual(oldValue.Spec.Metrics, newValue.Spec.Metrics) {
		parts = append(parts, "扩缩容指标变更")
	}
	if !reflect.DeepEqual(oldValue.Spec.Behavior, newValue.Spec.Behavior) {
		parts = append(parts, "扩缩容行为变更")
	}
	return strings.Join(parts, "；")
}

func hpaLabels(value *autoscalingv2.HorizontalPodAutoscaler) map[string]string {
	if value == nil {
		return nil
	}
	labels := make(map[string]string)
	if workload := strings.TrimSpace(value.Spec.ScaleTargetRef.Name); workload != "" {
		labels["workload"] = workload
	}
	return labels
}

func nodeSummary(oldValue, newValue *corev1.Node) string {
	parts := make([]string, 0, 3)
	oldReady := nodeReady(oldValue)
	newReady := nodeReady(newValue)
	if oldReady != newReady {
		parts = append(parts, fmt.Sprintf("Ready %s -> %s", oldReady, newReady))
	}
	if oldValue.Spec.Unschedulable != newValue.Spec.Unschedulable {
		parts = append(parts, fmt.Sprintf("可调度 %t -> %t", !oldValue.Spec.Unschedulable, !newValue.Spec.Unschedulable))
	}
	if !reflect.DeepEqual(oldValue.Spec.Taints, newValue.Spec.Taints) {
		parts = append(parts, fmt.Sprintf("污点 %d -> %d", len(oldValue.Spec.Taints), len(newValue.Spec.Taints)))
	}
	return strings.Join(parts, "；")
}

func nodeReady(node *corev1.Node) string {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return string(condition.Status)
		}
	}
	return "Unknown"
}

func int32Value(value *int32) int32 {
	if value == nil {
		return 0
	}
	return *value
}

func sortedMapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func diffKeys(oldValues, newValues map[string]string) (added, removed, changed []string) {
	for key, value := range newValues {
		oldValue, ok := oldValues[key]
		switch {
		case !ok:
			added = append(added, key)
		case oldValue != value:
			changed = append(changed, key)
		}
	}
	for key := range oldValues {
		if _, ok := newValues[key]; !ok {
			removed = append(removed, key)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	return added, removed, changed
}

func limitStrings(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}

func changeKindForObject(kind string, namespace string) string {
	switch kind {
	case "Node":
		return "node"
	case "ConfigMap", "Secret":
		if watchNamespace(namespace) {
			return "config"
		}
	case "HorizontalPodAutoscaler":
		if watchNamespace(namespace) {
			return "hpa"
		}
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob":
		if watchNamespace(namespace) {
			return "workload"
		}
	}
	return "event"
}

func changeActor(event *corev1.Event) string {
	if event == nil {
		return ""
	}
	return firstNonEmpty(strings.TrimSpace(event.ReportingController), strings.TrimSpace(event.Source.Component))
}

func eventChangeSummary(event *corev1.Event) string {
	if event == nil {
		return ""
	}
	reason := strings.TrimSpace(event.Reason)
	message := strings.TrimSpace(event.Message)
	if reason == "" {
		reason = "Normal"
	}
	if message == "" {
		return reason
	}
	return reason + "：" + message
}

func eventChangeOccurredAt(event *corev1.Event) time.Time {
	if event == nil {
		return time.Now().UTC()
	}
	if !event.LastTimestamp.Time.IsZero() {
		return event.LastTimestamp.UTC()
	}
	if !event.EventTime.Time.IsZero() {
		return event.EventTime.UTC()
	}
	if !event.CreationTimestamp.Time.IsZero() {
		return event.CreationTimestamp.UTC()
	}
	return time.Now().UTC()
}

var normalChangeReasons = map[string]struct{}{
	"ScalingReplicaSet":         {},
	"SuccessfulCreate":          {},
	"SuccessfulDelete":          {},
	"SuccessfulRescale":         {},
	"Killing":                   {},
	"Scheduled":                 {},
	"Created":                   {},
	"Started":                   {},
	"NodeReady":                 {},
	"NodeNotReady":              {},
	"Rebooted":                  {},
	"RegisteredNode":            {},
	"NodeHasInsufficientMemory": {},
}

func isChangeClue(event *corev1.Event) bool {
	if event == nil || event.Type != corev1.EventTypeNormal {
		return false
	}
	_, ok := normalChangeReasons[strings.TrimSpace(event.Reason)]
	return ok
}

func eventChangeLabels(event *corev1.Event) map[string]string {
	if event == nil {
		return nil
	}
	labels := make(map[string]string, len(event.Labels)+3)
	for key, value := range event.Labels {
		labels[key] = value
	}
	labels["event_reason"] = event.Reason
	labels["involved_kind"] = event.InvolvedObject.Kind
	labels["involved_name"] = event.InvolvedObject.Name
	return labels
}

func changeEventInput(target store.Target, event *corev1.Event) store.ChangeInput {
	namespace := event.InvolvedObject.Namespace
	if namespace == "" && event.InvolvedObject.Kind != "Node" {
		namespace = event.Namespace
	}
	id := string(event.UID)
	if strings.TrimSpace(id) == "" {
		id = changeID(target.ID, event.InvolvedObject.Kind, namespace, event.InvolvedObject.Name, event.Reason, eventChangeOccurredAt(event))
	}
	return store.ChangeInput{
		ID:         "chg-evt-" + id,
		TargetID:   target.ID,
		Kind:       changeKindForObject(event.InvolvedObject.Kind, namespace),
		ObjectKind: event.InvolvedObject.Kind,
		Namespace:  namespace,
		Name:       event.InvolvedObject.Name,
		ChangeType: "event",
		Summary:    eventChangeSummary(event),
		Actor:      changeActor(event),
		OccurredAt: eventChangeOccurredAt(event),
		Labels:     eventChangeLabels(event),
		RawRef:     string(event.UID),
	}
}

func isWatchedEventChange(event *corev1.Event) bool {
	if !isChangeClue(event) {
		return false
	}
	namespace := event.InvolvedObject.Namespace
	if namespace == "" && event.InvolvedObject.Kind != "Node" {
		namespace = event.Namespace
	}
	return event.InvolvedObject.Kind == "Node" || watchNamespace(namespace)
}
