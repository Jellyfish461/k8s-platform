package inspection

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/store"
)

type Repository interface {
	store.TargetRepository
	store.InspectionRepository
}

type Ingestor interface {
	SubmitFinding(ctx context.Context, signal convergence.FindingSignal) (store.AlertIngest, error)
}

type Inspector interface {
	Inspect(
		ctx context.Context,
		target store.Target,
		thresholds func(checkKey string) store.InspectionThreshold,
	) ([]store.InspectionCheck, map[string]any, error)
}

type Runner interface {
	RunOnce(ctx context.Context, now time.Time) ([]store.InspectionReport, []store.Signal, error)
}

type Scheduler struct {
	repo      Repository
	inspector Inspector
	cluster   Inspector
	ingestor  Ingestor
	cfg       Config
	redis     redis.UniversalClient
	logger    *slog.Logger
	now       func() time.Time
	lockTTL   time.Duration
	cron      *cron.Cron
	schedule  cron.Schedule
}

func WithClusterInspector(inspector Inspector) func(*Scheduler) {
	return func(scheduler *Scheduler) {
		scheduler.cluster = inspector
	}
}

func NewScheduler(
	repo Repository,
	inspector Inspector,
	ingestor Ingestor,
	cfg Config,
	redisClient redis.UniversalClient,
	logger *slog.Logger,
	options ...func(*Scheduler),
) (*Scheduler, error) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	schedule, err := parser.Parse(cfg.Schedule)
	if err != nil {
		return nil, fmt.Errorf("parse inspection schedule: %w", err)
	}
	if repo == nil || inspector == nil || ingestor == nil || redisClient == nil {
		return nil, fmt.Errorf("inspection scheduler dependencies must not be nil")
	}
	if cfg.Retention <= 0 {
		return nil, fmt.Errorf("inspection retention must be positive")
	}
	if logger == nil {
		logger = slog.Default()
	}
	scheduler := &Scheduler{
		repo:      repo,
		inspector: inspector,
		ingestor:  ingestor,
		cfg:       cfg,
		redis:     redisClient,
		logger:    logger,
		now:       func() time.Time { return time.Now().UTC() },
		lockTTL:   10 * time.Minute,
		cron: cron.New(cron.WithParser(parser), cron.WithChain(
			cron.Recover(cronLogger{logger: logger}),
			cron.SkipIfStillRunning(cronLogger{logger: logger}),
		)),
		schedule: schedule,
	}
	for _, option := range options {
		option(scheduler)
	}
	return scheduler, nil
}

func (s *Scheduler) Start(ctx context.Context) {
	if _, err := s.cron.AddFunc(s.cfg.Schedule, func() { s.Run(ctx) }); err != nil {
		s.logger.Error("register inspection schedule failed", "error", err)
		return
	}
	s.cron.Start()
}

func (s *Scheduler) Stop() context.Context {
	return s.cron.Stop()
}

func (s *Scheduler) Run(ctx context.Context) {
	if _, _, err := s.RunOnce(ctx, s.now()); err != nil {
		s.logger.Warn("inspection run failed", "error", err)
	}
}

func (s *Scheduler) RunOnce(ctx context.Context, now time.Time) ([]store.InspectionReport, []store.Signal, error) {
	now = now.UTC()
	lock, err := s.acquireLock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer lock.release(context.WithoutCancel(ctx))

	expired, err := s.repo.DeleteInspectionReportsBefore(ctx, now.Add(-s.cfg.Retention))
	if err != nil {
		return nil, nil, err
	}
	if expired > 0 {
		s.logger.Info("deleted expired inspection reports", "count", expired)
	}

	page, err := s.repo.ListTargets(ctx, store.TargetFilter{Kind: "middleware", Page: 1, PageSize: 100})
	if err != nil {
		return nil, nil, fmt.Errorf("list middleware targets: %w", err)
	}
	reports := make([]store.InspectionReport, 0, len(page.Items))
	findings := make([]store.Signal, 0)
	var runErr error
	for _, target := range page.Items {
		report, signals, err := s.inspectTarget(ctx, target, now, s.inspector)
		if err != nil {
			runErr = err
			continue
		}
		reports = append(reports, report)
		findings = append(findings, signals...)
	}
	if s.cluster != nil {
		clusterPage, err := s.repo.ListTargets(ctx, store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 100})
		if err != nil {
			return reports, findings, fmt.Errorf("list cluster targets: %w", err)
		}
		for _, target := range clusterPage.Items {
			report, signals, err := s.inspectTarget(ctx, target, now, s.cluster)
			if err != nil {
				runErr = err
				continue
			}
			reports = append(reports, report)
			findings = append(findings, signals...)
		}
	}
	return reports, findings, runErr
}

