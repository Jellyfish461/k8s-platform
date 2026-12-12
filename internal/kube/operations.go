package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

type ExecutionRequest struct {
	Tool       string          `json:"tool"`
	Kubeconfig string          `json:"kubeconfig"`
	Params     json.RawMessage `json:"params"`
}

type ExecutionResult struct {
	Summary string         `json:"summary"`
	Detail  map[string]any `json:"detail,omitempty"`
}

type OperationExecutor interface {
	Execute(context.Context, ExecutionRequest) (ExecutionResult, error)
}

type KubernetesOperationExecutor struct {
	clients *ClientFactory
	client  kubernetes.Interface
}

func NewKubernetesOperationExecutor(clients *ClientFactory) *KubernetesOperationExecutor {
	return &KubernetesOperationExecutor{clients: clients}
}

func NewKubernetesOperationExecutorWithClient(clients *ClientFactory, client kubernetes.Interface) *KubernetesOperationExecutor {
	return &KubernetesOperationExecutor{clients: clients, client: client}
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
	client := e.client
	if client == nil {
		loadedClient, err := e.clients.Client(request.Kubeconfig)
		if err != nil {
			return ExecutionResult{}, fmt.Errorf("加载业务集群客户端: %w", err)
		}
		client = loadedClient
	}
	var params executionParams
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return ExecutionResult{}, fmt.Errorf("解析操作参数: %w", err)
	}
	params.Kind = strings.TrimSpace(params.Kind)
	params.Container = strings.TrimSpace(params.Container)

	switch request.Tool {
	case "scale_workload":
		return e.scale(ctx, client, params)
	case "restart_workload":
		return e.restart(ctx, client, params)
	case "delete_pod":
		return e.deletePod(ctx, client, params)
	case "rollback_workload":
		return e.rollback(ctx, client, params)
	case "exec_in_pod":
		return e.exec(ctx, client, request.Kubeconfig, params)
	default:
		return ExecutionResult{}, fmt.Errorf("工具 %s 不是可执行写入工具", request.Tool)
	}
}

func (e *KubernetesOperationExecutor) scale(
	ctx context.Context,
	client kubernetes.Interface,
	params executionParams,
) (ExecutionResult, error) {
	switch params.Kind {
	case "Deployment":
		deployment, err := client.AppsV1().Deployments(params.Namespace).Get(ctx, params.Workload, metav1.GetOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		deployment.Spec.Replicas = &params.Replicas
		updated, err := client.AppsV1().Deployments(params.Namespace).Update(ctx, deployment, metav1.UpdateOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		replicas := int32(0)
		if updated.Spec.Replicas != nil {
			replicas = *updated.Spec.Replicas
		}
		return ExecutionResult{
			Summary: fmt.Sprintf("%s %s/%s 副本数已设置为 %d", params.Kind, params.Namespace, params.Workload, replicas),
			Detail:  map[string]any{"namespace": params.Namespace, "kind": params.Kind, "workload": params.Workload, "replicas": replicas},
		}, nil
	case "StatefulSet":
		statefulSet, err := client.AppsV1().StatefulSets(params.Namespace).Get(ctx, params.Workload, metav1.GetOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		statefulSet.Spec.Replicas = &params.Replicas
		updated, err := client.AppsV1().StatefulSets(params.Namespace).Update(ctx, statefulSet, metav1.UpdateOptions{})
		if err != nil {
			return ExecutionResult{}, err
		}
		replicas := int32(0)
		if updated.Spec.Replicas != nil {
			replicas = *updated.Spec.Replicas
		}
		return ExecutionResult{
			Summary: fmt.Sprintf("%s %s/%s 副本数已设置为 %d", params.Kind, params.Namespace, params.Workload, replicas),
			Detail:  map[string]any{"namespace": params.Namespace, "kind": params.Kind, "workload": params.Workload, "replicas": replicas},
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
	return ExecutionResult{
		Summary: fmt.Sprintf("%s %s/%s 已触发滚动重启", params.Kind, params.Namespace, params.Workload),
		Detail:  map[string]any{"namespace": params.Namespace, "kind": params.Kind, "workload": params.Workload},
	}, nil
}

func (e *KubernetesOperationExecutor) deletePod(
	ctx context.Context,
	client kubernetes.Interface,
	params executionParams,
) (ExecutionResult, error) {
	if err := client.CoreV1().Pods(params.Namespace).Delete(ctx, params.Pod, metav1.DeleteOptions{}); err != nil {
		return ExecutionResult{}, err
	}
	return ExecutionResult{
		Summary: fmt.Sprintf("Pod %s/%s 已删除", params.Namespace, params.Pod),
		Detail:  map[string]any{"namespace": params.Namespace, "pod": params.Pod},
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
	return ExecutionResult{
		Summary: fmt.Sprintf("Deployment %s/%s 已回滚到 revision %d", params.Namespace, params.Workload, targetRevision),
		Detail: map[string]any{
			"namespace": params.Namespace, "workload": params.Workload, "revision": targetRevision,
		},
	}, nil
}

func (e *KubernetesOperationExecutor) exec(
	ctx context.Context,
	client kubernetes.Interface,
	kubeconfig string,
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
			return ExecutionResult{}, fmt.Errorf("Pod %s/%s 没有容器", params.Namespace, params.Pod)
		}
		container = pod.Spec.Containers[0].Name
	}
	config, err := e.clients.RESTConfig(kubeconfig)
	if err != nil {
		return ExecutionResult{}, fmt.Errorf("加载业务集群配置: %w", err)
	}
	request := client.CoreV1().RESTClient().Post().
		Resource("pods").Namespace(params.Namespace).Name(params.Pod).
		SubResource("exec").VersionedParams(&corev1.PodExecOptions{
		Command:   params.Command,
		Container: container,
		Stdout:    true,
		Stderr:    true,
	}, scheme.ParameterCodec)
	executor, err := remotecommand.NewSPDYExecutor(config, "POST", request.URL())
	if err != nil {
		return ExecutionResult{}, fmt.Errorf("创建 exec 客户端: %w", err)
	}
	var stdout, stderr strings.Builder
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr}); err != nil {
		return ExecutionResult{}, err
	}
	output := strings.TrimSpace(strings.Join([]string{stdout.String(), stderr.String()}, "\n"))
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
