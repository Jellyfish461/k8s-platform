package middleware

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/store"
)

type SecretCredentialProvider struct {
	clients kube.ClientProvider
	targets TargetLookup
	ttl     time.Duration
	mu      sync.Mutex
	cache   map[string]cachedCredential
	now     func() time.Time
}

type cachedCredential struct {
	value     string
	expiresAt time.Time
}

func NewSecretCredentialProvider(
	clients kube.ClientProvider,
	targets TargetLookup,
	ttl time.Duration,
) *SecretCredentialProvider {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &SecretCredentialProvider{clients: clients, targets: targets, ttl: ttl, cache: map[string]cachedCredential{}, now: time.Now}
}

func (p *SecretCredentialProvider) Credentials(ctx context.Context, target store.Target) (Credentials, error) {
	ref := target.SecretRef
	if ref == nil {
		return nil, fmt.Errorf("middleware 目标缺少 secret_ref")
	}
	namespace := strings.TrimSpace(ref.Namespace)
	name := strings.TrimSpace(ref.Name)
	if namespace == "" {
		return nil, fmt.Errorf("secret_ref.namespace 不能为空")
	}
	if name == "" {
		return nil, fmt.Errorf("secret_ref.name 不能为空")
	}
	if len(ref.Keys) == 0 {
		return nil, fmt.Errorf("secret_ref.keys 不能为空")
	}
	if p.targets == nil {
		return nil, fmt.Errorf("目标服务未配置")
	}
	if strings.TrimSpace(target.ClusterID) == "" {
		return nil, fmt.Errorf("middleware 目标缺少 cluster_id")
	}
	cluster, err := p.targets.GetTarget(ctx, strings.TrimSpace(target.ClusterID))
	if err != nil {
		return nil, fmt.Errorf("读取 middleware 所属 cluster 失败: %w", err)
	}
	if cluster.Kind != "cluster" {
		return nil, fmt.Errorf("middleware 所属目标 %s 不是 cluster", cluster.ID)
	}

	credentials := make(Credentials, len(ref.Keys))
	missing := make([]string, 0, len(ref.Keys))
	now := p.now()
	p.mu.Lock()
	for _, key := range ref.Keys {
		cacheKey := credentialCacheKey(cluster, namespace, name, key)
		if entry, ok := p.cache[cacheKey]; ok && now.Before(entry.expiresAt) {
			credentials[key] = entry.value
			continue
		}
		missing = append(missing, key)
	}
	p.mu.Unlock()

	if len(missing) > 0 {
		client, err := p.clients.Client(cluster.KubeconfigPath, cluster.KubeContext)
		if err != nil {
			return nil, fmt.Errorf("加载业务集群客户端: %w", err)
		}
		secret, err := client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 Secret %s/%s 失败: %w", namespace, name, err)
		}
		p.mu.Lock()
		for _, key := range missing {
			encoded, exists := secret.Data[key]
			if !exists {
				p.mu.Unlock()
				return nil, fmt.Errorf("secret %s/%s 缺少 key %s", namespace, name, key)
			}
			value := string(encoded)
			credentials[key] = value
			p.cache[credentialCacheKey(cluster, namespace, name, key)] = cachedCredential{value: value, expiresAt: now.Add(p.ttl)}
		}
		p.mu.Unlock()
	}
	return credentials, nil
}

func (p *SecretCredentialProvider) Invalidate(namespace, name string) {
	needle := "|" + strings.TrimSpace(namespace) + "/" + strings.TrimSpace(name) + "|"
	p.mu.Lock()
	defer p.mu.Unlock()
	for key := range p.cache {
		if strings.Contains(key, needle) {
			delete(p.cache, key)
		}
	}
}

func credentialCacheKey(cluster store.Target, namespace, name, secretKey string) string {
	return cluster.ID + "|" + cluster.KubeconfigPath + "|" + cluster.KubeContext + "|" +
		strings.TrimSpace(namespace) + "/" + strings.TrimSpace(name) + "|" + secretKey
}
