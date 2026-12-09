package kube

import (
	"context"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

type PodMetadata struct {
	Node     string
	Workload string
}

type podCacheEntry struct {
	metadata  PodMetadata
	expiresAt time.Time
}

type PodResolver struct {
	clients ClientProvider
	ttl     time.Duration
	mu      sync.Mutex
	cache   map[string]podCacheEntry
}

func NewPodResolver(clients ClientProvider) *PodResolver {
	return &PodResolver{
		clients: clients,
		ttl:     2 * time.Minute,
		cache:   map[string]podCacheEntry{},
	}
}

func (r *PodResolver) Resolve(ctx context.Context, kubeconfigPath, namespace, name string) PodMetadata {
	key := kubeconfigPath + "|" + namespace + "/" + name
	now := time.Now()
	r.mu.Lock()
	if cached, ok := r.cache[key]; ok && now.Before(cached.expiresAt) {
		r.mu.Unlock()
		return cached.metadata
	}
	r.mu.Unlock()

	client, err := r.clients.Client(kubeconfigPath)
	if err != nil {
		return PodMetadata{}
	}
	pod, err := client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return PodMetadata{}
	}

	metadata := PodMetadata{Node: pod.Spec.NodeName}
	metadata.Workload = firstNonEmpty(
		pod.Labels["workload"],
		pod.Labels["app.kubernetes.io/name"],
		pod.Labels["app.kubernetes.io/instance"],
		pod.Labels["app"],
		pod.Labels["service"],
		pod.Labels["job"],
	)
	if metadata.Workload == "" {
		metadata.Workload = resolveOwnerWorkload(ctx, client, namespace, pod.OwnerReferences)
	}

	r.mu.Lock()
	r.cache[key] = podCacheEntry{metadata: metadata, expiresAt: now.Add(r.ttl)}
	r.mu.Unlock()
	return metadata
}

func resolveOwnerWorkload(
	ctx context.Context,
	client kubernetes.Interface,
	namespace string,
	owners []metav1.OwnerReference,
) string {
	for _, owner := range owners {
		switch owner.Kind {
		case "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob":
			return owner.Name
		case "ReplicaSet":
			replicaSet, err := client.AppsV1().ReplicaSets(namespace).Get(ctx, owner.Name, metav1.GetOptions{})
			if err != nil {
				continue
			}
			for _, replicaSetOwner := range replicaSet.OwnerReferences {
				switch replicaSetOwner.Kind {
				case "Deployment", "StatefulSet", "DaemonSet":
					return replicaSetOwner.Name
				}
			}
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
