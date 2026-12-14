package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	policyv1 "k8s.io/api/policy/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"k8s-platform/internal/operations"
)

type ExecutionRequest struct {
	Tool        string          `json:"tool"`
	Kubeconfig  string          `json:"kubeconfig"`
	KubeContext string          `json:"kube_context"`
	Params      json.RawMessage `json:"params"`
}

type ExecutionResult struct {
	Summary string         `json:"summary"`
	Detail  map[string]any `json:"detail,omitempty"`
}

type OperationExecutor interface {
	Execute(context.Context, ExecutionRequest) (ExecutionResult, error)
}

type KubernetesOperationExecutor struct {
	clients            *ClientFactory
	client             kubernetes.Interface
	clock              Clock
	convergenceTimeout time.Duration
	convergencePoll    time.Duration
}

func NewKubernetesOperationExecutor(clients *ClientFactory) *KubernetesOperationExecutor {
	return &KubernetesOperationExecutor{clients: clients}
}

func NewKubernetesOperationExecutorWithClient(clients *ClientFactory, client kubernetes.Interface) *KubernetesOperationExecutor {
	return &KubernetesOperationExecutor{clients: clients, client: client}
}

// WithConvergence overrides the clock and timing used while waiting for a
// rollout to converge. Tests pass a manual clock instead of sleeping.
func (e *KubernetesOperationExecutor) WithConvergence(clock Clock, timeout, pollInterval time.Duration) *KubernetesOperationExecutor {
	e.clock = clock
	e.convergenceTimeout = timeout
	e.convergencePoll = pollInterval
	return e
}

type executionParams struct {
	Namespace string   `json:"namespace"`
	Workload  string   `json:"workload"`
	Kind      string   `json:"kind"`
	Pod       string   `json:"pod"`
	Container string   `json:"container"`
	Replicas  int32    `json:"replicas"`
	Revision  int64    `json:"revision"`
	Command   []string `json:"command"`
}

func (e *KubernetesOperationExecutor) Execute(ctx context.Context, request ExecutionRequest) (ExecutionResult, error) {
	definition, found := operations.LookupTool(request.Tool)
	if !found || !definition.Write {
		return ExecutionResult{}, fmt.Errorf("工具 %s 不是可执行写入工具", request.Tool)
	}
	if definition.Executor == nil {
		return ExecutionResult{}, fmt.Errorf("工具 %s 没有执行器", request.Tool)
	}
	outcome, execErr := definition.Executor(ctx, e, request.Kubeconfig, request.KubeContext, request.Params)
	if execErr != nil {
		return ExecutionResult{}, execErr
	}
	return ExecutionResult{Summary: outcome.Summary, Detail: outcome.Detail}, nil
}