var ErrLocked = fmt.Errorf("inspection run already locked")

func (s *Scheduler) inspectTarget(
	ctx context.Context,
	target store.Target,
	startedAt time.Time,
	inspector Inspector,
) (store.InspectionReport, []store.Signal, error) {
	checks, _, err := inspector.Inspect(ctx, target, s.cfg.Threshold)
	if err != nil {
		return store.InspectionReport{}, nil, err
	}
	status := "ok"
	findingsCount := 0
	for _, check := range checks {
		if check.Status == "warn" && status != "crit" {
			status = "warn"
		}
		if check.Status == "crit" {
			status = "crit"
		}
		if check.Status != "ok" {
			findingsCount++
		}
	}

	report, err := s.repo.CreateInspectionReport(ctx, store.InspectionReport{
		TargetID:           target.ID,
		TargetName:         target.Name,
		TargetType:         reportTargetType(target),
		Status:             status,
		StartedAt:          startedAt,
		FinishedAt:         startedAt,
		CheckCount:         len(checks),
		RetentionExpiresAt: startedAt.Add(s.cfg.Retention),
	}, checks)
	if err != nil {
		return store.InspectionReport{}, nil, err
	}

	signals := make([]store.Signal, 0, findingsCount)
	for index := range report.Checks {
		check := report.Checks[index]
		if check.Status == "ok" {
			if err := s.repo.ResolveInspectionFinding(ctx, check.ID); err != nil {
				return store.InspectionReport{}, nil, err
			}
			continue
		}
		severity := "warning"
		if check.Status == "crit" {
			severity = "critical"
		}
		result, err := s.ingestor.SubmitFinding(ctx, convergence.NewFindingSignal(s.findingAlert(report, target, check, severity, startedAt)))
		if err != nil {
			return store.InspectionReport{}, nil, fmt.Errorf("ingest finding %s: %w", check.Key, err)
		}
		if err := s.repo.RecordInspectionFinding(ctx, report.ID, check.ID, result.Signal.ID, severity); err != nil {
			return store.InspectionReport{}, nil, err
		}
		signals = append(signals, result.Signal)
	}

	finishedAt := s.now()
	if finishedAt.Before(startedAt) {
		finishedAt = startedAt
	}
	if err := s.repo.FinishInspectionReport(ctx, report.ID, status, reportSummary(report.Checks), finishedAt, len(signals)); err != nil {
		return store.InspectionReport{}, nil, err
	}
	report.Status = status
	report.FinishedAt = finishedAt
	report.FindingsCount = len(signals)
	report.Summary = reportSummary(checks)
	return report, signals, nil
}

