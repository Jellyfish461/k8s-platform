package kube

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

type NginxConfigTestService struct {
	clients *ClientFactory
}

func NewNginxConfigTestService(clients *ClientFactory) *NginxConfigTestService {
	return &NginxConfigTestService{clients: clients}
}

func (s *NginxConfigTestService) TestConfig(ctx context.Context, kubeconfigPath, namespace string, contextName ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client, err := s.clients.Client(kubeconfigPath, contextName...)
	if err != nil {
		return "", fmt.Errorf("加载业务集群客户端: %w", err)
	}
	pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app=nginx",
		Limit:         20,
	})
	if err != nil {
		return "", fmt.Errorf("查找 Nginx Pod: %w", err)
	}
	var pod *corev1.Pod
	for index := range pods.Items {
		item := &pods.Items[index]
		if item.Status.Phase == corev1.PodRunning {
			pod = item
			break
		}
	}
	if pod == nil {
		return "", fmt.Errorf("命名空间 %s 中没有 Running 状态的 app=nginx Pod", namespace)
	}
	container := firstNginxContainer(pod.Spec.Containers)
	output, err := executePodCommand(ctx, s.clients, client, kubeconfigPath, firstString(contextName), pod.Namespace, pod.Name, container, []string{"nginx", "-t"})
	if err != nil {
		return output, fmt.Errorf("nginx -t 失败: %w", err)
	}
	return output, nil
}

func executePodCommand(
	ctx context.Context,
	clients *ClientFactory,
	client kubernetes.Interface,
	kubeconfig, kubeContext, namespace, pod, container string,
	command []string,
) (string, error) {
	config, err := clients.RESTConfig(kubeconfig, kubeContext)
	if err != nil {
		return "", fmt.Errorf("加载业务集群配置: %w", err)
	}
	request := client.CoreV1().RESTClient().Post().
		Resource("pods").Namespace(namespace).Name(pod).
		SubResource("exec").VersionedParams(&corev1.PodExecOptions{
		Command:   command,
		Container: container,
		Stdout:    true,
		Stderr:    true,
	}, scheme.ParameterCodec)
	executor, err := remotecommand.NewSPDYExecutor(config, "POST", request.URL())
	if err != nil {
		return "", fmt.Errorf("创建 exec 客户端: %w", err)
	}
	var stdout, stderr strings.Builder
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr}); err != nil {
		return strings.TrimSpace(stdout.String() + "\n" + stderr.String()), err
	}
	return strings.TrimSpace(stdout.String() + "\n" + stderr.String()), nil
}

func firstString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func firstNginxContainer(containers []corev1.Container) string {
	for _, container := range containers {
		if strings.Contains(strings.ToLower(container.Name), "nginx") {
			return container.Name
		}
	}
	if len(containers) > 0 {
		return containers[0].Name
	}
	return ""
}