func (e *KubernetesOperationExecutor) scale(
	ctx context.Context,
	client kubernetes.Interface,
	params executionParams,
) (ExecutionResult, error) {
	if err := ensureNotManagedByHPA(ctx, client, params.Namespace, params.Kind, params.Workload); err != nil {
		return ExecutionResult{}, err
	}
	switch params.Kind {
	case "Deployment":
		scale, err := client.AppsV1().Deployments(params.Namespace).GetScale(ctx, params.Workload, metav1.GetOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		scale.Spec.Replicas = params.Replicas
		updated, err := client.AppsV1().Deployments(params.Namespace).UpdateScale(ctx, params.Workload, scale, metav1.UpdateOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		if err := e.waitForRollout(ctx, client, params.Kind, params.Namespace, params.Workload); err != nil {
			return convergenceFailure(err)
		}
		return ExecutionResult{
			Summary: fmt.Sprintf("%s %s/%s 已缩放到 %d 个副本并收敛", params.Kind, params.Namespace, params.Workload, updated.Spec.Replicas),
			Detail: map[string]any{
				"namespace": params.Namespace, "kind": params.Kind, "workload": params.Workload,
				"replicas": updated.Spec.Replicas, "convergence_status": "converged",
			},
		}, nil
	case "StatefulSet":
		scale, err := client.AppsV1().StatefulSets(params.Namespace).GetScale(ctx, params.Workload, metav1.GetOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		scale.Spec.Replicas = params.Replicas
		updated, err := client.AppsV1().StatefulSets(params.Namespace).UpdateScale(ctx, params.Workload, scale, metav1.UpdateOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		if err := e.waitForRollout(ctx, client, params.Kind, params.Namespace, params.Workload); err != nil {
			return convergenceFailure(err)
		}
		return ExecutionResult{
			Summary: fmt.Sprintf("%s %s/%s 已缩放到 %d 个副本并收敛", params.Kind, params.Namespace, params.Workload, updated.Spec.Replicas),
			Detail: map[string]any{
				"namespace": params.Namespace, "kind": params.Kind, "workload": params.Workload,
				"replicas": updated.Spec.Replicas, "convergence_status": "converged",
			},
		}, nil
	default:
		return ExecutionResult{}, fmt.Errorf("scale 不支持 kind %s", params.Kind)
	}
}

func (e *KubernetesOperationExecutor) restart(
	ctx context.Context,
	client kubernetes.Interface,
	params executionParams,
) (ExecutionResult, error) {
	patch := []byte(`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"` +
		time.Now().UTC().Format(time.RFC3339) + `"}}}}}`)
	var err error
	switch params.Kind {
	case "Deployment":
		_, err = client.AppsV1().Deployments(params.Namespace).Patch(ctx, params.Workload, types.StrategicMergePatchType, patch, metav1.PatchOptions{})
	case "StatefulSet":
		_, err = client.AppsV1().StatefulSets(params.Namespace).Patch(ctx, params.Workload, types.StrategicMergePatchType, patch, metav1.PatchOptions{})
	case "DaemonSet":
		_, err = client.AppsV1().DaemonSets(params.Namespace).Patch(ctx, params.Workload, types.StrategicMergePatchType, patch, metav1.PatchOptions{})
	default:
		return ExecutionResult{}, fmt.Errorf("restart 不支持 kind %s", params.Kind)
	}
	if err != nil {
		return ExecutionResult{}, err
	}
	if err := e.waitForRollout(ctx, client, params.Kind, params.Namespace, params.Workload); err != nil {
		return convergenceFailure(err)
	}
	return ExecutionResult{
		Summary: fmt.Sprintf("%s %s/%s 已滚动重启并收敛", params.Kind, params.Namespace, params.Workload),
		Detail: map[string]any{
			"namespace": params.Namespace, "kind": params.Kind, "workload": params.Workload,
			"convergence_status": "converged",
		},
	}, nil
}

func (e *KubernetesOperationExecutor) deletePod(
	ctx context.Context,
	client kubernetes.Interface,
	params executionParams,
) (ExecutionResult, error) {
	eviction := &policyv1.Eviction{
		ObjectMeta: metav1.ObjectMeta{Name: params.Pod, Namespace: params.Namespace},
	}
	if err := client.PolicyV1().Evictions(params.Namespace).Evict(ctx, eviction); err != nil {
		if kerrors.IsTooManyRequests(err) {
			return ExecutionResult{}, fmt.Errorf(
				"PodDisruptionBudget 拒绝驱逐 Pod %s/%s：%s", params.Namespace, params.Pod, kerrors.ReasonForError(err),
			)
		}
		return ExecutionResult{}, fmt.Errorf("驱逐 Pod %s/%s 失败：%w", params.Namespace, params.Pod, err)
	}
	return ExecutionResult{
		Summary: fmt.Sprintf("Pod %s/%s 已通过 eviction 驱逐", params.Namespace, params.Pod),
		Detail:  map[string]any{"namespace": params.Namespace, "pod": params.Pod, "evicted": true},
	}, nil
}

func (e *KubernetesOperationExecutor) rollback(
	ctx context.Context,
	client kubernetes.Interface,
	params executionParams,
) (ExecutionResult, error) {
	if params.Kind != "Deployment" {
		return ExecutionResult{}, fmt.Errorf("rollback 目前只支持 Deployment")
	}
	deployment, err := client.AppsV1().Deployments(params.Namespace).Get(ctx, params.Workload, metav1.GetOptions{})
	if err != nil {
		return ExecutionResult{}, err
	}
	replicaSets, err := client.AppsV1().ReplicaSets(params.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return ExecutionResult{}, err
	}
	owned := make([]appsv1.ReplicaSet, 0)
	for _, replicaSet := range replicaSets.Items {
		if metav1.IsControlledBy(&replicaSet, deployment) {
			owned = append(owned, replicaSet)
		}
	}
	if len(owned) == 0 {
		return ExecutionResult{}, kerrors.NewNotFound(appsv1.Resource("replicasets"), params.Workload)
	}
	sort.SliceStable(owned, func(left, right int) bool {
		leftRevision := revisionOf(owned[left])
		rightRevision := revisionOf(owned[right])
		if leftRevision != rightRevision {
			return leftRevision > rightRevision
		}
		return owned[left].CreationTimestamp.After(owned[right].CreationTimestamp.Time)
	})

	currentRevision := revisionOf(owned[0])
	targetRevision := params.Revision
	if targetRevision == 0 {
		for _, replicaSet := range owned {
			if revisionOf(replicaSet) < currentRevision {
				targetRevision = revisionOf(replicaSet)
				break
			}
		}
	}
	if targetRevision == 0 {
		return ExecutionResult{}, fmt.Errorf("没有可回滚的历史 revision")
	}
	var target *appsv1.ReplicaSet
	for index := range owned {
		if revisionOf(owned[index]) == targetRevision {
			target = &owned[index]
			break
		}
	}
	if target == nil {
		return ExecutionResult{}, kerrors.NewNotFound(appsv1.Resource("replicasets"), fmt.Sprintf("revision-%d", targetRevision))
	}
	deployment.Spec.Template = *target.Spec.Template.DeepCopy()
	if _, err := client.AppsV1().Deployments(params.Namespace).Update(ctx, deployment, metav1.UpdateOptions{}); err != nil {
		return ExecutionResult{}, err
	}
	if err := e.waitForRollout(ctx, client, params.Kind, params.Namespace, params.Workload); err != nil {
		return convergenceFailure(err)
	}
	return ExecutionResult{
		Summary: fmt.Sprintf("Deployment %s/%s 已回滚到 revision %d 并收敛", params.Namespace, params.Workload, targetRevision),
		Detail: map[string]any{
			"namespace": params.Namespace, "workload": params.Workload, "revision": targetRevision,
			"convergence_status": "converged",
		},
	}, nil
}

func (e *KubernetesOperationExecutor) exec(
	ctx context.Context,
	client kubernetes.Interface,
	kubeconfig string,
	kubeContext string,
	params executionParams,
) (ExecutionResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pod, err := client.CoreV1().Pods(params.Namespace).Get(ctx, params.Pod, metav1.GetOptions{})
	if err != nil {
		return ExecutionResult{}, err
	}
	container := params.Container
	if container == "" {
		if len(pod.Spec.Containers) == 0 {
			return ExecutionResult{}, fmt.Errorf("pod %s/%s 没有容器", params.Namespace, params.Pod)
		}
		container = pod.Spec.Containers[0].Name
	}
	output, err := executePodCommand(ctx, e.clients, client, kubeconfig, kubeContext, params.Namespace, params.Pod, container, params.Command)
	if err != nil {
		return ExecutionResult{}, err
	}
	return ExecutionResult{
		Summary: fmt.Sprintf("已在 %s/%s 容器 %s 执行命令", params.Namespace, params.Pod, container),
		Detail: map[string]any{
			"namespace": params.Namespace, "pod": params.Pod, "container": container,
			"command": params.Command, "output": output,
		},
	}, nil
}

func revisionOf(replicaSet appsv1.ReplicaSet) int64 {
	value := replicaSet.Annotations["deployment.kubernetes.io/revision"]
	var revision int64
	_, _ = fmt.Sscanf(value, "%d", &revision)
	return revision
}

func ensureNotManagedByHPA(ctx context.Context, client kubernetes.Interface, namespace, kind, workload string) error {
	hpas, err := client.AutoscalingV2().HorizontalPodAutoscalers(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("检查 HPA 失败：%w", err)
	}
	for _, hpa := range hpas.Items {
		if hpa.Spec.ScaleTargetRef.Kind == kind && hpa.Spec.ScaleTargetRef.Name == workload {
			return fmt.Errorf("工作负载 %s/%s 受 HPA %s 管理，拒绝直接扩缩容", namespace, workload, hpa.Name)
		}
	}
	return nil
}

func convergenceFailure(err error) (ExecutionResult, error) {
	if convergence, ok := err.(*ConvergenceError); ok {
		return ExecutionResult{Summary: convergence.Summary(), Detail: convergence.Detail()}, err
	}
	return ExecutionResult{Summary: "等待工作负载收敛失败", Detail: map[string]any{"convergence_status": "stuck"}}, err
}
