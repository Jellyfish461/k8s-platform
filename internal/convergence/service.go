package convergence

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"k8s-platform/internal/notify"
	"k8s-platform/internal/store"
	"k8s-platform/internal/suppression"
)

type Service struct {
	repo        Repository
	windows     WindowStore
	cfg         Config
	now         func() time.Time
	logger      *slog.Logger
	diagnoser   Diagnoser
	suppressor  Suppressor
	podResolver PodResolver
	notifier    notify.Notifier
	corpus      CorpusIndexer
}

type Option func(*Service)

type Diagnoser interface {
	Diagnose(ctx context.Context, incidentID string) (store.Diagnosis, error)
}

type Suppressor interface {
	Apply(ctx context.Context, incidentID string) error
	ResolveDependency(ctx context.Context, targetID, namespace, workload string) (suppression.DependencyMatch, bool, error)
}

type PodResolver interface {
	ResolvePod(ctx context.Context, targetID, namespace, pod string) (node, workload string, err error)
}

type CorpusIndexer interface {
	IndexClosedIncident(ctx context.Context, incidentID string) error
	IndexMissingClosedIncidentCorpora(ctx context.Context, limit int) (int, error)
}

type Repository interface {
	IngestAlert(ctx context.Context, alert store.AlertInput) (store.AlertIngest, error)
	FindRecentSignal(ctx context.Context, fingerprint string, since time.Time) (store.Signal, error)
	FindActiveSignal(ctx context.Context, fingerprint string) (store.Signal, error)
	GetIncident(ctx context.Context, id string) (store.IncidentDetail, error)
	RecordEventOccurrence(ctx context.Context, signalID, rawRef string, rawCount int, lastSeen time.Time, message, signalSeverity, incidentSeverity string) (store.Signal, store.Incident, error)
	SealIdleIncidents(ctx context.Context, idleBefore time.Time, sealWindow time.Duration) (int, error)
	CloseResolvedAlertIncidents(ctx context.Context, resolvedBefore time.Time, closeWindow time.Duration) ([]string, error)
	GetSignal(ctx context.Context, id string) (store.Signal, error)
	RecordSignalHit(ctx context.Context, signalID string, lastSeen, windowStart time.Time, signalSeverity, incidentSeverity string) (store.Signal, store.Incident, error)
	FindGroupIncident(ctx context.Context, alert store.AlertInput, groupKey string, since time.Time) (store.Incident, error)
	AttachSignalToIncident(ctx context.Context, alert store.AlertInput, incidentID string, observedAt time.Time, incidentSeverity string) (store.Incident, store.Signal, error)
	AttachSuppressedSignalToIncident(ctx context.Context, alert store.AlertInput, incidentID string, observedAt time.Time, suppressedBy, reason string, maxSeverity func(...string) string) (store.Incident, store.Signal, error)
	FindPreviousIncident(ctx context.Context, alert store.AlertInput, groupKey string) (store.Incident, error)
	CreateIncidentWithSignal(ctx context.Context, alert store.AlertInput, groupKey string, linkedIncidentIDs []string, observedAt time.Time) (store.Incident, store.Signal, error)
}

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

func WithDiagnoser(diagnoser Diagnoser) Option {
	return func(service *Service) {
		service.diagnoser = diagnoser
	}
}

func WithSuppressor(suppressor Suppressor) Option {
	return func(service *Service) {
		service.suppressor = suppressor
	}
}

func WithPodResolver(resolver PodResolver) Option {
	return func(service *Service) {
		service.podResolver = resolver
	}
}

func WithNotifier(notifier notify.Notifier) Option {
	return func(service *Service) {
		service.notifier = notifier
	}
}

func WithCorpusIndexer(indexer CorpusIndexer) Option {
	return func(service *Service) {
		service.corpus = indexer
	}
}

func NewService(repo Repository, windows WindowStore, cfg Config, options ...Option) *Service {
	service := &Service{
		repo:    repo,
		windows: windows,
		cfg:     cfg,
		now:     func() time.Time { return time.Now().UTC() },
		logger:  slog.Default(),
	}
	for _, option := range options {
		option(service)
	}
	return service
}

func (s *Service) Config() Config {
	return s.cfg
}

