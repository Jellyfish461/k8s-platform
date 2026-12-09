package suppression

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"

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

type Service struct {
	incidents    IncidentReader
	rules        RuleStore
	suppressions SuppressionStore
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
	if definitions == nil {
		return 0, fmt.Errorf("suppression rule definitions are required")
	}
	entries, err := fs.ReadDir(definitions, ".")
	if err != nil {
		return 0, fmt.Errorf("read suppression rule directory: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return 0, fmt.Errorf("no suppression rule YAML files found")
	}

	records := make([]store.SuppressionRuleRecord, 0, len(names))
	seen := map[string]string{}
	for _, name := range names {
		data, err := fs.ReadFile(definitions, name)
		if err != nil {
			return 0, fmt.Errorf("read suppression rule %s: %w", name, err)
		}
		rule, err := Parse(data)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		if previous, ok := seen[rule.ID]; ok {
			return 0, fmt.Errorf("%s: suppression rule id %s already used by %s", name, rule.ID, previous)
		}
		seen[rule.ID] = name
		record, err := rule.Record(name)
		if err != nil {
			return 0, fmt.Errorf("%s: build suppression rule record: %w", name, err)
		}
		record.YAML = string(data)
		records = append(records, record)
	}
	return ruleStore.UpsertSuppressionRules(ctx, records)
}

func (s *Service) Apply(ctx context.Context, incidentID string) error {
	if strings.TrimSpace(incidentID) == "" {
		return nil
	}
	detail, err := s.incidents.GetIncident(ctx, incidentID)
	if err != nil {
		return err
	}
	if detail.Incident.ClosedAt != nil || detail.Incident.SealedAt != nil {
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
			SignalID:     decision.SignalID,
			SuppressedBy: decision.SuppressedBy,
			Reason:       decision.Reason,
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