func (s *Scheduler) findingAlert(
	report store.InspectionReport,
	target store.Target,
	check store.InspectionCheck,
	severity string,
	now time.Time,
) store.AlertInput {
	fingerprint := fmt.Sprintf("finding:%s:%s", check.Key, report.TargetID)
	groupKey := convergence.GroupKey(report.TargetID, "middleware", report.TargetType, "", "")
	namespace := "middleware"
	workload := report.TargetType
	pod := ""
	node := ""
	objectKey := ""
	if target.Kind == "cluster" {
		namespace = detailString(check.Details, "namespace")
		workload = detailString(check.Details, "workload")
		pod = detailString(check.Details, "pod")
		node = detailString(check.Details, "node")
		objectKey = detailString(check.Details, "object_key")
		fallback := check.Key
		if objectKey != "" {
			fallback += "/" + objectKey
		}
		groupKey = convergence.GroupKey(report.TargetID, "", "", "", fallback)
	}
	labels := map[string]string{
		"check":       check.Key,
		"check_item":  check.Key,
		"target_id":   report.TargetID,
		"target_type": report.TargetType,
		"target_kind": target.Kind,
		"severity":    severity,
	}
	if namespace != "" {
		labels["namespace"] = namespace
	}
	if workload != "" {
		labels["workload"] = workload
	}
	if pod != "" {
		labels["pod"] = pod
	}
	if node != "" {
		labels["node"] = node
	}
	if objectKey != "" {
		labels["object"] = objectKey
	}
	return store.AlertInput{
		Fingerprint: fingerprint,
		Kind:        "finding",
		Source:      "inspection",
		Name:        check.Name,
		Message:     check.Summary,
		Summary:     fmt.Sprintf("%s：%s", report.TargetName, check.Summary),
		Severity:    severity,
		Status:      "firing",
		GroupKey:    groupKey,
		Namespace:   namespace,
		Workload:    workload,
		Node:        node,
		Pod:         pod,
		TargetID:    report.TargetID,
		Labels:      labels,
		Annotations: map[string]string{
			"report_id": report.ID,
			"check_id":  check.ID,
			"metric":    check.Metric,
		},
		StartsAt: now,
		LastSeen: now,
	}
}

func detailString(details map[string]any, key string) string {
	if details == nil {
		return ""
	}
	value, ok := details[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

func reportTargetType(target store.Target) string {
	if target.Kind == "cluster" {
		return "cluster"
	}
	return target.Type
}

func reportSummary(checks []store.InspectionCheck) string {
	ok, warn, crit := 0, 0, 0
	for _, check := range checks {
		switch check.Status {
		case "warn":
			warn++
		case "crit":
			crit++
		default:
			ok++
		}
	}
	if warn == 0 && crit == 0 {
		return fmt.Sprintf("全部 %d 项检查通过", ok)
	}
	return fmt.Sprintf("OK %d / WARN %d / CRIT %d", ok, warn, crit)
}

type inspectionLock struct {
	release func(context.Context)
}

type cronLogger struct {
	logger *slog.Logger
}

func (l cronLogger) Error(err error, msg string, keysAndValues ...any) {
	args := append([]any{"error", err.Error()}, keysAndValues...)
	l.logger.Error(msg, args...)
}

func (l cronLogger) Info(msg string, keysAndValues ...any) {
	l.logger.Info(msg, keysAndValues...)
}

func (s *Scheduler) acquireLock(ctx context.Context) (inspectionLock, error) {
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return inspectionLock{}, fmt.Errorf("generate inspection lock token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	key := lockKey(s.cfg.Schedule)
	ok, err := s.redis.SetNX(ctx, key, token, s.lockTTL).Result()
	if err != nil {
		return inspectionLock{}, fmt.Errorf("acquire inspection lock: %w", err)
	}
	if !ok {
		return inspectionLock{}, fmt.Errorf("%w", ErrLocked)
	}
	script := redis.NewScript(`
		if redis.call("GET", KEYS[1]) == ARGV[1] then
			return redis.call("DEL", KEYS[1])
		end
		return 0
	`)
	return inspectionLock{release: func(ctx context.Context) {
		if err := script.Run(ctx, s.redis, []string{key}, token).Err(); err != nil {
			s.logger.Warn("release inspection lock failed", "error", err)
		}
	}}, nil
}

func lockKey(schedule string) string {
	digest := sha256.Sum256([]byte(schedule))
	return "inspection:lock:" + hex.EncodeToString(digest[:])
}