func (s *Service) submitAlert(ctx context.Context, alert store.AlertInput) (store.AlertIngest, error) {
	result, err := s.ingestAlert(ctx, alert)
	if err != nil {
		return result, err
	}
	if result.Resolved || result.Incident == nil {
		return result, nil
	}
	if err := s.applySuppression(ctx, incidentIDForResult(result)); err != nil {
		return result, err
	}
	if err := s.refreshDiagnosis(ctx, incidentIDForResult(result)); err != nil {
		return result, err
	}
	return result, nil
}

func (s *Service) ingestAlert(ctx context.Context, alert store.AlertInput) (store.AlertIngest, error) {
	now := s.now().UTC()
	if strings.TrimSpace(alert.Fingerprint) == "" {
		return store.AlertIngest{}, errors.New("alert fingerprint is required")
	}
	alert.Fingerprint = ScopedFingerprint(alert.TargetID, alert.Fingerprint)
	if alert.Status == "resolved" {
		result, err := s.repo.IngestAlert(ctx, alert)
		if err == nil {
			s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		}
		return result, err
	}

	alert = s.enrichAlertLocation(ctx, alert)
	if strings.TrimSpace(alert.Kind) == "" {
		alert.Kind = string(SignalAlert)
	}
	if alert.StartsAt.IsZero() {
		alert.StartsAt = now
	}
	alert.Status = "firing"
	alert.Severity = s.cfg.NormalizeSeverity(alert.Severity)
	if strings.TrimSpace(alert.GroupKey) == "" {
		alert.GroupKey = GroupKey(alert.TargetID, alert.Namespace, alert.Workload, alert.Node, alert.Name)
	}

	if result, ok, err := s.ingestFromWindow(ctx, alert, now); err != nil {
		return store.AlertIngest{}, err
	} else if ok {
		return result, nil
	}

	signal, err := s.repo.FindRecentSignal(ctx, alert.Fingerprint, now.Add(-s.cfg.DedupWindow))
	switch {
	case err == nil:
		if result, ok, err := s.recordSignalHit(ctx, alert, signal, now, signalWindowStart(signal, now)); err != nil {
			return store.AlertIngest{}, err
		} else if ok {
			return result, nil
		}
	case errors.Is(err, store.ErrNotFound):
	default:
		return store.AlertIngest{}, fmt.Errorf("find recent signal: %w", err)
	}

	if result, matched, err := s.attachDownstreamToUpstream(ctx, alert, now); err != nil {
		return store.AlertIngest{}, err
	} else if matched {
		return result, nil
	}

	if _, err := s.SealIdle(ctx); err != nil {
		return store.AlertIngest{}, err
	}
	incident, err := s.findGroupIncident(ctx, alert, now)
	switch {
	case err == nil:
		result, attachErr := s.attachSignal(ctx, alert, incident, now)
		if errors.Is(attachErr, store.ErrConflict) {
			return s.createIncident(ctx, alert, now)
		}
		return result, attachErr
	case errors.Is(err, store.ErrNotFound):
		return s.createIncident(ctx, alert, now)
	default:
		return store.AlertIngest{}, fmt.Errorf("find group incident: %w", err)
	}
}

func (s *Service) submitEvent(ctx context.Context, event store.AlertInput) (store.AlertIngest, error) {
	result, err := s.ingestEvent(ctx, event)
	if err != nil {
		return result, err
	}
	if result.Incident == nil {
		return result, nil
	}
	if err := s.applySuppression(ctx, incidentIDForResult(result)); err != nil {
		return result, err
	}
	if err := s.refreshDiagnosis(ctx, incidentIDForResult(result)); err != nil {
		return result, err
	}
	return result, nil
}

