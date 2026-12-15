package kube

import (
	"context"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	defaultConvergenceTimeout = 2 * time.Minute
	defaultConvergencePoll    = 2 * time.Second
)

// Clock is the small part of time the rollout waiter needs. Tests advance it
// explicitly instead of sleeping.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time                                { return time.Now() }
func (systemClock) After(duration time.Duration) <-chan time.Time { return time.After(duration) }

type convergenceSettings struct {
	clock        Clock
	timeout      time.Duration
	pollInterval time.Duration
}

// ConvergenceError describes a rollout that did not converge before the
// deadline. It deliberately carries the observed replica counts and the
// individual pods that are still not ready.
type ConvergenceError struct {
	Kind      string
	Namespace string
	Name      string
	Timeout   time.Duration
	Desired   int32
	Updated   int32
	Available int32
	Reason    string
	StuckPods []map[string]string
}

func (err *ConvergenceError) Error() string {
	if err == nil {
		return ""
	}
	var message strings.Builder
	fmt.Fprintf(
		&message,
		"%s %s/%s 滚动更新未在 %s 内收敛：期望 %d 个副本，已更新 %d，可用 %d",
		err.Kind, err.Namespace, err.Name, err.Timeout, err.Desired, err.Updated, err.Available,
	)
	if err.Reason != "" {
		message.WriteString("；原因：" + err.Reason)
	}
	if len(err.StuckPods) > 0 {
		parts := make([]string, 0, len(err.StuckPods))
		for _, pod := range err.StuckPods {
			description := pod["name"]
			if pod["reason"] != "" {
				description += "（" + pod["reason"] + "）"
			}
			parts = append(parts, description)
		}
		message.WriteString("；卡在 Pod " + strings.Join(parts, "、"))
	}
	return message.String()
}

func (err *ConvergenceError) Summary() string {
	return fmt.Sprintf("%s %s/%s 滚动更新未收敛", err.Kind, err.Namespace, err.Name)
}

func (err *ConvergenceError) Detail() map[string]any {
	return map[string]any{
		"convergence_status": "stuck",
		"kind":               err.Kind,
		"namespace":          err.Namespace,
		"workload":           err.Name,
		"desired_replicas":   err.Desired,
		"updated_replicas":   err.Updated,
		"available_replicas": err.Available,
		"reason":             err.Reason,
		"stuck_pods":         err.StuckPods,
		"timeout":            err.Timeout.String(),
	}
}

func (e *KubernetesOperationExecutor) convergence() convergenceSettings {
	settings := convergenceSettings{
		clock:        e.clock,
		timeout:      e.convergenceTimeout,
		pollInterval: e.convergencePoll,
	}
	if settings.clock == nil {
		settings.clock = systemClock{}
	}
	if settings.timeout <= 0 {
		settings.timeout = defaultConvergenceTimeout
	}
	if settings.pollInterval <= 0 {
		settings.pollInterval = defaultConvergencePoll
	}
	return settings
}

func (e *KubernetesOperationExecutor) waitForRollout(
	ctx context.Context,
	client kubernetes.Interface,
	kind string,
	namespace string,
	name string,
) error {
	settings := e.convergence()
	deadline := settings.clock.Now().Add(settings.timeout)
	var last *ConvergenceError
	for {
		state, converged, err := rolloutState(ctx, client, kind, namespace, name, e.stuckPods)
		if err != nil {
			return err
		}
		if converged {
			return nil
		}
		last = &ConvergenceError{
			Kind: kind, Namespace: namespace, Name: name, Timeout: settings.timeout,
			Desired: state.desired, Updated: state.updated, Available: state.available,
			Reason: state.reason, StuckPods: state.stuckPods,
		}
		if !settings.clock.Now().Before(deadline) {
			return last
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-settings.clock.After(settings.pollInterval):
		}
	}
}

type rolloutSnapshot struct {
	desired   int32
	updated   int32
	available int32
	reason    string
	stuckPods []map[string]string
}

