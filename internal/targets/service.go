package targets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/middleware"
	"k8s-platform/internal/store"
)

type Service struct {
	repo       store.TargetRepository
	clients    kube.ClientProvider
	logger     *slog.Logger
	middleware *middleware.Manager
}

func NewService(repo store.TargetRepository, clients kube.ClientProvider, logger *slog.Logger, options ...Option) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	service := &Service{repo: repo, clients: clients, logger: logger}
	for _, option := range options {
		option(service)
	}
	return service
}

type Option func(*Service)

func WithMiddleware(manager *middleware.Manager) Option {
	return func(service *Service) {
		service.middleware = manager
	}
}

func (s *Service) List(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error) {
	return s.repo.ListTargets(ctx, filter)
}

func (s *Service) Get(ctx context.Context, id string) (store.Target, error) {
	return s.repo.GetTarget(ctx, id)
}

func (s *Service) Create(ctx context.Context, input store.TargetInput) (store.Target, error) {
	input.Profile = normalizeClusterProfile(input.Profile)
	if err := validateInput(input); err != nil {
		return store.Target{}, err
	}
	if err := s.validateClusterReference(ctx, input); err != nil {
		return store.Target{}, err
	}
	return s.repo.CreateTarget(ctx, input)
}

func (s *Service) Update(ctx context.Context, id string, input store.TargetInput) (store.Target, error) {
	input.Profile = normalizeClusterProfile(input.Profile)
	if err := validateInput(input); err != nil {
		return store.Target{}, err
	}
	if err := s.validateClusterReference(ctx, input); err != nil {
		return store.Target{}, err
	}
	return s.repo.UpdateTarget(ctx, id, input)
}

func (s *Service) Delete(ctx context.Context, id string) error {
	return s.repo.DeleteTarget(ctx, id)
}

func (s *Service) TestConnection(ctx context.Context, id string) (store.TargetConnectionResult, store.TargetStatus, error) {
	target, err := s.repo.GetTarget(ctx, id)
	if err != nil {
		return store.TargetConnectionResult{}, store.TargetStatus{}, err
	}
	result, status, err := s.check(ctx, target)
	if err != nil {
		return store.TargetConnectionResult{}, store.TargetStatus{}, err
	}
	return result, status, nil
}

func (s *Service) Status(ctx context.Context, id string) (store.TargetStatus, error) {
	_, status, err := s.TestConnection(ctx, id)
	return status, err
}

func (s *Service) EnsureClusterTarget(ctx context.Context, input store.BootstrapClusterTarget) error {
	return s.repo.EnsureClusterTarget(ctx, input)
}

func (s *Service) RotateAlertIngress(ctx context.Context, id string) (string, store.Target, error) {
	target, err := s.repo.GetTarget(ctx, id)
	if err != nil {
		return "", store.Target{}, err
	}
	if target.Kind != "cluster" {
		return "", store.Target{}, fmt.Errorf("只有 cluster 目标可以配置告警入站凭据")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", store.Target{}, fmt.Errorf("generate alert ingress token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if err := s.repo.UpdateTargetAlertTokenHash(ctx, id, hashAlertToken(token)); err != nil {
		return "", store.Target{}, err
	}
	target, err = s.repo.GetTarget(ctx, id)
	if err != nil {
		return "", store.Target{}, err
	}
	return token, target, nil
}

func (s *Service) AuthenticateAlertIngress(ctx context.Context, id, token string) (store.Target, error) {
	target, err := s.repo.GetTarget(ctx, strings.TrimSpace(id))
	if err != nil {
		return store.Target{}, err
	}
	if target.Kind != "cluster" {
		return store.Target{}, ErrInvalidAlertIngress
	}
	if target.AlertTokenHash == "" || strings.TrimSpace(token) == "" {
		return store.Target{}, ErrInvalidAlertIngress
	}
	if subtle.ConstantTimeCompare([]byte(target.AlertTokenHash), []byte(hashAlertToken(token))) != 1 {
		return store.Target{}, ErrInvalidAlertIngress
	}
	return target, nil
}

func (s *Service) DefaultAlertIngressTarget(ctx context.Context) (store.Target, error) {
	page, err := s.repo.ListTargets(ctx, store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 2})
	if err != nil {
		return store.Target{}, err
	}
	switch {
	case page.Total == 0 || len(page.Items) == 0:
		return store.Target{}, ErrAlertIngressTargetMissing
	case page.Total > 1 || len(page.Items) > 1:
		return store.Target{}, ErrAlertIngressTargetAmbiguous
	default:
		return page.Items[0], nil
	}
}

