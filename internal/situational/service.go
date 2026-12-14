package situational

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"k8s-platform/internal/store"
)

type TargetReader interface {
	GetTarget(ctx context.Context, id string) (store.Target, error)
	ListTargets(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error)
}

type IncidentCounter interface {
	CountOpenIncidentsBySeverity(ctx context.Context, targetID string) (map[string]int, error)
}

type InspectionReader interface {
	ListInspectionReports(ctx context.Context, filter store.InspectionReportFilter) (store.InspectionReportPage, error)
}

type IncidentCounts struct {
	Critical int `json:"critical"`
	Warning  int `json:"warning"`
	Info     int `json:"info"`
	Total    int `json:"total"`
}

type LastInspection struct {
	Status     string    `json:"status"`
	Summary    string    `json:"summary,omitempty"`
	FinishedAt time.Time `json:"finished_at"`
}

type Card struct {
	TargetID       string          `json:"target_id"`
	TargetName     string          `json:"target_name"`
	Status         string          `json:"status"`
	LatencyMS      int             `json:"latency_ms"`
	CheckedAt      *time.Time      `json:"checked_at,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	OpenIncidents  IncidentCounts  `json:"open_incidents"`
	LastInspection *LastInspection `json:"last_inspection,omitempty"`
	Summary        string          `json:"summary"`
	GeneratedAt    time.Time       `json:"generated_at"`
}

type cacheEntry struct {
	card      Card
	expiresAt time.Time
}

type Service struct {
	targets     TargetReader
	incidents   IncidentCounter
	inspections InspectionReader
	ttl         time.Duration
	now         func() time.Time
	mu          sync.Mutex
	cache       map[string]cacheEntry
}

type Option func(*Service)

func WithClock(now func() time.Time) Option {
	return func(service *Service) {
		if now != nil {
			service.now = now
		}
	}
}

func WithTTL(ttl time.Duration) Option {
	return func(service *Service) {
		service.ttl = ttl
	}
}

func NewService(
	targets TargetReader,
	incidents IncidentCounter,
	inspections InspectionReader,
	options ...Option,
) *Service {
	service := &Service{
		targets:     targets,
		incidents:   incidents,
		inspections: inspections,
		ttl:         15 * time.Second,
		now:         func() time.Time { return time.Now().UTC() },
		cache:       map[string]cacheEntry{},
	}
	for _, option := range options {
		option(service)
	}
	return service
}

func (s *Service) Cards(ctx context.Context) ([]Card, error) {
	page, err := s.targets.ListTargets(ctx, store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 100})
	if err != nil {
		return nil, err
	}
	cards := make([]Card, 0, len(page.Items))
	for _, target := range page.Items {
		card, err := s.card(ctx, target)
		if err != nil {
			return nil, err
		}
		cards = append(cards, card)
	}
	return cards, nil
}

func (s *Service) Card(ctx context.Context, targetID string) (Card, error) {
	target, err := s.targets.GetTarget(ctx, strings.TrimSpace(targetID))
	if err != nil {
		return Card{}, err
	}
	if target.Kind != "cluster" {
		return Card{}, fmt.Errorf("态势卡只适用于 cluster 目标")
	}
	return s.card(ctx, target)
}

func (s *Service) card(ctx context.Context, target store.Target) (Card, error) {
	now := s.now()
	s.mu.Lock()
	if entry, found := s.cache[target.ID]; found && now.Before(entry.expiresAt) {
		s.mu.Unlock()
		return entry.card, nil
	}
	s.mu.Unlock()

	counts, err := s.incidents.CountOpenIncidentsBySeverity(ctx, target.ID)
	if err != nil {
		return Card{}, err
	}
	card := Card{
		TargetID:   target.ID,
		TargetName: target.Name,
		Status:     target.Status,
		LatencyMS:  target.LastLatencyMS,
		CheckedAt:  target.LastCheckedAt,
		LastError:  target.LastError,
		OpenIncidents: IncidentCounts{
			Critical: counts["critical"],
			Warning:  counts["warning"],
			Info:     counts["info"],
		},
		GeneratedAt: now,
	}
	card.OpenIncidents.Total = card.OpenIncidents.Critical + card.OpenIncidents.Warning + card.OpenIncidents.Info
	if s.inspections != nil {
		reports, reportErr := s.inspections.ListInspectionReports(ctx, store.InspectionReportFilter{
			TargetID: target.ID,
			Page:     1,
			PageSize: 1,
		})
		if reportErr != nil {
			return Card{}, reportErr
		}
		if len(reports.Items) > 0 {
			report := reports.Items[0]
			card.LastInspection = &LastInspection{
				Status:     report.Status,
				Summary:    report.Summary,
				FinishedAt: report.FinishedAt.UTC(),
			}
		}
	}
	card.Summary = summarize(card)
	s.mu.Lock()
	s.cache[target.ID] = cacheEntry{card: card, expiresAt: now.Add(s.ttl)}
	s.mu.Unlock()
	return card, nil
}

func summarize(card Card) string {
	parts := []string{fmt.Sprintf(
		"未关闭 critical=%d warning=%d info=%d",
		card.OpenIncidents.Critical,
		card.OpenIncidents.Warning,
		card.OpenIncidents.Info,
	)}
	connection := card.Status
	if card.LatencyMS > 0 {
		connection += fmt.Sprintf(" %dms", card.LatencyMS)
	}
	parts = append(parts, "连接 "+connection)
	if card.LastInspection == nil {
		parts = append(parts, "最近巡检 无")
	} else {
		parts = append(parts, fmt.Sprintf(
			"最近巡检 %s（%s）",
			card.LastInspection.Status,
			card.LastInspection.FinishedAt.Format(time.RFC3339),
		))
	}
	return strings.Join(parts, " · ")
}
