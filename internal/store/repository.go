package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"k8s-platform/internal/auth"
)

var (
	ErrNotFound           = errors.New("store: not found")
	ErrConflict           = errors.New("store: conflict")
	ErrSelfApproval       = errors.New("store: initiator cannot approve own operation")
	ErrReasonNeeded       = errors.New("store: rejection reason is required")
	ErrEmailTaken         = errors.New("store: email already registered")
	ErrRegistrationClosed = errors.New("store: registration is closed")
	ErrLastAdmin          = errors.New("store: cannot remove the last administrator")
)

type Repository interface {
	FindUserByEmail(ctx context.Context, email string) (User, error)
	FindUserByID(ctx context.Context, id string) (User, error)
	EnsureAdmin(ctx context.Context, email, displayName, passwordHash string) (User, error)
	CountUsers(ctx context.Context) (int, error)
	RegisterUser(ctx context.Context, input RegisterUserInput, allowRegistration bool, defaultRole auth.Role) (User, bool, error)
	CreateUser(ctx context.Context, input RegisterUserInput, role auth.Role) (User, error)
	ListUsers(ctx context.Context, page, pageSize int) (UserPage, error)
	UpdateUserRole(ctx context.Context, id string, role auth.Role) (User, error)
	ResetUserPassword(ctx context.Context, id, passwordHash string) (User, error)

	IngestAlert(ctx context.Context, alert AlertInput) (AlertIngest, error)
	FindRecentSignal(ctx context.Context, fingerprint string, since time.Time) (Signal, error)
	FindActiveSignal(ctx context.Context, fingerprint string) (Signal, error)
	GetSignal(ctx context.Context, id string) (Signal, error)
	RecordSignalHit(ctx context.Context, signalID string, lastSeen, windowStart time.Time, signalSeverity, incidentSeverity string) (Signal, Incident, error)
	RecordEventOccurrence(ctx context.Context, signalID, rawRef string, rawCount int, lastSeen time.Time, message, signalSeverity, incidentSeverity string) (Signal, Incident, error)
	FindGroupIncident(ctx context.Context, alert AlertInput, groupKey string, since time.Time) (Incident, error)
	FindPreviousIncident(ctx context.Context, alert AlertInput, groupKey string) (Incident, error)
	SealIdleIncidents(ctx context.Context, idleBefore time.Time, sealWindow time.Duration) (int, error)
	CloseResolvedAlertIncidents(ctx context.Context, resolvedBefore time.Time, closeWindow time.Duration) ([]string, error)
	CloseIncident(ctx context.Context, id, resolution string) (Incident, error)
	CloseIncidentWithFeedback(ctx context.Context, id, resolution string, feedback CloseIncidentFeedback) (Incident, error)
	RecordIncidentKnowledgeRefs(ctx context.Context, incidentID string, entryIDs []string, source string) error
	ListIncidentKnowledgeRefs(ctx context.Context, incidentID string) ([]IncidentKnowledgeRef, error)
	CreateIncidentWithSignal(ctx context.Context, alert AlertInput, groupKey string, linksToPrevious []string, observedAt time.Time) (Incident, Signal, error)
	AttachSignalToIncident(ctx context.Context, alert AlertInput, incidentID string, observedAt time.Time, incidentSeverity string) (Incident, Signal, error)
	AttachSuppressedSignalToIncident(ctx context.Context, alert AlertInput, incidentID string, observedAt time.Time, suppressedBy, reason string, maxSeverity func(...string) string) (Incident, Signal, error)
	ListIncidents(ctx context.Context, filter IncidentFilter) (IncidentPage, error)
	GetIncident(ctx context.Context, id string) (IncidentDetail, error)
	UpsertDiagnosis(ctx context.Context, diagnosis Diagnosis) (Diagnosis, error)
	RecordChange(ctx context.Context, input ChangeInput) (ChangeEvent, error)
	ListChanges(ctx context.Context, filter ChangeFilter) (ChangePage, error)
	ListIncidentChanges(ctx context.Context, incident Incident, window time.Duration, limit int) ([]ChangeEvent, error)
	DeleteChangeEventsBefore(ctx context.Context, before time.Time) (int, error)

	ListKnowledgeEntries(ctx context.Context, filter KnowledgeFilter) (KnowledgePage, error)
	GetKnowledgeEntry(ctx context.Context, id string) (KnowledgeEntry, error)
	CreateKnowledgeEntry(ctx context.Context, input KnowledgeInput) (KnowledgeEntry, error)
	UpdateKnowledgeEntry(ctx context.Context, id string, input KnowledgeInput) (KnowledgeEntry, error)
	DeleteKnowledgeEntry(ctx context.Context, id string) error
	SearchKnowledge(ctx context.Context, filter KnowledgeFilter) (KnowledgePage, error)
	SetKnowledgeEmbedding(ctx context.Context, id string, expectedUpdatedAt time.Time, embedding []float32, errorMessage string) (KnowledgeEntry, error)
	ListKnowledgeEntriesByIDs(ctx context.Context, ids []string) ([]KnowledgeEntry, error)

	ListOperations(ctx context.Context, filter OperationFilter) (OperationPage, error)
	GetOperation(ctx context.Context, id string) (Operation, error)
	CreateOperation(ctx context.Context, input OperationInput) (Operation, error)
	CompleteOperation(ctx context.Context, id, status, result string) (Operation, error)
	TransitionOperation(ctx context.Context, id, from, to string, result *string, structuredResult *OperationResult) (Operation, error)
	SetOperationResult(ctx context.Context, id, status string, result OperationResult) (Operation, error)
	DecideOperation(ctx context.Context, decision Decision) (Operation, error)

	GetAutoExecution(ctx context.Context) (AutoExecution, error)
	SaveAutoExecution(ctx context.Context, settings AutoExecution) (AutoExecution, error)

	CreateConversation(ctx context.Context, input ConversationInput) (Conversation, error)
	ListConversations(ctx context.Context, userID string, page, pageSize int) (ConversationPage, error)
	GetConversation(ctx context.Context, userID, id string) (Conversation, error)
	UpdateConversationScope(ctx context.Context, userID, id string, scope Scope) error
	AppendMessage(ctx context.Context, input MessageInput) (Message, error)
	UpsertToolCard(ctx context.Context, runID string, toolCall ToolCall) (Message, error)
	ListMessages(ctx context.Context, userID, conversationID string, page, pageSize int) (MessagePage, error)
	ListConversationHistory(ctx context.Context, conversationID string, limit int) ([]Message, error)

	CreateAgentRun(ctx context.Context, conversationID, userID, mode, incidentID, prompt string) (AgentRun, error)
	CreateQueuedDiagnosisRun(ctx context.Context, conversationID, userID, incidentID, prompt string) (AgentRun, error)
	CreateResearchRun(ctx context.Context, parentRunID, userID, prompt string) (AgentRun, error)
	GetAgentRun(ctx context.Context, userID, id string) (AgentRun, error)
	GetAgentRunInternal(ctx context.Context, id string) (AgentRun, error)
	GetActiveIncidentRun(ctx context.Context, incidentID string) (AgentRun, error)
	StartAgentRun(ctx context.Context, id string) (AgentRun, error)
	FinishAgentRun(ctx context.Context, id, status, error, abortedReason string) (AgentRun, error)
	IncrementRunToolCalls(ctx context.Context, id string) error
	SetRunDiagnosis(ctx context.Context, id, diagnosisID string) error
	AppendRunEvent(ctx context.Context, runID, eventType string, payload json.RawMessage) (StoredRunEvent, error)
	ListRunEventsAfter(ctx context.Context, runID string, afterSeq int64) ([]StoredRunEvent, error)
	ListRunMessages(ctx context.Context, runID string) ([]Message, error)
	CreateResearchNote(ctx context.Context, input ResearchNoteInput) (ResearchNote, error)
	ListIncidentResearchNotes(ctx context.Context, incidentID string) ([]ResearchNote, error)
}