var (
	ErrInvalidAlertIngress         = errors.New("告警入站凭据无效")
	ErrAlertIngressTargetMissing   = errors.New("未配置 cluster 目标")
	ErrAlertIngressTargetAmbiguous = errors.New("存在多个 cluster 目标，必须使用目标专属入站路径")
)

func hashAlertToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func (s *Service) check(ctx context.Context, target store.Target) (store.TargetConnectionResult, store.TargetStatus, error) {
	checkedAt := time.Now().UTC()
	status := store.TargetStatus{
		TargetID:  target.ID,
		Status:    "unknown",
		CheckedAt: checkedAt,
		Checks:    []store.TargetCheck{},
	}
	result := store.TargetConnectionResult{
		TargetID:  target.ID,
		Status:    "unknown",
		CheckedAt: checkedAt,
	}

	if target.Kind != "cluster" && target.Kind != "middleware" {
		message := "不支持的目标类型"
		result.Message = message
		status.Summary = message
		status.Checks = append(status.Checks, store.TargetCheck{
			Key:     "connector",
			Label:   "连接器",
			Status:  "warn",
			Message: message,
		})
		if err := s.repo.UpdateTargetStatus(ctx, target.ID, "unknown", message, 0, checkedAt); err != nil {
			return result, status, err
		}
		return result, status, nil
	}

	if target.Kind == "middleware" {
		if s.middleware == nil {
			message := "中间件采集器未配置"
			return connectionResult(result, status, "unknown", 0, message, []store.TargetCheck{{
				Key: "connector", Label: "连接器", Status: "crit", Message: message,
			}}, nil)
		}
		start := time.Now()
		checks, details, err := s.middleware.Collect(ctx, target)
		latencyMS := int(time.Since(start).Milliseconds())
		connectionStatus := "connected"
		message := "中间件采集成功"
		if err != nil {
			connectionStatus = "degraded"
			message = err.Error()
		}
		result, status, _ = connectionResult(result, status, connectionStatus, latencyMS, message, checks, details)
		lastError := ""
		if err != nil {
			lastError = message
		}
		if err := s.repo.UpdateTargetStatus(ctx, target.ID, connectionStatus, lastError, latencyMS, checkedAt); err != nil {
			s.logger.Warn("update target status failed", "target", target.ID, "error", err)
		}
		return result, status, nil
	}

	connectionStatus, latencyMS, message, checkErr := kube.CheckCluster(ctx, s.clients, target.KubeconfigPath, target.KubeContext)
	result.Status = connectionStatus
	result.LatencyMS = latencyMS
	result.Message = message
	result.OK = checkErr == nil
	status.Status = connectionStatus
	status.LatencyMS = latencyMS
	status.Summary = message
	checkStatus := "ok"
	if checkErr != nil {
		checkStatus = "crit"
	}
	status.Checks = append(status.Checks, store.TargetCheck{
		Key:     "kube_api",
		Label:   "Kubernetes API",
		Status:  checkStatus,
		Message: message,
	})
	status.Details = map[string]any{"kubeconfig_configured": strings.TrimSpace(target.KubeconfigPath) != ""}
	lastError := ""
	if checkErr != nil {
		lastError = message
	}
	if err := s.repo.UpdateTargetStatus(ctx, target.ID, connectionStatus, lastError, latencyMS, checkedAt); err != nil {
		s.logger.Warn("update target status failed", "target", target.ID, "error", err)
	}
	return result, status, nil
}

func connectionResult(
	result store.TargetConnectionResult,
	status store.TargetStatus,
	connectionStatus string,
	latencyMS int,
	message string,
	checks []store.TargetCheck,
	details map[string]any,
) (store.TargetConnectionResult, store.TargetStatus, error) {
	if checks == nil {
		checks = []store.TargetCheck{}
	}
	result.Status = connectionStatus
	result.OK = connectionStatus == "connected"
	result.LatencyMS = latencyMS
	result.Message = message
	status.Status = connectionStatus
	status.LatencyMS = latencyMS
	status.Summary = message
	status.Checks = checks
	status.Details = details
	return result, status, nil
}

