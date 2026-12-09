package api

import (
	"context"
	"encoding/json"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/store"
)

func (f *fakeRepository) conversationList() []store.Conversation {
	items := make([]store.Conversation, 0, len(f.conversations))
	for _, conversation := range f.conversations {
		items = append(items, conversation)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	return items
}

func (f *fakeRepository) CreateConversation(_ context.Context, input store.ConversationInput) (store.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if input.UserID == "" || (input.Mode != "chat" && input.Mode != "diagnose") {
		return store.Conversation{}, store.ErrConflict
	}
	now := time.Now().UTC()
	conversation := store.Conversation{
		ID:           "conv-test-" + time.Now().Format("150405.000000000"),
		UserID:       input.UserID,
		Title:        input.Title,
		Mode:         input.Mode,
		PageContext:  input.PageContext,
		Status:       "active",
		CreatedAt:    now,
		UpdatedAt:    now,
		MessageCount: 0,
	}
	f.conversations[conversation.ID] = conversation
	return conversation, nil
}

func (f *fakeRepository) ListConversations(_ context.Context, userID string, page, pageSize int) (store.ConversationPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	all := make([]store.Conversation, 0)
	for _, conversation := range f.conversationList() {
		if conversation.UserID == userID {
			all = append(all, conversation)
		}
	}
	start := (page - 1) * pageSize
	if start > len(all) {
		start = len(all)
	}
	end := start + pageSize
	if end > len(all) {
		end = len(all)
	}
	return store.ConversationPage{Items: all[start:end], Total: len(all), Page: page, PageSize: pageSize}, nil
}

func (f *fakeRepository) GetConversation(_ context.Context, userID, id string) (store.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	conversation, ok := f.conversations[id]
	if !ok || conversation.UserID != userID {
		return store.Conversation{}, store.ErrNotFound
	}
	return conversation, nil
}

func (f *fakeRepository) AppendMessage(_ context.Context, input store.MessageInput) (store.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.appendMessageLocked(input)
}

func (f *fakeRepository) appendMessageLocked(input store.MessageInput) (store.Message, error) {
	conversation, ok := f.conversations[input.ConversationID]
	if !ok {
		return store.Message{}, store.ErrNotFound
	}
	message := store.Message{
		ID:             "msg-test-" + time.Now().Format("150405.000000000"),
		ConversationID: input.ConversationID,
		Role:           input.Role,
		Content:        input.Content,
		Status:         input.Status,
		CreatedAt:      time.Now().UTC(),
		RunID:          input.RunID,
		ToolCall:       input.ToolCall,
		ToolCalls:      input.ToolCalls,
		DiagnosisID:    input.DiagnosisID,
	}
	f.messages = append(f.messages, message)
	now := time.Now().UTC()
	conversation.MessageCount++
	conversation.LastMessageAt = &now
	conversation.UpdatedAt = now
	f.conversations[conversation.ID] = conversation
	return message, nil
}

func (f *fakeRepository) ListMessages(_ context.Context, userID, conversationID string, page, pageSize int) (store.MessagePage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	conversation, ok := f.conversations[conversationID]
	if !ok || conversation.UserID != userID {
		return store.MessagePage{}, store.ErrNotFound
	}
	items := make([]store.Message, 0)
	for _, message := range f.messages {
		if message.ConversationID == conversationID {
			items = append(items, message)
		}
	}
	return store.MessagePage{Items: items, Total: len(items), Page: max(page, 1), PageSize: max(pageSize, 20)}, nil
}

func (f *fakeRepository) UpsertToolCard(_ context.Context, runID string, toolCall store.ToolCall) (store.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[runID]
	if !ok {
		return store.Message{}, store.ErrNotFound
	}
	for index := range f.messages {
		message := &f.messages[index]
		if message.RunID == runID && message.ToolCall != nil && message.ToolCall.ID == toolCall.ID {
			message.ToolCall = &toolCall
			if toolCall.ResultSummary != "" {
				message.Content = toolCall.ResultSummary
			}
			return *message, nil
		}
	}
	return f.appendMessageLocked(store.MessageInput{
		ConversationID: run.ConversationID,
		RunID:          runID,
		Role:           "tool",
		Content:        toolCall.ResultSummary,
		Status:         "complete",
		ToolCall:       &toolCall,
	})
}

func (f *fakeRepository) ListConversationHistory(_ context.Context, conversationID string, limit int) ([]store.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := make([]store.Message, 0)
	for _, message := range f.messages {
		if message.ConversationID == conversationID {
			items = append(items, message)
		}
	}
	if limit > 0 && len(items) > limit {
		items = items[len(items)-limit:]
	}
	return items, nil
}

func (f *fakeRepository) CreateAgentRun(_ context.Context, conversationID, userID, mode, incidentID, prompt string) (store.AgentRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	conversation, ok := f.conversations[conversationID]
	if !ok || conversation.UserID != userID || conversation.Mode != mode {
		return store.AgentRun{}, store.ErrNotFound
	}
	activeForUser := 0
	activeTotal := 0
	for _, run := range f.runs {
		if run.Status == "running" {
			activeTotal++
			if conversation.UserID == userID {
				activeForUser++
			}
		}
	}
	if activeForUser > 0 || activeTotal >= 4 {
		return store.AgentRun{}, store.ErrConflict
	}
	now := time.Now().UTC()
	run := store.AgentRun{ID: "run-test-" + time.Now().Format("150405.000000000"), ConversationID: conversationID, Mode: mode, IncidentID: incidentID, Status: "running", Prompt: prompt, CreatedAt: now, StartedAt: &now}
	f.runs[run.ID] = run
	return run, nil
}

func (f *fakeRepository) GetAgentRun(_ context.Context, userID, id string) (store.AgentRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[id]
	conversation := f.conversations[run.ConversationID]
	if !ok || conversation.UserID != userID {
		return store.AgentRun{}, store.ErrNotFound
	}
	return run, nil
}

func (f *fakeRepository) GetAgentRunInternal(_ context.Context, id string) (store.AgentRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[id]
	if !ok {
		return store.AgentRun{}, store.ErrNotFound
	}
	return run, nil
}

func (f *fakeRepository) FinishAgentRun(_ context.Context, id, status, errorMessage, reason string) (store.AgentRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[id]
	if !ok {
		return store.AgentRun{}, store.ErrNotFound
	}
	run.Status = status
	run.Error = errorMessage
	run.AbortedReason = reason
	now := time.Now().UTC()
	run.FinishedAt = &now
	f.runs[id] = run
	return run, nil
}

func (f *fakeRepository) IncrementRunToolCalls(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[id]
	if !ok {
		return store.ErrNotFound
	}
	run.ToolCallCount++
	f.runs[id] = run
	return nil
}

func (f *fakeRepository) SetRunDiagnosis(_ context.Context, id, diagnosisID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[id]
	if !ok {
		return store.ErrNotFound
	}
	run.DiagnosisID = diagnosisID
	f.runs[id] = run
	return nil
}

func (f *fakeRepository) AppendRunEvent(_ context.Context, runID, eventType string, payload json.RawMessage) (store.StoredRunEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.runs[runID]; !ok {
		return store.StoredRunEvent{}, store.ErrNotFound
	}
	if _, ok := f.eventSeq[runID]; !ok {
		f.eventSeq[runID] = -1
	}
	event := store.StoredRunEvent{RunID: runID, Seq: f.eventSeq[runID] + 1, Type: eventType, At: time.Now().UTC(), Payload: payload}
	f.eventSeq[runID] = event.Seq
	f.runEvents[runID] = append(f.runEvents[runID], event)
	return event, nil
}

func (f *fakeRepository) ListRunEventsAfter(_ context.Context, runID string, afterSeq int64) ([]store.StoredRunEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	events := make([]store.StoredRunEvent, 0)
	for _, event := range f.runEvents[runID] {
		if event.Seq > afterSeq {
			events = append(events, event)
		}
	}
	return events, nil
}

func (f *fakeRepository) ListRunMessages(_ context.Context, runID string) ([]store.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := make([]store.Message, 0)
	for _, message := range f.messages {
		if message.RunID == runID {
			items = append(items, message)
		}
	}
	return items, nil
}

type fakeAgentClient struct {
	mu       sync.Mutex
	starts   []agentclient.RunRequest
	aborts   []string
	startErr error
	stream   string
	holdOpen bool
	release  chan struct{}
}

func (f *fakeAgentClient) StartRun(_ context.Context, request agentclient.RunRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, request)
	return f.startErr
}

func (f *fakeAgentClient) StreamEvents(context.Context, string, string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.holdOpen {
		release := f.release
		reader, writer := io.Pipe()
		go func() {
			_, _ = writer.Write([]byte(": waiting\n\n"))
			<-release
			_ = writer.Close()
		}()
		return reader, nil
	}
	return io.NopCloser(strings.NewReader(f.stream)), nil
}

func (f *fakeAgentClient) AbortRun(_ context.Context, runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborts = append(f.aborts, runID)
	if f.holdOpen {
		select {
		case <-f.release:
		default:
			close(f.release)
		}
	}
	return nil
}

func max(value, fallback int) int {
	if value < fallback {
		return fallback
	}
	return value
}
