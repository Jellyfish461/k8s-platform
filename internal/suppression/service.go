package suppression

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"

	"k8s-platform/internal/ruleset"
	"k8s-platform/internal/store"
)

type IncidentReader interface {
	GetIncident(ctx context.Context, id string) (store.IncidentDetail, error)
}

type RuleStore interface {
	ListSuppressionRules(ctx context.Context) ([]store.SuppressionRuleRecord, error)
	UpsertSuppressionRules(ctx context.Context, rules []store.SuppressionRuleRecord) (int, error)
}

type SuppressionStore interface {
	ApplySignalSuppressions(
		ctx context.Context,
		incidentID string,
		updates []store.SignalSuppression,
		maxSeverity func(...string) string,
	) (store.Incident, error)
}

type DependencyStore interface {
	GetTarget(ctx context.Context, id string) (store.Target, error)
	ListTargets(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error)
	ListIncidents(ctx context.Context, filter store.IncidentFilter) (store.IncidentPage, error)
}

type Service struct {
	incidents    IncidentReader
	rules        RuleStore
	suppressions SuppressionStore
	dependencies DependencyStore
	maxSeverity  func(...string) string
	logger       *slog.Logger
}

type Option func(*Service)

func WithMaxSeverity(maxSeverity func(...string) string) Option {
	return func(service *Service) {
		if maxSeverity != nil {
			service.maxSeverity = maxSeverity
		}
	}
}

func WithLogger(logger *slog.Logger) Option {
	return func(service *Service) {
		if logger != nil {
			service.logger = logger
		}
	}
}

func WithDependencies(store DependencyStore) Option {
	return func(service *Service) {
		service.dependencies = store
	}
}

func NewService(
	incidents IncidentReader,
	rules RuleStore,
	suppressions SuppressionStore,
	options ...Option,
) *Service {
	service := &Service{
		incidents:    incidents,
		rules:        rules,
		suppressions: suppressions,
		maxSeverity:  canonicalMaxSeverity,
		logger:       slog.Default(),
	}
	for _, option := range options {
		option(service)
	}
	return service
}

func (s *Service) Seed(ctx context.Context, definitions fs.FS) (int, error) {
	return Seed(ctx, s.rules, definitions)
}

func Seed(ctx context.Context, ruleStore RuleStore, definitions fs.FS) (int, error) {
	return ruleset.Seed(
		ctx,
		definitions,
		"suppression",
		Parse,
		func(rule Rule, name, source string) (store.SuppressionRuleRecord, error) {
			record, err := rule.Record(name)
			if err != nil {
				return store.SuppressionRuleRecord{}, err
			}
			record.YAML = source
			return record, nil
		},
		ruleStore.UpsertSuppressionRules,
	)
}

func (s *Service) Apply(ctx context.Context, incidentID string) error {
	if strings.TrimSpace(incidentID) == "" {
		return nil
	}
	detail, err := s.incidents.GetIncident(ctx, incidentID)
	if err != nil {
		return err
	}
	if !detail.Incident.CanReceiveSignal() {
		return nil
	}
	records, err := s.rules.ListSuppressionRules(ctx)
	if err != nil {
		return err
	}
	definitions := make([]Rule, 0, len(records))
	for _, record := range records {
		rule, err := RuleFromRecord(record)
		if err != nil {
			s.logger.Warn("skip invalid suppression rule", "rule", record.ID, "error", err)
			continue
		}
		definitions = append(definitions, rule)
	}
	decisions := Evaluate(detail, definitions)
	if dependencyDecisions, err := s.dependencyDecisions(ctx, detail); err != nil {
		s.logger.Warn("evaluate dependency suppressions failed", "incident", incidentID, "error", err)
	} else {
		decisions = mergeDecisions(decisions, dependencyDecisions)
	}
	suppressed := make(map[string]struct{}, len(decisions))
	for _, decision := range decisions {
		suppressed[decision.SignalID] = struct{}{}
	}

	severities := make([]string, 0, len(detail.Signals))
	for _, signal := range detail.Signals {
		if signal.Suppressed {
			continue
		}
		if _, ok := suppressed[signal.ID]; ok {
			continue
		}
		if severity := strings.TrimSpace(signal.Severity); severity != "" {
			severities = append(severities, severity)
		}
	}
	incidentSeverity := detail.Incident.Severity
	if len(severities) > 0 {
		if computed := strings.TrimSpace(s.maxSeverity(severities...)); computed != "" {
			incidentSeverity = computed
		}
	}

	if len(decisions) == 0 && incidentSeverity == detail.Incident.Severity {
		return nil
	}
	updates := make([]store.SignalSuppression, 0, len(decisions))
	for _, decision := range decisions {
		updates = append(updates, store.SignalSuppression{
			SignalID:         decision.SignalID,
			SuppressedBy:     decision.SuppressedBy,
			Reason:           decision.Reason,
			ExternalUpstream: decision.ExternalUpstream,
		})
	}
	if _, err := s.suppressions.ApplySignalSuppressions(ctx, incidentID, updates, s.maxSeverity); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil
		}
		return err
	}
	return nil
}

func canonicalMaxSeverity(values ...string) string {
	rank := map[string]int{"critical": 3, "warning": 2, "info": 1}
	best := ""
	bestRank := 0
	for _, value := range values {
		severity := strings.ToLower(strings.TrimSpace(value))
		if rank[severity] > bestRank {
			best = severity
			bestRank = rank[severity]
		}
	}
	return best
}
