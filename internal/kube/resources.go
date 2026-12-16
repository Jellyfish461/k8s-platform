package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

const resourceTimeout = 10 * time.Second

var ErrResourceNotFound = errors.New("kubernetes resource not found")

var resourceKinds = map[string]schema.GroupVersionResource{
	"pods":                     {Group: "", Version: "v1", Resource: "pods"},
	"services":                 {Group: "", Version: "v1", Resource: "services"},
	"endpoints":                {Group: "", Version: "v1", Resource: "endpoints"},
	"events":                   {Group: "", Version: "v1", Resource: "events"},
	"configmaps":               {Group: "", Version: "v1", Resource: "configmaps"},
	"persistentvolumes":        {Group: "", Version: "v1", Resource: "persistentvolumes"},
	"persistentvolumeclaims":   {Group: "", Version: "v1", Resource: "persistentvolumeclaims"},
	"nodes":                    {Group: "", Version: "v1", Resource: "nodes"},
	"namespaces":               {Group: "", Version: "v1", Resource: "namespaces"},
	"deployments":              {Group: "apps", Version: "v1", Resource: "deployments"},
	"statefulsets":             {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"daemonsets":               {Group: "apps", Version: "v1", Resource: "daemonsets"},
	"replicasets":              {Group: "apps", Version: "v1", Resource: "replicasets"},
	"horizontalpodautoscalers": {Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"},
	"jobs":                     {Group: "batch", Version: "v1", Resource: "jobs"},
	"cronjobs":                 {Group: "batch", Version: "v1", Resource: "cronjobs"},
	"ingresses":                {Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	"networkpolicies":          {Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"},
	"roles":                    {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"},
	"rolebindings":             {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"},
	"clusterroles":             {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"},
	"clusterrolebindings":      {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"},
}

var clusterScopedKinds = map[string]struct{}{
	"nodes":               {},
	"namespaces":          {},
	"persistentvolumes":   {},
	"clusterroles":        {},
	"clusterrolebindings": {},
}

var resourceAliases = map[string]string{
	"po":                      "pods",
	"pod":                     "pods",
	"deploy":                  "deployments",
	"deployment":              "deployments",
	"svc":                     "services",
	"service":                 "services",
	"no":                      "nodes",
	"node":                    "nodes",
	"ns":                      "namespaces",
	"namespace":               "namespaces",
	"cm":                      "configmaps",
	"configmap":               "configmaps",
	"pvc":                     "persistentvolumeclaims",
	"persistentvolumeclaim":   "persistentvolumeclaims",
	"pv":                      "persistentvolumes",
	"persistentvolume":        "persistentvolumes",
	"sts":                     "statefulsets",
	"statefulset":             "statefulsets",
	"ds":                      "daemonsets",
	"daemonset":               "daemonsets",
	"rs":                      "replicasets",
	"replicaset":              "replicasets",
	"hpa":                     "horizontalpodautoscalers",
	"horizontalpodautoscaler": "horizontalpodautoscalers",
	"ing":                     "ingresses",
	"ingress":                 "ingresses",
	"netpol":                  "networkpolicies",
	"cj":                      "cronjobs",
	"cronjob":                 "cronjobs",
	"job":                     "jobs",
	"event":                   "events",
	"ev":                      "events",
}

func normalizeResourceKind(kind string) string {
	normalized := strings.ToLower(strings.TrimSpace(kind))
	if alias, ok := resourceAliases[normalized]; ok {
		return alias
	}
	if _, ok := resourceKinds[normalized]; ok {
		return normalized
	}
	if _, ok := resourceKinds[normalized+"s"]; ok {
		return normalized + "s"
	}
	return normalized
}

func supportedResourceKinds() string {
	names := make([]string, 0, len(resourceKinds))
	for name := range resourceKinds {
		if strings.Contains(name, "secret") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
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

type ResourceRow struct {
	Namespace string `json:"namespace,omitempty"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Ready     string `json:"ready"`
	Status    string `json:"status"`
	Restarts  int64  `json:"restarts"`
	Node      string `json:"node,omitempty"`
	Age       string `json:"age"`
	Object    string `json:"object,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
	Count     int64  `json:"count,omitempty"`
}

type ResourceList struct {
	Kind      string        `json:"kind"`
	Namespace string        `json:"namespace,omitempty"`
	Total     int           `json:"total"`
	Items     []ResourceRow `json:"items"`
}

func (s *ResourceService) ListResources(
	ctx context.Context,
	kubeconfigPath, namespace, kind, labelSelector string,
	contextName ...string,
) (ResourceList, error) {
	ctx, cancel := context.WithTimeout(ctx, resourceTimeout)
	defer cancel()
	gvr, clusterScoped, err := resolveResourceKind(kind)
	if err != nil {
		return ResourceList{}, err
	}
	canonicalKind := normalizeResourceKind(kind)
	if err := validateResourceTarget(namespace, clusterScoped); err != nil {
		return ResourceList{}, err
	}
	client, err := s.clients.DynamicClient(kubeconfigPath, contextName...)
	if err != nil {
		return ResourceList{}, err
	}
	var readable dynamic.ResourceInterface = client.Resource(gvr)
	if !clusterScoped {
		readable = client.Resource(gvr).Namespace(namespace)
	}
	options := metav1.ListOptions{LabelSelector: strings.TrimSpace(labelSelector), Limit: 200}
	items := make([]unstructured.Unstructured, 0)
	for {
		objects, listErr := readable.List(ctx, options)
		if listErr != nil {
			return ResourceList{}, fmt.Errorf("list Kubernetes resources: %w", listErr)
		}
		items = append(items, objects.Items...)
		continuation := strings.TrimSpace(objects.GetContinue())
		if continuation == "" {
			break
		}
		options.Continue = continuation
	}
	rows := make([]ResourceRow, 0, len(items))
	for index := range items {
		rows = append(rows, resourceRow(items[index].Object, canonicalKind))
	}
	return ResourceList{Kind: canonicalKind, Namespace: namespace, Total: len(rows), Items: rows}, nil
}

func (s *ResourceService) GetResource(ctx context.Context, kubeconfigPath, namespace, kind, name string, contextName ...string) (ResourceResult, error) {
	object, err := s.getObject(ctx, kubeconfigPath, namespace, kind, name, contextName...)
	if err != nil {
		return ResourceResult{}, err
	}
	return resourceResult(object)
}

func resourceRow(object map[string]any, kind string) ResourceRow {
	metadata, _ := object["metadata"].(map[string]any)
	status, _ := object["status"].(map[string]any)
	spec, _ := object["spec"].(map[string]any)
	row := ResourceRow{
		Kind:      kind,
		Name:      stringValue(metadata["name"]),
		Namespace: stringValue(metadata["namespace"]),
		Ready:     "-",
		Status:    stringValue(status["phase"]),
		Age:       resourceAge(stringValue(metadata["creationTimestamp"])),
		Node:      stringValue(spec["nodeName"]),
	}
	normalized := normalizeResourceKind(kind)
	switch normalized {
	case "pods":
		row.Ready, row.Status, row.Restarts = podRow(status)
	case "deployments", "statefulsets":
		desired := int64Value(spec["replicas"])
		ready := int64Value(status["readyReplicas"])
		row.Ready = fmt.Sprintf("%d/%d", ready, desired)
		row.Status = workloadStatus(status)
	case "daemonsets":
		desired := int64Value(status["desiredNumberScheduled"])
		ready := int64Value(status["numberReady"])
		row.Ready = fmt.Sprintf("%d/%d", ready, desired)
		row.Status = workloadStatus(status)
	case "nodes":
		row.Ready, row.Status = nodeRow(status)
		row.Node = row.Name
		row.Namespace = ""
	case "persistentvolumeclaims":
		row.Status = stringValue(status["phase"])
	case "cronjobs":
		row.Status = "suspended"
		if suspended, ok := spec["suspend"].(bool); !ok || !suspended {
			row.Status = "active"
		}
	case "jobs":
		succeeded := int64Value(status["succeeded"])
		failed := int64Value(status["failed"])
		row.Status = fmt.Sprintf("succeeded=%d failed=%d", succeeded, failed)
	case "events":
		involved, _ := object["involvedObject"].(map[string]any)
		row.Status = stringValue(object["type"])
		if row.Status == "" {
			row.Status = "Normal"
		}
		row.Reason = stringValue(object["reason"])
		row.Message = stringValue(object["message"])
		row.Object = strings.Trim(strings.Join([]string{
			stringValue(involved["kind"]),
			stringValue(involved["namespace"]),
			stringValue(involved["name"]),
		}, "/"), "/")
		row.Count = int64Value(object["count"])
		if timestamp := stringValue(object["lastTimestamp"]); timestamp != "" {
			row.Age = resourceAge(timestamp)
		}
	}
	if row.Status == "" {
		row.Status = "unknown"
	}
	return row
}

func podRow(status map[string]any) (string, string, int64) {
	phase := stringValue(status["phase"])
	containerStatuses, _ := status["containerStatuses"].([]any)
	ready := 0
	restarts := int64(0)
	reason := ""
	for _, item := range containerStatuses {
		container, _ := item.(map[string]any)
		if value, ok := container["ready"].(bool); ok && value {
			ready++
		}
		restarts += int64Value(container["restartCount"])
		state, _ := container["state"].(map[string]any)
		for _, key := range []string{"waiting", "terminated"} {
			detail, _ := state[key].(map[string]any)
			if value := stringValue(detail["reason"]); value != "" {
				reason = value
			}
		}
	}
	readyText := fmt.Sprintf("%d/%d", ready, len(containerStatuses))
	if reason != "" {
		phase = reason
	}
	return readyText, phase, restarts
}

func workloadStatus(status map[string]any) string {
	conditions, _ := status["conditions"].([]any)
	for _, item := range conditions {
		condition, _ := item.(map[string]any)
		if stringValue(condition["status"]) != "True" {
			continue
		}
		switch stringValue(condition["type"]) {
		case "Available":
			return "Available"
		case "Progressing":
			return "Progressing"
		}
	}
	return "NotAvailable"
}

func nodeRow(status map[string]any) (string, string) {
	conditions, _ := status["conditions"].([]any)
	for _, item := range conditions {
		condition, _ := item.(map[string]any)
		if stringValue(condition["type"]) != "Ready" {
			continue
		}
		if stringValue(condition["status"]) == "True" {
			return "1/1", "Ready"
		}
		return "0/1", "NotReady"
	}
	return "0/1", "Unknown"
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func int64Value(value any) int64 {
	switch number := value.(type) {
	case int64:
		return number
	case int:
		return int64(number)
	case float64:
		return int64(number)
	case json.Number:
		result, _ := number.Int64()
		return result
	default:
		return 0
	}
}

func resourceAge(raw string) string {
	created, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return "-"
	}
	age := time.Since(created)
	switch {
	case age >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(age/(24*time.Hour)))
	case age >= time.Hour:
		return fmt.Sprintf("%dh", int(age/time.Hour))
	case age >= time.Minute:
		return fmt.Sprintf("%dm", int(age/time.Minute))
	default:
		return fmt.Sprintf("%ds", int(age/time.Second))
	}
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
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: %s %s/%s", ErrResourceNotFound, kind, namespace, name)
		}
		return nil, fmt.Errorf("read Kubernetes resource: %w", err)
	}
	return object.Object, nil
}

func resolveResourceKind(kind string) (schema.GroupVersionResource, bool, error) {
	normalized := normalizeResourceKind(kind)
	gvr, ok := resourceKinds[normalized]
	if !ok || strings.Contains(normalized, "secret") {
		return schema.GroupVersionResource{}, false, fmt.Errorf("unsupported resource kind %q; supported kinds: %s", kind, supportedResourceKinds())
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