func (s *Service) ingestEvent(ctx context.Context, event store.AlertInput) (store.AlertIngest, error) {
	now := s.now().UTC()
	if strings.TrimSpace(event.Fingerprint) == "" {
		return store.AlertIngest{}, errors.New("event fingerprint is required")
	}
	event.Fingerprint = ScopedFingerprint(event.TargetID, event.Fingerprint)
	event = s.enrichAlertLocation(ctx, event)
	event.Kind = "event"
	event.Source = "kubernetes"
	if strings.TrimSpace(event.GroupKey) == "" {
		event.GroupKey = GroupKey(event.TargetID, event.Namespace, event.Workload, event.Node, event.Name)
	}
	if event.Count < 1 {
		event.Count = 1
	}
	if event.StartsAt.IsZero() {
		event.StartsAt = now
	}
	if event.LastSeen.IsZero() {
		event.LastSeen = now
	}
	if event.LastSeen.Before(event.StartsAt) {
		event.LastSeen = event.StartsAt
	}
	event.Severity = s.cfg.NormalizeSeverity(event.Severity)
	if strings.TrimSpace(event.GroupKey) == "" {
		event.GroupKey = GroupKey(event.TargetID, event.Namespace, event.Workload, event.Node, event.Name)
	}

	active, err := s.repo.FindActiveSignal(ctx, event.Fingerprint)
	if err == nil {
		detail, detailErr := s.repo.GetIncident(ctx, active.IncidentID)
		switch {
		case detailErr == nil && detail.Incident.CanReceiveSignal():
			signalSeverity := s.cfg.MaxSeverity(active.Severity, event.Severity)
			incidentSeverity := s.cfg.MaxSeverity(detail.Incident.Severity, event.Severity)
			signal, incident, updateErr := s.repo.RecordEventOccurrence(
				ctx,
				active.ID,
				event.RawRef,
				event.Count,
				event.LastSeen,
				event.Message,
				signalSeverity,
				incidentSeverity,
			)
			if updateErr == nil {
				s.cacheGroupWindow(ctx, incident)
				return store.AlertIngest{Incident: &incident, Signal: signal}, nil
			}
			if !errors.Is(updateErr, store.ErrConflict) && !errors.Is(updateErr, store.ErrNotFound) {
				return store.AlertIngest{}, fmt.Errorf("update event signal: %w", updateErr)
			}
		case detailErr != nil && !errors.Is(detailErr, store.ErrNotFound):
			return store.AlertIngest{}, fmt.Errorf("get event incident: %w", detailErr)
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.AlertIngest{}, fmt.Errorf("find active event signal: %w", err)
	}

	if result, matched, err := s.attachDownstreamToUpstream(ctx, event, now); err != nil {
		return store.AlertIngest{}, err
	} else if matched {
		return result, nil
	}

	if _, err := s.SealIdle(ctx); err != nil {
		return store.AlertIngest{}, err
	}
	incident, err := s.findGroupIncident(ctx, event, now)
	switch {
	case err == nil:
		result, attachErr := s.attachSignal(ctx, event, incident, now)
		if errors.Is(attachErr, store.ErrConflict) {
			return s.createIncident(ctx, event, now)
		}
		return result, attachErr
	case errors.Is(err, store.ErrNotFound):
		return s.createIncident(ctx, event, now)
	default:
		return store.AlertIngest{}, fmt.Errorf("find event group incident: %w", err)
	}
}

func (s *Service) SealIdle(ctx context.Context) (int, error) {
	now := s.now().UTC()
	count, err := s.repo.SealIdleIncidents(ctx, now.Add(-s.cfg.SealWindow), s.cfg.SealWindow)
	if err != nil {
		return 0, fmt.Errorf("seal idle incidents: %w", err)
	}
	return count, nil
}

func (s *Service) CloseResolved(ctx context.Context) ([]string, error) {
	ids, err := s.repo.CloseResolvedAlertIncidents(
		ctx,
		s.now().UTC().Add(-s.cfg.SealWindow),
		s.cfg.SealWindow,
	)
	if err != nil {
		return nil, fmt.Errorf("close resolved incidents: %w", err)
	}
	if s.corpus != nil {
		if indexed, indexErr := s.corpus.IndexMissingClosedIncidentCorpora(ctx, 50); indexErr != nil {
			s.logger.Warn("index closed incident corpora failed", "indexed", indexed, "error", indexErr)
		}
	}
	return ids, nil
}

func (s *Service) RunSealer(ctx context.Context) {
	interval := s.cfg.SealWindow / 2
	switch {
	case interval > time.Minute:
		interval = time.Minute
	case interval < time.Second:
		interval = time.Second
	}

	seal := func() {
		if closedIDs, closeErr := s.CloseResolved(ctx); closeErr != nil {
			s.logger.Warn("close resolved incidents failed", "error", closeErr)
		} else if len(closedIDs) > 0 {
			s.logger.Info("closed resolved incidents", "count", len(closedIDs), "incident_ids", closedIDs)
		}
		count, err := s.SealIdle(ctx)
		if err != nil {
			s.logger.Warn("seal idle incidents failed", "error", err)
			return
		}
		if count > 0 {
			s.logger.Info("sealed idle incidents", "count", count)
		}
	}
	seal()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			seal()
		}
	}
}

