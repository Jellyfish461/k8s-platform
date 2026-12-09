package rules

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

type IncidentReader interface {
	GetIncident(ctx context.Context, id string) (store.IncidentDetail, error)
}

type RuleStore interface {
	ListRules(ctx context.Context) ([]store.RuleRecord, error)
	UpsertRules(ctx context.Context, rules []store.RuleRecord) (int, error)
}

type DiagnosisStore interface {
	UpsertDiagnosis(ctx context.Context, diagnosis store.Diagnosis) (store.Diagnosis, error)
}

type IncidentLister interface {
	ListIncidentIDsWithoutDiagnosis(ctx context.Context, source string, limit int) ([]string, error)
}

type Service struct {
	incidents IncidentReader
	rules     RuleStore
	diagnoses DiagnosisStore
	now       func() time.Time
	logger    *slog.Logger
}

type Option func(*Service)

func WithClock(now func() time.Time) Option {
	return func(service *Service) {
		if now != nil {
			service.now = now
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
	diagnoses DiagnosisStore,
	options ...Option,
) *Service {
	service := &Service{
		incidents: incidents,
		rules:     rules,
		diagnoses: diagnoses,
		now:       func() time.Time { return time.Now().UTC() },
		logger:    slog.Default(),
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
		return 0, fmt.Errorf("rule definitions are required")
	}
	entries, err := fs.ReadDir(definitions, ".")
	if err != nil {
		return 0, fmt.Errorf("read rule directory: %w", err)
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
		return 0, fmt.Errorf("no rule YAML files found")
	}

	records := make([]store.RuleRecord, 0, len(names))
	seen := map[string]string{}
	for _, name := range names {
		data, err := fs.ReadFile(definitions, name)
		if err != nil {
			return 0, fmt.Errorf("read rule %s: %w", name, err)
		}
		rule, err := Parse(data)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		if previous, ok := seen[rule.ID]; ok {
			return 0, fmt.Errorf("%s: rule id %s already used by %s", name, rule.ID, previous)
		}
		seen[rule.ID] = name
		record, err := rule.Record(name)
		if err != nil {
			return 0, fmt.Errorf("%s: build rule record: %w", name, err)
		}
		record.YAML = string(data)
		records = append(records, record)
	}
	count, err := ruleStore.UpsertRules(ctx, records)
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Service) Diagnose(ctx context.Context, incidentID string) (store.Diagnosis, error) {
	detail, err := s.incidents.GetIncident(ctx, incidentID)
	if err != nil {
		return store.Diagnosis{}, err
	}
	records, err := s.rules.ListRules(ctx)
	if err != nil {
		return store.Diagnosis{}, err
	}
	definitions := make([]Rule, 0, len(records))
	for _, record := range records {
		rule, err := RuleFromRecord(record)
		if err != nil {
			s.logger.Warn("skip invalid rule", "rule", record.ID, "error", err)
			continue
		}
		definitions = append(definitions, rule)
	}
	diagnosis := Evaluate(detail, definitions, s.now())
	return s.diagnoses.UpsertDiagnosis(ctx, diagnosis)
}

func (s *Service) Backfill(ctx context.Context, lister IncidentLister, batchSize int) (int, error) {
	if lister == nil {
		return 0, fmt.Errorf("incident lister is required")
	}
	if batchSize < 1 {
		batchSize = 500
	}
	total := 0
	for {
		ids, err := lister.ListIncidentIDsWithoutDiagnosis(ctx, "rules", batchSize)
		if err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		for _, id := range ids {
			if _, err := s.Diagnose(ctx, id); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					continue
				}
				return total, fmt.Errorf("backfill incident %s: %w", id, err)
			}
			total++
		}
		if len(ids) < batchSize {
			return total, nil
		}
	}
}
