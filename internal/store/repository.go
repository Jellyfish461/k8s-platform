package store

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound     = errors.New("store: not found")
	ErrConflict     = errors.New("store: conflict")
	ErrSelfApproval = errors.New("store: initiator cannot approve own operation")
	ErrReasonNeeded = errors.New("store: rejection reason is required")
)

type Repository interface {
	FindUserByEmail(ctx context.Context, email string) (User, error)
	FindUserByID(ctx context.Context, id string) (User, error)
	UpsertAdmin(ctx context.Context, email, displayName, passwordHash string) (User, error)

	IngestAlert(ctx context.Context, alert AlertInput) (AlertIngest, error)
	FindRecentSignal(ctx context.Context, fingerprint string, since time.Time) (Signal, error)
	FindActiveSignal(ctx context.Context, fingerprint string) (Signal, error)
	GetSignal(ctx context.Context, id string) (Signal, error)
	RecordSignalHit(ctx context.Context, signalID string, lastSeen, windowStart time.Time, signalSeverity, incidentSeverity string) (Signal, Incident, error)
	RecordEventOccurrence(ctx context.Context, signalID, rawRef string, rawCount int, lastSeen time.Time, message, signalSeverity, incidentSeverity string) (Signal, Incident, error)
	FindGroupIncident(ctx context.Context, alert AlertInput, groupKey string, since time.Time) (Incident, error)
	FindPreviousIncident(ctx context.Context, alert AlertInput, groupKey string) (Incident, error)
	SealIdleIncidents(ctx context.Context, idleBefore time.Time, sealWindow time.Duration) (int, error)
	CreateIncidentWithSignal(ctx context.Context, alert AlertInput, groupKey string, linksToPrevious []string, observedAt time.Time) (Incident, Signal, error)
	AttachSignalToIncident(ctx context.Context, alert AlertInput, incidentID string, observedAt time.Time, incidentSeverity string) (Incident, Signal, error)
	ListIncidents(ctx context.Context, filter IncidentFilter) (IncidentPage, error)
	GetIncident(ctx context.Context, id string) (IncidentDetail, error)

	ListOperations(ctx context.Context, filter OperationFilter) ([]Operation, error)
	GetOperation(ctx context.Context, id string) (Operation, error)
	CreateOperation(ctx context.Context, input OperationInput) (Operation, error)
	CompleteOperation(ctx context.Context, id, status, result string) (Operation, error)
	DecideOperation(ctx context.Context, decision Decision) (Operation, error)

	GetAutoExecution(ctx context.Context) (AutoExecution, error)
	SaveAutoExecution(ctx context.Context, settings AutoExecution) (AutoExecution, error)
}
