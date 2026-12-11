package bootstrap

import (
	"context"
	"fmt"
	"strings"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/store"
)

type podLocationResolver struct {
	targets store.TargetRepository
	pods    *kube.PodResolver
}

func (r podLocationResolver) ResolvePod(
	ctx context.Context,
	targetID, namespace, pod string,
) (string, string, error) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		targetID = "tgt-business"
	}
	target, err := r.targets.GetTarget(ctx, targetID)
	if err != nil {
		return "", "", fmt.Errorf("get target %s: %w", targetID, err)
	}
	if target.Kind != "cluster" {
		return "", "", fmt.Errorf("target %s is not a cluster", targetID)
	}
	if strings.TrimSpace(target.KubeconfigPath) == "" {
		return "", "", fmt.Errorf("target %s has no kubeconfig path", targetID)
	}
	metadata, err := r.pods.Resolve(ctx, target.KubeconfigPath, namespace, pod)
	if err != nil {
		return "", "", err
	}
	return metadata.Node, metadata.Workload, nil
}
