package inspection

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/store"
)

type ClusterInspector struct {
	clients kube.ClientProvider
	http    *http.Client
}

func NewClusterInspector(clients kube.ClientProvider) *ClusterInspector {
	return &ClusterInspector{
		clients: clients,
		http:    &http.Client{Timeout: 8 * time.Second},
	}
}

func (inspector *ClusterInspector) Inspect(
	ctx context.Context,
	target store.Target,
	thresholds func(checkKey string) store.InspectionThreshold,
) ([]store.InspectionCheck, map[string]any, error) {
	if target.Kind != "cluster" {
		return nil, nil, fmt.Errorf("cluster inspector requires a cluster target")
	}
	client, err := inspector.clients.Client(target.KubeconfigPath, target.KubeContext)
	if err != nil {
		return nil, nil, err
	}
	checks := make([]store.InspectionCheck, 0, 5)
	checks = append(checks, inspector.nodeCheck(ctx, client, thresholds))
	checks = append(checks, inspector.podCheck(ctx, client, "cluster.pending_workloads", "Pending 工作负载", thresholds))
	checks = append(checks, inspector.podCheck(ctx, client, "cluster.crashloop_workloads", "CrashLoopBackOff 工作负载", thresholds))
	pvcCheck := inspector.pvcCheck(ctx, client, target.PrometheusURL, thresholds)
	checks = append(checks, pvcCheck)
	certCheck, err := inspector.certificateCheck(ctx, client, target, thresholds)
	if err != nil {
		return nil, nil, err
	}
	checks = append(checks, certCheck)
	details := map[string]any{
		"cluster":        target.Name,
		"kube_context":   target.KubeContext,
		"checked_checks": len(checks),
	}
	return checks, details, nil
}

func (inspector *ClusterInspector) nodeCheck(
	ctx context.Context,
	client kubernetes.Interface,
	thresholds func(string) store.InspectionThreshold,
) store.InspectionCheck {
	check := store.InspectionCheck{
		Key:    "cluster.nodes_not_ready",
		Name:   "节点 NotReady 数",
		Unit:   "nodes",
		Metric: "cluster.nodes_not_ready",
	}
	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		check.Status = "warn"
		check.Summary = "读取节点失败：" + err.Error()
		return check
	}
	notReady := make([]string, 0)
	for _, node := range nodes.Items {
		if !nodeReady(&node) {
			notReady = append(notReady, node.Name)
		}
	}
	sort.Strings(notReady)
	observed := float64(len(notReady))
	check.Observed = &observed
	threshold := thresholds(check.Key)
	check.Threshold = float64Pointer(threshold.Warn)
	check.Status = upperBoundStatus(observed, threshold)
	if len(notReady) == 0 {
		check.Summary = fmt.Sprintf("%d 个节点全部 Ready", len(nodes.Items))
		return check
	}
	check.Summary = fmt.Sprintf("%d 个节点 NotReady：%s", len(notReady), strings.Join(limitNames(notReady, 5), "、"))
	check.Details = map[string]any{"nodes": notReady}
	return check
}

func (inspector *ClusterInspector) podCheck(
	ctx context.Context,
	client kubernetes.Interface,
	key string,
	name string,
	thresholds func(string) store.InspectionThreshold,
) store.InspectionCheck {
	check := store.InspectionCheck{Key: key, Name: name, Unit: "workloads", Metric: key}
	counts := map[string]int{}
	for _, namespace := range []string{"business", "middleware"} {
		pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			check.Status = "warn"
			check.Summary = fmt.Sprintf("读取 %s Pod 失败：%v", namespace, err)
			return check
		}
		for _, pod := range pods.Items {
			if key == "cluster.pending_workloads" && pod.Status.Phase != corev1.PodPending {
				continue
			}
			if key == "cluster.crashloop_workloads" && !podCrashLooping(&pod) {
				continue
			}
			counts[namespace+"/"+podWorkloadName(&pod)]++
		}
	}
	observed := float64(len(counts))
	check.Observed = &observed
	threshold := thresholds(key)
	check.Threshold = float64Pointer(threshold.Warn)
	check.Status = upperBoundStatus(observed, threshold)
	if len(counts) == 0 {
		check.Summary = "未发现 " + name
		return check
	}
	type workloadCount struct {
		name  string
		count int
	}
	items := make([]workloadCount, 0, len(counts))
	for workload, count := range counts {
		items = append(items, workloadCount{name: workload, count: count})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].count != items[j].count {
			return items[i].count > items[j].count
		}
		return items[i].name < items[j].name
	})
	top := make([]string, 0, 5)
	for index, item := range items {
		if index == 5 {
			break
		}
		top = append(top, fmt.Sprintf("%s(%d)", item.name, item.count))
	}
	check.Summary = fmt.Sprintf("%d 个工作负载：%s", len(items), strings.Join(top, "、"))
	check.Details = map[string]any{"workloads": top}
	return check
}

