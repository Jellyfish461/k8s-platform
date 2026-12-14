package kube

import (
	"context"
	"fmt"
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

type PodResolverOption func(*PodResolver)

func WithPodCacheTTL(ttl time.Duration) PodResolverOption {
	return func(resolver *PodResolver) {
		if ttl > 0 {
			resolver.ttl = ttl
		}
	}
}

func NewPodResolver(clients ClientProvider, options ...PodResolverOption) *PodResolver {
	resolver := &PodResolver{
		clients: clients,
		ttl:     2 * time.Minute,
		cache:   map[string]podCacheEntry{},
	}
	for _, option := range options {
		option(resolver)
	}
	return resolver
}

func (r *PodResolver) Resolve(ctx context.Context, kubeconfigPath, namespace, name string, contextName ...string) (PodMetadata, error) {
	context := ""
	if len(contextName) > 0 {
		context = strings.TrimSpace(contextName[0])
	}
	key := kubeconfigPath + "|" + context + "|" + namespace + "/" + name
	now := time.Now()
	r.mu.Lock()
	if cached, ok := r.cache[key]; ok {
		if now.Before(cached.expiresAt) {
			r.mu.Unlock()
			return cached.metadata, nil
		}
		delete(r.cache, key)
	}
	r.mu.Unlock()

	client, err := r.clients.Client(kubeconfigPath, context)
	if err != nil {
		return PodMetadata{}, err
	}
	pod, err := client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return PodMetadata{}, fmt.Errorf("get pod %s/%s: %w", namespace, name, err)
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

	if strings.TrimSpace(metadata.Node) != "" {
		r.mu.Lock()
		now = time.Now()
		for cacheKey, entry := range r.cache {
			if !now.Before(entry.expiresAt) {
				delete(r.cache, cacheKey)
			}
		}
		r.cache[key] = podCacheEntry{metadata: metadata, expiresAt: now.Add(r.ttl)}
		r.mu.Unlock()
	}
	return metadata, nil
}

func (r *PodResolver) Invalidate(kubeconfigPath, namespace, name string, contextName ...string) {
	context := ""
	if len(contextName) > 0 {
		context = strings.TrimSpace(contextName[0])
	}
	key := kubeconfigPath + "|" + context + "|" + namespace + "/" + name
	r.mu.Lock()
	delete(r.cache, key)
	r.mu.Unlock()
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
