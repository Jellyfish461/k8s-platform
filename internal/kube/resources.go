package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

const resourceTimeout = 10 * time.Second

var resourceKinds = map[string]schema.GroupVersionResource{
	"pods":                   {Group: "", Version: "v1", Resource: "pods"},
	"services":               {Group: "", Version: "v1", Resource: "services"},
	"endpoints":              {Group: "", Version: "v1", Resource: "endpoints"},
	"configmaps":             {Group: "", Version: "v1", Resource: "configmaps"},
	"persistentvolumes":      {Group: "", Version: "v1", Resource: "persistentvolumes"},
	"persistentvolumeclaims": {Group: "", Version: "v1", Resource: "persistentvolumeclaims"},
	"nodes":                  {Group: "", Version: "v1", Resource: "nodes"},
	"namespaces":             {Group: "", Version: "v1", Resource: "namespaces"},
	"deployments":            {Group: "apps", Version: "v1", Resource: "deployments"},
	"statefulsets":           {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"daemonsets":             {Group: "apps", Version: "v1", Resource: "daemonsets"},
	"replicasets":            {Group: "apps", Version: "v1", Resource: "replicasets"},
	"jobs":                   {Group: "batch", Version: "v1", Resource: "jobs"},
	"cronjobs":               {Group: "batch", Version: "v1", Resource: "cronjobs"},
	"ingresses":              {Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	"networkpolicies":        {Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"},
	"roles":                  {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"},
	"rolebindings":           {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"},
	"clusterroles":           {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"},
	"clusterrolebindings":    {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"},
}

var clusterScopedKinds = map[string]struct{}{
	"nodes":               {},
	"namespaces":          {},
	"persistentvolumes":   {},
	"clusterroles":        {},
	"clusterrolebindings": {},
}

func (f *ClientFactory) DynamicClient(kubeconfigPath string, contextName ...string) (dynamic.Interface, error) {
	path := strings.TrimSpace(kubeconfigPath)
	if path == "" {
		return nil, fmt.Errorf("kubeconfig path is empty")
	}
	info, err := kubeconfigStat(path)
	if err != nil {
		return nil, err
	}

	key := kubeconfigCacheKey(path, contextName...)
	f.mu.Lock()
	defer f.mu.Unlock()
	if cached, ok := f.dynamics[key]; ok && cached.modTime.Equal(info.modTime) && cached.size == info.size {
		return cached.client, nil
	}
	config, err := loadRESTConfig(path, contextName...)
	if err != nil {
		return nil, err
	}
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create dynamic Kubernetes client: %w", err)
	}
	f.dynamics[key] = cachedDynamicClient{client: client, modTime: info.modTime, size: info.size}
	return client, nil
}

func kubeconfigStat(path string) (kubeconfigInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return kubeconfigInfo{}, fmt.Errorf("stat kubeconfig: %w", err)
	}
	return kubeconfigInfo{modTime: info.ModTime(), size: info.Size()}, nil
}

type ResourceService struct {
	clients DynamicClientProvider
}

type DynamicClientProvider interface {
	DynamicClient(kubeconfigPath string, contextName ...string) (dynamic.Interface, error)
}

func NewResourceService(clients DynamicClientProvider) *ResourceService {
	return &ResourceService{clients: clients}
}

type ResourceResult struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	Metadata   map[string]any `json:"metadata"`
	Spec       map[string]any `json:"spec,omitempty"`
	Status     map[string]any `json:"status,omitempty"`
}

type ResourceDescription struct {
	Resource    ResourceResult   `json:"resource"`
	RelatedPods []ResourceResult `json:"related_pods,omitempty"`
	Events      []ResourceResult `json:"events,omitempty"`
}

func (s *ResourceService) GetResource(ctx context.Context, kubeconfigPath, namespace, kind, name string, contextName ...string) (ResourceResult, error) {
	object, err := s.getObject(ctx, kubeconfigPath, namespace, kind, name, contextName...)
	if err != nil {
		return ResourceResult{}, err
	}
	return resourceResult(object)
}

func (s *ResourceService) DescribeResource(ctx context.Context, kubeconfigPath, namespace, kind, name string, contextName ...string) (ResourceDescription, error) {
	object, err := s.getObject(ctx, kubeconfigPath, namespace, kind, name, contextName...)
	if err != nil {
		return ResourceDescription{}, err
	}
	resource, err := resourceResult(object)
	if err != nil {
		return ResourceDescription{}, err
	}
	description := ResourceDescription{Resource: resource, RelatedPods: []ResourceResult{}, Events: []ResourceResult{}}
	client, err := s.clients.DynamicClient(kubeconfigPath, contextName...)
	if err != nil {
		return description, nil
	}
	if namespace != "" {
		pods, _ := client.Resource(resourceKinds["pods"]).Namespace(namespace).List(ctx, metav1.ListOptions{Limit: 50})
		description.RelatedPods = relatedPods(pods, name)
	}
	events, _ := client.Resource(eventGVR()).Namespace(namespace).List(ctx, metav1.ListOptions{
		FieldSelector: eventsFieldSelector(namespace, name),
		Limit:         50,
	})
	description.Events = resourceResults(events.Items)
	return description, nil
}

func (s *ResourceService) getObject(ctx context.Context, kubeconfigPath, namespace, kind, name string, contextName ...string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, resourceTimeout)
	defer cancel()

	gvr, clusterScoped, err := resolveResourceKind(kind)
	if err != nil {
		return nil, err
	}
	if err := validateResourceTarget(namespace, clusterScoped); err != nil {
		return nil, err
	}
	client, err := s.clients.DynamicClient(kubeconfigPath, contextName...)
	if err != nil {
		return nil, err
	}
	var readable dynamic.ResourceInterface = client.Resource(gvr)
	if !clusterScoped {
		readable = client.Resource(gvr).Namespace(namespace)
	}
	object, err := readable.Get(ctx, strings.TrimSpace(name), metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read Kubernetes resource: %w", err)
	}
	return object.Object, nil
}

func resolveResourceKind(kind string) (schema.GroupVersionResource, bool, error) {
	normalized := strings.ToLower(strings.TrimSpace(kind))
	normalized = strings.TrimSuffix(normalized, "s") + "s"
	gvr, ok := resourceKinds[normalized]
	if !ok || strings.Contains(normalized, "secret") {
		return schema.GroupVersionResource{}, false, fmt.Errorf("unsupported resource kind %q; use pods, deployments, services or nodes", kind)
	}
	_, clusterScoped := clusterScopedKinds[normalized]
	return gvr, clusterScoped, nil
}

func validateResourceTarget(namespace string, clusterScoped bool) error {
	namespace = strings.TrimSpace(namespace)
	if clusterScoped {
		if namespace != "" {
			return fmt.Errorf("namespace must be empty for cluster-scoped resources")
		}
		return nil
	}
	if namespace == "" {
		return fmt.Errorf("namespace is required")
	}
	return nil
}

func resourceResult(object map[string]any) (ResourceResult, error) {
	encoded, err := json.Marshal(object)
	if err != nil {
		return ResourceResult{}, fmt.Errorf("encode resource result: %w", err)
	}
	var result ResourceResult
	if err := json.Unmarshal(encoded, &result); err != nil {
		return ResourceResult{}, fmt.Errorf("decode resource result: %w", err)
	}
	if result.Metadata == nil {
		result.Metadata = map[string]any{}
	}
	delete(result.Metadata, "managedFields")
	return result, nil
}

func resourceResults(items []unstructured.Unstructured) []ResourceResult {
	results := make([]ResourceResult, 0, len(items))
	for _, item := range items {
		if result, err := resourceResult(item.Object); err == nil {
			results = append(results, result)
		}
	}
	return results
}

func relatedPods(list *unstructured.UnstructuredList, ownerName string) []ResourceResult {
	results := make([]ResourceResult, 0)
	for _, item := range list.Items {
		if ownerName != "" && !referencesOwner(item, ownerName) && !strings.HasPrefix(item.GetName(), ownerName+"-") {
			continue
		}
		if result, err := resourceResult(item.Object); err == nil {
			results = append(results, result)
		}
		if len(results) == 20 {
			break
		}
	}
	return results
}

func referencesOwner(object unstructured.Unstructured, ownerName string) bool {
	owners, found, _ := unstructured.NestedSlice(object.Object, "metadata", "ownerReferences")
	if !found {
		return false
	}
	for _, owner := range owners {
		if item, ok := owner.(map[string]any); ok && item["name"] == ownerName {
			return true
		}
	}
	return false
}

func eventGVR() schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}
}

func eventsFieldSelector(namespace, name string) string {
	parts := make([]string, 0, 2)
	if namespace != "" {
		parts = append(parts, "involvedObject.namespace="+namespace)
	}
	if name != "" {
		parts = append(parts, "involvedObject.name="+name)
	}
	return strings.Join(parts, ",")
}
