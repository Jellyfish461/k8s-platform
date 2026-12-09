package targets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/store"
)

type Service struct {
	repo    store.TargetRepository
	clients kube.ClientProvider
	logger  *slog.Logger
}

func NewService(repo store.TargetRepository, clients kube.ClientProvider, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{repo: repo, clients: clients, logger: logger}
}

func (s *Service) List(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error) {
	return s.repo.ListTargets(ctx, filter)
}

func (s *Service) Get(ctx context.Context, id string) (store.Target, error) {
	return s.repo.GetTarget(ctx, id)
}

func (s *Service) Create(ctx context.Context, input store.TargetInput) (store.Target, error) {
	if err := validateInput(input); err != nil {
		return store.Target{}, err
	}
	return s.repo.CreateTarget(ctx, input)
}

func (s *Service) Update(ctx context.Context, id string, input store.TargetInput) (store.Target, error) {
	if err := validateInput(input); err != nil {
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

func (s *Service) EnsureBusinessTarget(ctx context.Context, kubeconfigPath, prometheusURL, lokiURL string) error {
	return s.repo.EnsureBusinessTarget(ctx, kubeconfigPath, prometheusURL, lokiURL)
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

	if target.Kind != "cluster" {
		message := "该目标类型的连接检查尚未开放"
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

	connectionStatus, latencyMS, message, checkErr := kube.CheckCluster(ctx, s.clients, target.KubeconfigPath)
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

func validateInput(input store.TargetInput) error {
	kind := strings.TrimSpace(input.Kind)
	switch kind {
	case "cluster":
		if strings.TrimSpace(input.Name) == "" {
			return errors.New("目标名称不能为空")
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
		if strings.Contains(input.Address, "@") {
			return errors.New("middleware address 不能包含凭据")
		}
		if input.Port < 1 || input.Port > 65535 {
			return errors.New("middleware 目标需要 1-65535 的 port")
		}
		if input.SecretRef != nil && strings.TrimSpace(input.SecretRef.Name) == "" {
			return errors.New("secret_ref.name 不能为空")
		}
	default:
		return fmt.Errorf("不支持的目标类型 %q", input.Kind)
	}
	return nil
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