func (inspector *ClusterInspector) pvcCheck(
	ctx context.Context,
	client kubernetes.Interface,
	prometheusURL string,
	thresholds func(string) store.InspectionThreshold,
) store.InspectionCheck {
	check := store.InspectionCheck{
		Key:    "cluster.pvc_used_percent",
		Name:   "PVC 用量",
		Unit:   "%",
		Metric: "cluster.pvc_used_percent",
		Status: "ok",
	}
	unbound := make([]string, 0)
	for _, namespace := range []string{"business", "middleware"} {
		pvcs, err := client.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			check.Status = "warn"
			check.Summary = fmt.Sprintf("读取 %s PVC 失败：%v", namespace, err)
			return check
		}
		for _, pvc := range pvcs.Items {
			if pvc.Status.Phase != corev1.ClaimBound {
				unbound = append(unbound, namespace+"/"+pvc.Name)
			}
		}
	}
	if len(unbound) > 0 {
		check.Status = "warn"
		check.Summary = "存在未绑定 PVC：" + strings.Join(limitNames(unbound, 5), "、")
		check.Details = map[string]any{"unbound": unbound}
		return check
	}
	if strings.TrimSpace(prometheusURL) == "" {
		check.Summary = "PVC 均已绑定；未配置 Prometheus，用量未检查"
		return check
	}
	metrics, values, err := queryPrometheus(ctx, inspector.http, prometheusURL,
		`max(kubelet_volume_stats_used_bytes{namespace=~"business|middleware"} / kubelet_volume_stats_capacity_bytes{namespace=~"business|middleware"} * 100)`)
	if err != nil {
		check.Summary = "PVC 均已绑定；用量指标不可用：" + err.Error()
		check.Details = map[string]any{"prometheus_error": err.Error()}
		return check
	}
	if len(values) == 0 {
		check.Summary = "PVC 均已绑定；暂无用量数据"
		return check
	}
	observed := values[0]
	for _, value := range values[1:] {
		if value > observed {
			observed = value
		}
	}
	threshold := thresholds(check.Key)
	check.Observed = &observed
	check.Threshold = float64Pointer(threshold.Warn)
	check.Status = upperBoundStatus(observed, threshold)
	check.Summary = fmt.Sprintf("最高 PVC 用量 %.1f%%", observed)
	check.Details = map[string]any{"series": metrics, "values": values}
	return check
}

func (inspector *ClusterInspector) certificateCheck(
	ctx context.Context,
	client kubernetes.Interface,
	target store.Target,
	thresholds func(string) store.InspectionThreshold,
) (store.InspectionCheck, error) {
	check := store.InspectionCheck{
		Key:    "cluster.certificate_expiry_days",
		Name:   "证书 / 令牌有效期",
		Unit:   "days",
		Metric: "cluster.certificate_expiry_days",
		Status: "ok",
	}
	type expiry struct {
		label string
		at    time.Time
	}
	expiries := make([]expiry, 0)
	for _, namespace := range []string{"business", "middleware"} {
		secrets, err := client.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			check.Status = "warn"
			check.Summary = fmt.Sprintf("读取 %s TLS Secret 失败：%v", namespace, err)
			return check, nil
		}
		for _, secret := range secrets.Items {
			if secret.Type != corev1.SecretTypeTLS {
				continue
			}
			certificate, parseErr := parsePEMCertificate(secret.Data["tls.crt"])
			if parseErr != nil {
				continue
			}
			expiries = append(expiries, expiry{label: namespace + "/" + secret.Name, at: certificate.NotAfter})
		}
	}
	if credentialExpiry, err := kubeconfigExpiry(target.KubeconfigPath, target.KubeContext); err == nil && !credentialExpiry.IsZero() {
		expiries = append(expiries, expiry{label: "kubeconfig", at: credentialExpiry})
	}
	if len(expiries) == 0 {
		check.Summary = "未发现可检查的证书或令牌"
		return check, nil
	}
	sort.Slice(expiries, func(i, j int) bool { return expiries[i].at.Before(expiries[j].at) })
	earliest := expiries[0]
	days := time.Until(earliest.at).Hours() / 24
	observed := math.Floor(days*10) / 10
	check.Observed = &observed
	threshold := thresholds(check.Key)
	if threshold.Warn == 0 && threshold.Crit == 0 {
		threshold = store.InspectionThreshold{Warn: 30, Crit: 7}
	}
	check.Threshold = float64Pointer(threshold.Warn)
	check.Status = lowerBoundStatus(observed, threshold)
	check.Summary = fmt.Sprintf("最早到期 %s：%s（%.1f 天）", earliest.label, earliest.at.Format(time.RFC3339), observed)
	details := make([]string, 0, len(expiries))
	for _, item := range expiries {
		details = append(details, fmt.Sprintf("%s %s", item.label, item.at.Format(time.RFC3339)))
	}
	check.Details = map[string]any{"expiries": details}
	return check, nil
}

