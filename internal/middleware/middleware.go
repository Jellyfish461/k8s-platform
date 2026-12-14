package middleware

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s-platform/internal/store"
)

var ErrNotConfigured = errors.New("middleware collector is not configured")

type Credentials map[string]string

type CredentialProvider interface {
	Credentials(ctx context.Context, target store.Target) (Credentials, error)
}

type TargetLookup interface {
	GetTarget(ctx context.Context, id string) (store.Target, error)
}

type Collector interface {
	Name() string
	Collect(ctx context.Context, target store.Target, credentials Credentials) ([]store.TargetCheck, map[string]any, error)
}

type ThresholdResolver func(checkKey string) store.InspectionThreshold

type Module interface {
	Collector
	Inspect(
		ctx context.Context,
		target store.Target,
		credentials Credentials,
		thresholds ThresholdResolver,
	) ([]store.InspectionCheck, map[string]any, error)
}
type Manager struct {
	credentials CredentialProvider
	collectors  map[string]Collector
}

func NewManager(credentials CredentialProvider, collectors ...Collector) *Manager {
	registry := make(map[string]Collector)
	for _, collector := range collectors {
		name := collector.Name()
		if name == "" {
			continue
		}
		registry[name] = collector
	}
	return &Manager{credentials: credentials, collectors: registry}
}

func (m *Manager) Collect(ctx context.Context, target store.Target) ([]store.TargetCheck, map[string]any, error) {
	collector, ok := m.collectors[target.Type]
	if !ok || m.credentials == nil {
		return nil, nil, fmt.Errorf("%w for %s", ErrNotConfigured, target.Type)
	}
	credentials, err := m.credentials.Credentials(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	checks, details, err := collector.Collect(ctx, target, credentials)
	return checks, details, redactError(err, credentials)
}

func (m *Manager) Inspect(
	ctx context.Context,
	target store.Target,
	thresholds func(checkKey string) store.InspectionThreshold,
) ([]store.InspectionCheck, map[string]any, error) {
	module, ok := m.collectors[target.Type]
	if !ok || m.credentials == nil {
		return nil, nil, fmt.Errorf("%w for %s", ErrNotConfigured, target.Type)
	}
	moduleValue, implements := module.(Module)
	if !implements {
		return nil, nil, fmt.Errorf("%w: %s does not own inspection", ErrNotConfigured, target.Type)
	}
	credentials, err := m.credentials.Credentials(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	checks, details, err := moduleValue.Inspect(ctx, target, credentials, thresholds)
	return checks, details, redactError(err, credentials)
}

func redactError(err error, credentials Credentials) error {
	if err == nil || len(credentials) == 0 {
		return err
	}
	message := err.Error()
	for _, credential := range credentials {
		if credential == "" {
			continue
		}
		message = strings.ReplaceAll(message, credential, "[REDACTED]")
	}
	return errors.New(message)
}
