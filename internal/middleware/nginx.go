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
	TestConfig(ctx context.Context, kubeconfigPath, namespace string) (string, error)
}

type NginxCollector struct {
	tester         NginxConfigTester
	kubeconfigPath string
	client         *http.Client
}

func NewNginxCollector(tester NginxConfigTester, kubeconfigPath string) *NginxCollector {
	return &NginxCollector{
		tester:         tester,
		kubeconfigPath: kubeconfigPath,
		client:         &http.Client{Timeout: 5 * time.Second},
	}
}

func (c *NginxCollector) Name() string {
	return "nginx"
}

func (c *NginxCollector) Collect(ctx context.Context, target store.Target, _ Credentials) ([]store.TargetCheck, map[string]any, error) {
	if target.SecretRef == nil || strings.TrimSpace(target.SecretRef.Namespace) == "" {
		return nil, nil, fmt.Errorf("secret_ref.namespace is required for nginx config test")
	}
	url := fmt.Sprintf("http://%s/nginx_status", targetEndpoint(target))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create nginx_status request: %w", err)
	}
	response, err := c.client.Do(request)
	if err != nil {
		return nil, nil, fmt.Errorf("读取 nginx_status: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil {
		return nil, nil, fmt.Errorf("read nginx_status: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("nginx_status returned HTTP %d", response.StatusCode)
	}
	stub, err := parseStubStatus(string(body))
	if err != nil {
		return nil, nil, err
	}

	testOutput, testErr := c.tester.TestConfig(ctx, c.kubeconfigPath, target.SecretRef.Namespace)
	testStatus := "ok"
	testMessage := strings.TrimSpace(testOutput)
	if testErr != nil {
		testStatus = "crit"
		testMessage = strings.TrimSpace(testErr.Error())
		if testMessage == "" {
			testMessage = "nginx -t 执行失败"
		}
	}

	checks := []store.TargetCheck{
		{Key: "stub_status", Label: "stub_status", Status: "ok", Message: "nginx_status 可达"},
		{Key: "active_connections", Label: "活跃连接", Status: "ok", Value: float64(stub.ActiveConnections)},
		{Key: "requests", Label: "已处理请求", Status: "ok", Value: float64(stub.Requests)},
		{Key: "nginx_t", Label: "nginx -t", Status: testStatus, Message: testMessage},
	}
	details := map[string]any{
		"stub_status": map[string]any{
			"active_connections": stub.ActiveConnections,
			"accepts":            stub.Accepts,
			"handled":            stub.Handled,
			"requests":           stub.Requests,
			"reading":            stub.Reading,
			"writing":            stub.Writing,
			"waiting":            stub.Waiting,
		},
		"nginx_t": map[string]any{"status": testStatus, "output": testMessage},
	}
	return checks, details, nil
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
	return StubStatus{ActiveConnections: active, Accepts: accepts, Handled: handled, Requests: requests, Reading: reading, Writing: writing, Waiting: waiting}, nil
}