func rolloutState(
	ctx context.Context,
	client kubernetes.Interface,
	kind string,
	namespace string,
	name string,
	stuckPods func(context.Context, kubernetes.Interface, string, string, *metav1.LabelSelector) []map[string]string,
) (rolloutSnapshot, bool, error) {
	switch kind {
	case "Deployment":
		deployment, err := client.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return rolloutSnapshot{}, false, err
		}
		desired := int32(1)
		if deployment.Spec.Replicas != nil {
			desired = *deployment.Spec.Replicas
		}
		state := rolloutSnapshot{
			desired:   desired,
			updated:   deployment.Status.UpdatedReplicas,
			available: deployment.Status.AvailableReplicas,
			reason:    workloadProgressReason(deployment.Status.Conditions),
		}
		converged := deployment.Status.ObservedGeneration >= deployment.Generation &&
			deployment.Status.UpdatedReplicas >= desired &&
			deployment.Status.AvailableReplicas >= desired &&
			state.reason == ""
		if !converged {
			state.stuckPods = stuckPods(ctx, client, namespace, "Deployment", deployment.Spec.Selector)
		}
		return state, converged, nil
	case "StatefulSet":
		statefulSet, err := client.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return rolloutSnapshot{}, false, err
		}
		desired := int32(1)
		if statefulSet.Spec.Replicas != nil {
			desired = *statefulSet.Spec.Replicas
		}
		revisionReady := statefulSet.Status.UpdateRevision == "" ||
			statefulSet.Status.CurrentRevision == statefulSet.Status.UpdateRevision
		state := rolloutSnapshot{
			desired:   desired,
			updated:   statefulSet.Status.UpdatedReplicas,
			available: statefulSet.Status.AvailableReplicas,
		}
		converged := statefulSet.Status.ObservedGeneration >= statefulSet.Generation &&
			statefulSet.Status.UpdatedReplicas >= desired &&
			statefulSet.Status.AvailableReplicas >= desired &&
			revisionReady
		if !converged {
			state.stuckPods = stuckPods(ctx, client, namespace, "StatefulSet", statefulSet.Spec.Selector)
		}
		return state, converged, nil
	case "DaemonSet":
		daemonSet, err := client.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return rolloutSnapshot{}, false, err
		}
		desired := daemonSet.Status.DesiredNumberScheduled
		state := rolloutSnapshot{
			desired:   desired,
			updated:   daemonSet.Status.UpdatedNumberScheduled,
			available: daemonSet.Status.NumberAvailable,
		}
		converged := daemonSet.Status.ObservedGeneration >= daemonSet.Generation &&
			daemonSet.Status.UpdatedNumberScheduled >= desired &&
			daemonSet.Status.NumberAvailable >= desired
		if !converged {
			state.stuckPods = stuckPods(ctx, client, namespace, "DaemonSet", daemonSet.Spec.Selector)
		}
		return state, converged, nil
	default:
		return rolloutSnapshot{}, false, fmt.Errorf("等待收敛不支持 kind %s", kind)
	}
}

func workloadProgressReason(conditions []appsv1.DeploymentCondition) string {
	for _, condition := range conditions {
		if condition.Type == appsv1.DeploymentProgressing &&
			condition.Status == corev1.ConditionFalse &&
			condition.Reason == "ProgressDeadlineExceeded" {
			return "ProgressDeadlineExceeded"
		}
	}
	return ""
}

func (e *KubernetesOperationExecutor) stuckPods(
	ctx context.Context,
	client kubernetes.Interface,
	namespace string,
	kind string,
	selector *metav1.LabelSelector,
) []map[string]string {
	if selector == nil {
		return nil
	}
	selectorText, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return nil
	}
	pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selectorText.String()})
	if err != nil {
		return nil
	}
	stuck := make([]map[string]string, 0)
	for _, pod := range pods.Items {
		reason := podNotReadyReason(pod)
		if reason == "" {
			continue
		}
		stuck = append(stuck, map[string]string{
			"name": pod.Name, "reason": reason, "phase": string(pod.Status.Phase),
		})
		if len(stuck) >= 5 {
			break
		}
	}
	return stuck
}

func podNotReadyReason(pod corev1.Pod) string {
	if pod.DeletionTimestamp != nil {
		return "正在删除"
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			return ""
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.State.Waiting != nil {
			reason := status.State.Waiting.Reason
			if reason == "" {
				reason = "等待容器启动"
			}
			if status.State.Waiting.Message != "" {
				reason += "：" + status.State.Waiting.Message
			}
			return reason
		}
		if status.State.Terminated != nil && status.State.Terminated.ExitCode != 0 {
			return fmt.Sprintf("容器退出码 %d", status.State.Terminated.ExitCode)
		}
	}
	if pod.Status.Phase != "" {
		return "Pod 未就绪（" + string(pod.Status.Phase) + "）"
	}
	return "Pod 未就绪"
}