func (s *Service) ingestFromWindow(ctx context.Context, alert store.AlertInput, now time.Time) (store.AlertIngest, bool, error) {
	window, ok := s.getFingerprintWindow(ctx, alert.Fingerprint)
	if !ok {
		return store.AlertIngest{}, false, nil
	}
	if !s.cfg.DedupActive(window.WindowStart, now) || window.SignalID == "" {
		s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		return store.AlertIngest{}, false, nil
	}
	signal, err := s.repo.GetSignal(ctx, window.SignalID)
	if errors.Is(err, store.ErrNotFound) {
		s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		return store.AlertIngest{}, false, nil
	}
	if err != nil {
		return store.AlertIngest{}, false, fmt.Errorf("get signal from window: %w", err)
	}
	if signal.Fingerprint != alert.Fingerprint || signal.Status != "active" {
		s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		return store.AlertIngest{}, false, nil
	}
	return s.recordSignalHit(ctx, alert, signal, now, window.WindowStart)
}

func (s *Service) recordSignalHit(
	ctx context.Context,
	alert store.AlertInput,
	signal store.Signal,
	now time.Time,
	windowStart time.Time,
) (store.AlertIngest, bool, error) {
	if signal.IncidentID == "" || signal.Status != "active" {
		s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		return store.AlertIngest{}, false, nil
	}
	if windowStart.IsZero() {
		windowStart = now
	}
	if !s.cfg.DedupActive(windowStart, now) {
		s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		return store.AlertIngest{}, false, nil
	}

	incidentDetail, err := s.repo.GetIncident(ctx, signal.IncidentID)
	if errors.Is(err, store.ErrNotFound) {
		s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		return store.AlertIngest{}, false, nil
	}
	if err != nil {
		return store.AlertIngest{}, false, fmt.Errorf("get incident for signal hit: %w", err)
	}
	if !incidentDetail.Incident.CanReceiveSignal() {
		s.deleteFingerprintWindow(ctx, alert.Fingerprint)
		return store.AlertIngest{}, false, nil
	}
	signalSeverity := s.cfg.MaxSeverity(signal.Severity, alert.Severity)
	incidentSeverity := s.cfg.MaxSeverity(incidentDetail.Incident.Severity, alert.Severity)
	updatedSignal, updatedIncident, err := s.repo.RecordSignalHit(
		ctx,
		signal.ID,
		now,
		windowStart,
		signalSeverity,
		incidentSeverity,
	)
	if err != nil {
		return store.AlertIngest{}, false, fmt.Errorf("record signal hit: %w", err)
	}

	s.cacheFingerprintWindow(ctx, alert.Fingerprint, FingerprintWindow{
		SignalID:    updatedSignal.ID,
		IncidentID:  updatedIncident.ID,
		WindowStart: windowStart,
		Count:       updatedSignal.Count,
	}, now)
	s.cacheGroupWindow(ctx, updatedIncident)
	return store.AlertIngest{Incident: &updatedIncident, Signal: updatedSignal}, true, nil
}

func (s *Service) findGroupIncident(ctx context.Context, alert store.AlertInput, now time.Time) (store.Incident, error) {
	if window, ok := s.getGroupWindow(ctx, alert.GroupKey); ok && s.cfg.GroupActive(window.LastSignalAt, now) {
		detail, err := s.repo.GetIncident(ctx, window.IncidentID)
		if err == nil &&
			detail.Incident.CanReceiveSignal() &&
			s.cfg.GroupActive(detail.Incident.LastSignalAt, now) {
			return detail.Incident, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return store.Incident{}, fmt.Errorf("get incident from group window: %w", err)
		}
		s.deleteGroupWindow(ctx, alert.GroupKey)
	}

	incident, err := s.repo.FindGroupIncident(ctx, alert, alert.GroupKey, now.Add(-s.cfg.GroupWindow))
	if errors.Is(err, store.ErrNotFound) {
		return store.Incident{}, store.ErrNotFound
	}
	if err != nil {
		return store.Incident{}, err
	}
	return incident, nil
}