func validateInput(input store.TargetInput) error {
	kind := strings.TrimSpace(input.Kind)
	switch kind {
	case "cluster":
		if strings.TrimSpace(input.Name) == "" {
			return errors.New("目标名称不能为空")
		}
		if strings.TrimSpace(input.ClusterID) != "" {
			return errors.New("cluster 目标不能设置 cluster_id")
		}
		if strings.TrimSpace(input.KubeconfigPath) == "" {
			return errors.New("cluster 目标需要 kubeconfig_path")
		}
		if err := validateEndpointURL("prometheus_url", input.PrometheusURL); err != nil {
			return err
		}
		if err := validateEndpointURL("loki_url", input.LokiURL); err != nil {
			return err
		}
		if err := validateClusterProfile(input.Profile); err != nil {
			return err
		}
	case "middleware":
		if strings.TrimSpace(input.Name) == "" {
			return errors.New("目标名称不能为空")
		}
		switch strings.TrimSpace(input.Type) {
		case "redis", "kafka", "mysql", "nginx":
		default:
			return fmt.Errorf("不支持的中间件类型 %q", input.Type)
		}
		if strings.TrimSpace(input.Address) == "" {
			return errors.New("middleware 目标需要 address")
		}
		if strings.TrimSpace(input.ClusterID) == "" {
			return errors.New("middleware 目标需要 cluster_id")
		}
		if strings.Contains(input.Address, "@") {
			return errors.New("middleware address 不能包含凭据")
		}
		if input.Port < 1 || input.Port > 65535 {
			return errors.New("middleware 目标需要 1-65535 的 port")
		}
		if input.SecretRef != nil && strings.TrimSpace(input.SecretRef.Name) == "" {
			return errors.New("secret_ref.name 不能为空")
		}
		if input.SecretRef == nil {
			return errors.New("middleware 目标需要 secret_ref")
		}
		if strings.TrimSpace(input.SecretRef.Namespace) == "" {
			return errors.New("middleware secret_ref.namespace 不能为空")
		}
		if len(input.SecretRef.Keys) == 0 {
			return errors.New("middleware 目标需要至少一个 secret_ref.key")
		}
		if hasDuplicateKeys(input.SecretRef.Keys) {
			return errors.New("secret_ref.keys 不能重复")
		}
		requiredKey := ""
		switch strings.TrimSpace(input.Type) {
		case "redis":
			requiredKey = "redis-password"
		case "mysql":
			requiredKey = "mysql-password"
		}
		if requiredKey != "" && !containsString(input.SecretRef.Keys, requiredKey) {
			return fmt.Errorf("%s 目标需要 secret_ref key %s", input.Type, requiredKey)
		}
		if input.Profile != nil {
			return errors.New("只有 cluster 目标可以设置集群档案")
		}
	default:
		return fmt.Errorf("不支持的目标类型 %q", input.Kind)
	}
	return nil
}

func normalizeClusterProfile(profile *store.ClusterProfile) *store.ClusterProfile {
	if profile == nil {
		return nil
	}
	profile.Purpose = strings.TrimSpace(profile.Purpose)
	profile.Environment = strings.TrimSpace(profile.Environment)
	profile.Owner = strings.TrimSpace(profile.Owner)
	profile.OnCall = strings.TrimSpace(profile.OnCall)
	profile.MaintenancePlan = strings.TrimSpace(profile.MaintenancePlan)
	profile.KeyWorkloads = normalizeStringList(profile.KeyWorkloads)
	profile.Dependencies = normalizeStringList(profile.Dependencies)
	profile.DependencyEdges = normalizeDependencyEdges(profile.DependencyEdges)
	profile.KnownQuirks = normalizeStringList(profile.KnownQuirks)
	if profile.Purpose == "" && profile.Environment == "" && profile.Owner == "" &&
		profile.OnCall == "" && profile.MaintenancePlan == "" &&
		len(profile.KeyWorkloads) == 0 && len(profile.Dependencies) == 0 &&
		len(profile.DependencyEdges) == 0 && len(profile.KnownQuirks) == 0 {
		return nil
	}
	return profile
}

