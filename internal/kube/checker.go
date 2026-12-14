package kube

import (
	"context"
	"fmt"
	"time"
)

func CheckCluster(
	ctx context.Context,
	provider ClientProvider,
	kubeconfigPath string,
	contextName ...string,
) (status string, latencyMS int, message string, err error) {
	start := time.Now()
	client, err := provider.Client(kubeconfigPath, contextName...)
	if err != nil {
		return "unreachable", int(time.Since(start).Milliseconds()), "无法加载 kubeconfig", err
	}
	version, err := client.Discovery().ServerVersion()
	latencyMS = int(time.Since(start).Milliseconds())
	if err != nil {
		return "unreachable", latencyMS, "Kubernetes API 不可达", err
	}
	return "connected", latencyMS, fmt.Sprintf("Kubernetes API 可达（%s）", version.GitVersion), nil
}