func (s *Service) attachSignal(ctx context.Context, alert store.AlertInput, incident store.Incident, now time.Time) (store.AlertIngest, error) {
	incidentSeverity := s.cfg.MaxSeverity(incident.Severity, alert.Severity)
	updatedIncident, signal, err := s.repo.AttachSignalToIncident(ctx, alert, incident.ID, now, incidentSeverity)
	if err != nil {
		return store.AlertIngest{}, err
	}
	s.cacheFingerprintWindow(ctx, alert.Fingerprint, FingerprintWindow{
		SignalID:    signal.ID,
		IncidentID:  updatedIncident.ID,
		WindowStart: now,
		Count:       1,
	}, now)
	s.cacheGroupWindow(ctx, updatedIncident)
	return store.AlertIngest{Incident: &updatedIncident, Signal: signal}, nil
}

func (s *Service) attachDownstreamToUpstream(
	ctx context.Context,
	alert store.AlertInput,
	now time.Time,
) (store.AlertIngest, bool, error) {
	if s.suppressor == nil {
		return store.AlertIngest{}, false, nil
	}
	match, matched, err := s.suppressor.ResolveDependency(ctx, alert.TargetID, alert.Namespace, alert.Workload)
	if err != nil {
		s.logger.Warn("resolve dependency failed",
			"target", alert.TargetID,
			"namespace", alert.Namespace,
			"workload", alert.Workload,
			"error", err,
		)
		return store.AlertIngest{}, false, nil
	}
	if !matched || strings.TrimSpace(match.UpstreamIncident) == "" {
		return store.AlertIngest{}, false, nil
	}
	incident, signal, err := s.repo.AttachSuppressedSignalToIncident(
		ctx,
		alert,
		match.UpstreamIncident,
		now,
		match.SuppressedBy,
		match.Reason,
		s.cfg.MaxSeverity,
	)
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return store.AlertIngest{}, false, nil
	}
	if err != nil {
		return store.AlertIngest{}, false, fmt.Errorf("attach downstream signal to upstream incident: %w", err)
	}
	s.cacheFingerprintWindow(ctx, alert.Fingerprint, FingerprintWindow{
		SignalID:    signal.ID,
		IncidentID:  incident.ID,
		WindowStart: now,
		Count:       1,
	}, now)
	return store.AlertIngest{Incident: &incident, Signal: signal}, true, nil
}

func (s *Service) createIncident(ctx context.Context, alert store.AlertInput, now time.Time) (store.AlertIngest, error) {
	links := []string{}
	previous, err := s.repo.FindPreviousIncident(ctx, alert, alert.GroupKey)
	switch {
	case err == nil:
		links = append(links, previous.ID)
	case errors.Is(err, store.ErrNotFound):
	default:
		return store.AlertIngest{}, fmt.Errorf("find previous incident: %w", err)
	}

	incident, signal, err := s.repo.CreateIncidentWithSignal(ctx, alert, alert.GroupKey, links, now)
	if err != nil {
		return store.AlertIngest{}, fmt.Errorf("create incident with signal: %w", err)
	}
	s.cacheFingerprintWindow(ctx, alert.Fingerprint, FingerprintWindow{
		SignalID:    signal.ID,
		IncidentID:  incident.ID,
		WindowStart: now,
		Count:       1,
	}, now)
	s.cacheGroupWindow(ctx, incident)
	if s.notifier != nil {
		s.notifier.Notify(ctx, notify.Event{
			Type:       notify.TypeIncidentOpened,
			IncidentID: incident.ID,
			TargetID:   incident.TargetID,
			TargetName: incident.TargetName,
			Title:      incident.Title,
			Summary:    incident.Summary,
			Severity:   incident.Severity,
		})
	}
	return store.AlertIngest{Incident: &incident, Signal: signal}, nil
}

func (s *Service) refreshDiagnosis(ctx context.Context, incidentID string) error {
	if s.diagnoser == nil || incidentID == "" {
		return nil
	}
	diagnosis, err := s.diagnoser.Diagnose(ctx, incidentID)
	if err != nil {
		return fmt.Errorf("diagnose incident %s: %w", incidentID, err)
	}
	if s.notifier != nil {
		detail, detailErr := s.repo.GetIncident(ctx, incidentID)
		if detailErr == nil {
			s.notifier.Notify(ctx, notify.Event{
				Type:       notify.TypeDiagnosisReady,
				IncidentID: incidentID,
				TargetID:   detail.Incident.TargetID,
				TargetName: detail.Incident.TargetName,
				Title:      detail.Incident.Title + " 诊断就绪",
				Summary:    diagnosis.Summary,
				Severity:   detail.Incident.Severity,
			})
		}
	}
	return nil
}