func normalizeDependencyEdges(edges []store.DependencyEdge) []store.DependencyEdge {
	result := make([]store.DependencyEdge, 0, len(edges))
	seen := make(map[string]struct{}, len(edges))
	for _, edge := range edges {
		edge.Namespace = strings.TrimSpace(edge.Namespace)
		edge.Workload = strings.TrimSpace(edge.Workload)
		edge.UpstreamKind = strings.ToLower(strings.TrimSpace(edge.UpstreamKind))
		if edge.UpstreamKind == "" {
			edge.UpstreamKind = "middleware"
		}
		edge.Upstream = strings.TrimSpace(edge.Upstream)
		edge.UpstreamNamespace = strings.TrimSpace(edge.UpstreamNamespace)
		if edge.UpstreamKind == "workload" && edge.UpstreamNamespace == "" {
			edge.UpstreamNamespace = edge.Namespace
		}
		edge.Reason = strings.TrimSpace(edge.Reason)
		if edge.Workload == "" || edge.Upstream == "" {
			continue
		}
		key := strings.Join([]string{
			edge.Namespace, edge.Workload, edge.UpstreamKind, edge.Upstream, edge.UpstreamNamespace,
		}, "\x00")
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, edge)
	}
	return result
}

func normalizeStringList(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func validateClusterProfile(profile *store.ClusterProfile) error {
	if profile == nil {
		return nil
	}
	for field, value := range map[string]string{
		"purpose":          profile.Purpose,
		"environment":      profile.Environment,
		"owner":            profile.Owner,
		"oncall":           profile.OnCall,
		"maintenance_plan": profile.MaintenancePlan,
	} {
		if len([]rune(value)) > 1000 {
			return fmt.Errorf("集群档案 %s 超过 1000 字", field)
		}
	}
	for field, values := range map[string][]string{
		"key_workloads": profile.KeyWorkloads,
		"dependencies":  profile.Dependencies,
		"known_quirks":  profile.KnownQuirks,
	} {
		if len(values) > 20 {
			return fmt.Errorf("集群档案 %s 最多 20 项", field)
		}
		for _, value := range values {
			if len([]rune(value)) > 200 {
				return fmt.Errorf("集群档案 %s 单项超过 200 字", field)
			}
		}
	}
	if len(profile.DependencyEdges) > 50 {
		return errors.New("集群档案 dependency_edges 最多 50 项")
	}
	for _, edge := range profile.DependencyEdges {
		if edge.Workload == "" || edge.Upstream == "" {
			return errors.New("集群档案 dependency_edges 需要 workload 与 upstream")
		}
		switch edge.UpstreamKind {
		case "middleware", "workload":
		default:
			return fmt.Errorf("集群档案 dependency_edges.upstream_kind 不支持 %q", edge.UpstreamKind)
		}
		for field, value := range map[string]string{
			"namespace":          edge.Namespace,
			"workload":           edge.Workload,
			"upstream":           edge.Upstream,
			"upstream_namespace": edge.UpstreamNamespace,
			"reason":             edge.Reason,
		} {
			if len([]rune(value)) > 200 {
				return fmt.Errorf("集群档案 dependency_edges.%s 超过 200 字", field)
			}
		}
	}
	return nil
}

func (s *Service) validateClusterReference(ctx context.Context, input store.TargetInput) error {
	if strings.TrimSpace(input.Kind) != "middleware" {
		return nil
	}
	cluster, err := s.repo.GetTarget(ctx, strings.TrimSpace(input.ClusterID))
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("middleware 目标的 cluster_id 不存在")
	}
	if err != nil {
		return fmt.Errorf("读取 middleware 所属 cluster 失败: %w", err)
	}
	if cluster.Kind != "cluster" {
		return errors.New("middleware 目标必须指向 cluster 类型目标")
	}
	return nil
}

func hasDuplicateKeys(keys []string) bool {
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if _, exists := seen[key]; exists {
			return true
		}
		seen[key] = struct{}{}
	}
	return false
}

func containsString(values []string, expected string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == expected {
			return true
		}
	}
	return false
}

func validateEndpointURL(field, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("%s 不是有效的 URL", field)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%s 只支持 http/https", field)
	}
	if parsed.User != nil {
		return fmt.Errorf("%s 不能包含用户名或密码", field)
	}
	return nil
}