func parsePEMCertificate(data []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("no PEM certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}

func kubeconfigExpiry(path, contextName string) (time.Time, error) {
	if strings.TrimSpace(path) == "" {
		return time.Time{}, nil
	}
	config, err := clientcmd.LoadFromFile(path)
	if err != nil {
		return time.Time{}, err
	}
	current := strings.TrimSpace(contextName)
	if current == "" {
		current = config.CurrentContext
	}
	kubeContext := config.Contexts[current]
	if kubeContext == nil {
		return time.Time{}, nil
	}
	authInfo := config.AuthInfos[kubeContext.AuthInfo]
	if authInfo == nil {
		return time.Time{}, nil
	}
	certData := authInfo.ClientCertificateData
	if len(certData) == 0 && authInfo.ClientCertificate != "" {
		certData, err = os.ReadFile(authInfo.ClientCertificate)
		if err != nil {
			return time.Time{}, err
		}
	}
	if len(certData) > 0 {
		certificate, err := parsePEMCertificate(certData)
		if err != nil {
			return time.Time{}, err
		}
		return certificate.NotAfter, nil
	}
	token := strings.TrimSpace(authInfo.Token)
	if token == "" && authInfo.TokenFile != "" {
		data, readErr := os.ReadFile(authInfo.TokenFile)
		if readErr != nil {
			return time.Time{}, readErr
		}
		token = strings.TrimSpace(string(data))
	}
	if token == "" {
		return time.Time{}, nil
	}
	return jwtExpiry(token)
}

func jwtExpiry(token string) (time.Time, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, err
	}
	var claims struct {
		ExpiresAt float64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, err
	}
	if claims.ExpiresAt <= 0 {
		return time.Time{}, nil
	}
	return time.Unix(int64(claims.ExpiresAt), 0).UTC(), nil
}

func nodeReady(node *corev1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func podCrashLooping(pod *corev1.Pod) bool {
	for _, status := range pod.Status.InitContainerStatuses {
		if status.State.Waiting != nil && status.State.Waiting.Reason == "CrashLoopBackOff" {
			return true
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.State.Waiting != nil && status.State.Waiting.Reason == "CrashLoopBackOff" {
			return true
		}
	}
	return false
}

func podWorkloadName(pod *corev1.Pod) string {
	for _, key := range []string{"app.kubernetes.io/name", "app", "k8s-app", "workload"} {
		if value := strings.TrimSpace(pod.Labels[key]); value != "" {
			return value
		}
	}
	if owner := metav1.GetControllerOf(pod); owner != nil {
		return owner.Name
	}
	return pod.Name
}

func upperBoundStatus(observed float64, threshold store.InspectionThreshold) string {
	switch {
	case threshold.Crit > 0 && observed >= threshold.Crit:
		return "crit"
	case threshold.Warn > 0 && observed >= threshold.Warn:
		return "warn"
	default:
		return "ok"
	}
}

func lowerBoundStatus(observed float64, threshold store.InspectionThreshold) string {
	switch {
	case threshold.Crit > 0 && observed <= threshold.Crit:
		return "crit"
	case threshold.Warn > 0 && observed <= threshold.Warn:
		return "warn"
	default:
		return "ok"
	}
}

func float64Pointer(value float64) *float64 {
	return &value
}

func limitNames(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}

type prometheusResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Value  []json.RawMessage `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

func queryPrometheus(ctx context.Context, httpClient *http.Client, baseURL, query string) ([]map[string]string, []float64, error) {
	endpoint, err := url.Parse(strings.TrimRight(baseURL, "/") + "/api/v1/query")
	if err != nil {
		return nil, nil, err
	}
	values := endpoint.Query()
	values.Set("query", query)
	endpoint.RawQuery = values.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("prometheus returned %s", response.Status)
	}
	var payload prometheusResponse
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, nil, err
	}
	metrics := make([]map[string]string, 0, len(payload.Data.Result))
	numbers := make([]float64, 0, len(payload.Data.Result))
	for _, result := range payload.Data.Result {
		if len(result.Value) < 2 {
			continue
		}
		var raw string
		if err := json.Unmarshal(result.Value[1], &raw); err != nil {
			continue
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			continue
		}
		metrics = append(metrics, result.Metric)
		numbers = append(numbers, value)
	}
	return metrics, numbers, nil
}