func (s *Service) applySuppression(ctx context.Context, incidentID string) error {
	if s.suppressor == nil || incidentID == "" {
		return nil
	}
	if err := s.suppressor.Apply(ctx, incidentID); err != nil {
		return fmt.Errorf("suppress incident %s: %w", incidentID, err)
	}
	return nil
}

func (s *Service) enrichAlertLocation(ctx context.Context, alert store.AlertInput) store.AlertInput {
	if s.podResolver == nil || strings.TrimSpace(alert.Pod) == "" || strings.TrimSpace(alert.Namespace) == "" {
		return alert
	}
	if strings.TrimSpace(alert.Node) != "" && strings.TrimSpace(alert.Workload) != "" {
		return alert
	}
	node, workload, err := s.podResolver.ResolvePod(ctx, alert.TargetID, alert.Namespace, alert.Pod)
	if err != nil {
		s.logger.Warn("resolve pod location failed",
			"namespace", alert.Namespace,
			"pod", alert.Pod,
			"error", err,
		)
		return alert
	}
	changed := false
	if strings.TrimSpace(alert.Node) == "" && strings.TrimSpace(node) != "" {
		alert.Node = strings.TrimSpace(node)
		changed = true
	}
	if strings.TrimSpace(alert.Workload) == "" && strings.TrimSpace(workload) != "" {
		alert.Workload = strings.TrimSpace(workload)
		changed = true
	}
	if changed {
		alert.GroupKey = GroupKey(alert.TargetID, alert.Namespace, alert.Workload, alert.Node, alert.Name)
	}
	return alert
}

func incidentIDForResult(result store.AlertIngest) string {
	if result.Incident != nil {
		return result.Incident.ID
	}
	return result.Signal.IncidentID
}

func (s *Service) getFingerprintWindow(ctx context.Context, fingerprint string) (FingerprintWindow, bool) {
	if s.windows == nil {
		return FingerprintWindow{}, false
	}
	window, ok, err := s.windows.GetFingerprint(ctx, fingerprint)
	if err != nil {
		s.logger.Warn("read fingerprint window failed", "error", err)
		return FingerprintWindow{}, false
	}
	return window, ok
}

func (s *Service) cacheFingerprintWindow(ctx context.Context, fingerprint string, window FingerprintWindow, now time.Time) {
	if s.windows == nil {
		return
	}
	ttl := window.WindowStart.Add(s.cfg.DedupWindow).Sub(now)
	if err := s.windows.PutFingerprint(ctx, fingerprint, window, ttl); err != nil {
		s.logger.Warn("cache fingerprint window failed", "error", err)
	}
}

func (s *Service) deleteFingerprintWindow(ctx context.Context, fingerprint string) {
	if s.windows == nil {
		return
	}
	if err := s.windows.DeleteFingerprint(ctx, fingerprint); err != nil {
		s.logger.Warn("delete fingerprint window failed", "error", err)
	}
}

func (s *Service) getGroupWindow(ctx context.Context, groupKey string) (GroupWindow, bool) {
	if s.windows == nil {
		return GroupWindow{}, false
	}
	window, ok, err := s.windows.GetGroup(ctx, groupKey)
	if err != nil {
		s.logger.Warn("read group window failed", "error", err)
		return GroupWindow{}, false
	}
	return window, ok
}

func (s *Service) cacheGroupWindow(ctx context.Context, incident store.Incident) {
	if s.windows == nil || incident.GroupKey == "" {
		return
	}
	if err := s.windows.PutGroup(ctx, incident.GroupKey, GroupWindow{
		IncidentID:   incident.ID,
		LastSignalAt: incident.LastSignalAt,
	}, s.cfg.SealWindow); err != nil {
		s.logger.Warn("cache group window failed", "error", err)
	}
}

func (s *Service) deleteGroupWindow(ctx context.Context, groupKey string) {
	if s.windows == nil {
		return
	}
	if err := s.windows.DeleteGroup(ctx, groupKey); err != nil {
		s.logger.Warn("delete group window failed", "error", err)
	}
}

func signalWindowStart(signal store.Signal, fallback time.Time) time.Time {
	if signal.FingerprintWindowFrom != nil {
		return signal.FingerprintWindowFrom.UTC()
	}
	if !signal.LastSeen.IsZero() {
		return signal.LastSeen.UTC()
	}
	return fallback
}
