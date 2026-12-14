package middleware

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

type NginxConfigTester interface {
	TestConfig(ctx context.Context, kubeconfigPath, namespace string, contextName ...string) (string, error)
}

type NginxCollector struct {
	tester  NginxConfigTester
	targets TargetLookup
	client  *http.Client
}

func NewNginxCollector(tester NginxConfigTester, targets TargetLookup) *NginxCollector {
	return &NginxCollector{
		tester:  tester,
		targets: targets,
		client:  &http.Client{Timeout: 5 * time.Second},
	}
}

func (collector *NginxCollector) Name() string {
	return "nginx"
}

type nginxReading struct {
	Stub              StubStatus
	ConfigTestPassed  bool
	ConfigTestStatus  string
	ConfigTestMessage string
}

func (collector *NginxCollector) Inspect(
	ctx context.Context,
	target store.Target,
	credentials Credentials,
	thresholds ThresholdResolver,
) ([]store.InspectionCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	_ = credentials
	_ = thresholds
	detail := "nginx 配置校验完成"
	check := inspectionCheck("nginx.config", "Nginx 配置校验", "nginx_config_test", reading.ConfigTestStatus, reading.ConfigTestMessage, detail, 0, 0, "", map[string]any{
		"nginx_t": map[string]any{"status": reading.ConfigTestStatus, "output": reading.ConfigTestMessage},
	})
	details := map[string]any{
		"stub_status": map[string]any{
			"active_connections": reading.Stub.ActiveConnections,
			"accepts":            reading.Stub.Accepts,
			"handled":            reading.Stub.Handled,
			"requests":           reading.Stub.Requests,
			"reading":            reading.Stub.Reading,
			"writing":            reading.Stub.Writing,
			"waiting":            reading.Stub.Waiting,
		},
		"nginx_t": map[string]any{"status": reading.ConfigTestStatus, "output": reading.ConfigTestMessage},
	}
	return []store.InspectionCheck{check}, details, nil
}

func (collector *NginxCollector) Collect(ctx context.Context, target store.Target, _ Credentials) ([]store.TargetCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	checks := []store.TargetCheck{
		{Key: "stub_status", Label: "stub_status", Status: "ok", Message: "nginx_status 可达"},
		{Key: "active_connections", Label: "活跃连接", Status: "ok", Value: float64(reading.Stub.ActiveConnections)},
		{Key: "requests", Label: "已处理请求", Status: "ok", Value: float64(reading.Stub.Requests)},
		{Key: "nginx_t", Label: "nginx -t", Status: reading.ConfigTestStatus, Message: reading.ConfigTestMessage},
	}
	details := map[string]any{
		"stub_status": map[string]any{
			"active_connections": reading.Stub.ActiveConnections,
			"accepts":            reading.Stub.Accepts,
			"handled":            reading.Stub.Handled,
			"requests":           reading.Stub.Requests,
			"reading":            reading.Stub.Reading,
			"writing":            reading.Stub.Writing,
			"waiting":            reading.Stub.Waiting,
		},
		"nginx_t": map[string]any{"status": reading.ConfigTestStatus, "output": reading.ConfigTestMessage},
	}
	return checks, details, nil
}

func (collector *NginxCollector) read(ctx context.Context, target store.Target) (nginxReading, error) {
	if target.SecretRef == nil || strings.TrimSpace(target.SecretRef.Namespace) == "" {
		return nginxReading{}, fmt.Errorf("secret_ref.namespace is required for nginx config test")
	}
	url := fmt.Sprintf("http://%s/nginx_status", targetEndpoint(target))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nginxReading{}, fmt.Errorf("create nginx_status request: %w", err)
	}
	response, err := collector.client.Do(request)
	if err != nil {
		return nginxReading{}, fmt.Errorf("读取 nginx_status: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil {
		return nginxReading{}, fmt.Errorf("read nginx_status: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return nginxReading{}, fmt.Errorf("nginx_status returned HTTP %d", response.StatusCode)
	}
	stub, err := parseStubStatus(string(body))
	if err != nil {
		return nginxReading{}, err
	}
	if collector.targets == nil {
		return nginxReading{}, fmt.Errorf("目标服务未配置")
	}
	cluster, err := collector.targets.GetTarget(ctx, target.ClusterID)
	if err != nil {
		return nginxReading{}, fmt.Errorf("读取 nginx 所属 cluster 失败: %w", err)
	}
	testOutput, testErr := collector.tester.TestConfig(ctx, cluster.KubeconfigPath, target.SecretRef.Namespace, cluster.KubeContext)
	status := "ok"
	message := strings.TrimSpace(testOutput)
	if testErr != nil {
		status = "crit"
		message = strings.TrimSpace(testErr.Error())
		if message == "" {
			message = "nginx -t 执行失败"
		}
	}
	return nginxReading{
		Stub: stub, ConfigTestPassed: testErr == nil,
		ConfigTestStatus: status, ConfigTestMessage: message,
	}, nil
}

type StubStatus struct {
	ActiveConnections int64
	Accepts           int64
	Handled           int64
	Requests          int64
	Reading           int64
	Writing           int64
	Waiting           int64
}

func parseStubStatus(raw string) (StubStatus, error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "Active connections:") {
		return StubStatus{}, fmt.Errorf("nginx_status 格式不正确")
	}
	active, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(lines[0], "Active connections:")), 10, 64)
	if err != nil {
		return StubStatus{}, fmt.Errorf("解析 nginx_status 活跃连接失败: %w", err)
	}
	var accepts, handled, requests int64
	if _, err := fmt.Sscanf(strings.TrimSpace(lines[2]), "%d %d %d", &accepts, &handled, &requests); err != nil {
		return StubStatus{}, fmt.Errorf("解析 nginx_status 请求计数失败: %w", err)
	}
	var reading, writing, waiting int64
	if _, err := fmt.Sscanf(strings.TrimSpace(lines[3]), "Reading: %d Writing: %d Waiting: %d", &reading, &writing, &waiting); err != nil {
		return StubStatus{}, fmt.Errorf("解析 nginx_status 连接状态失败: %w", err)
	}
	return StubStatus{
		ActiveConnections: active, Accepts: accepts, Handled: handled, Requests: requests,
		Reading: reading, Writing: writing, Waiting: waiting,
	}, nil
}
