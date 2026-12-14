package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const agentRunLock = int64(72658475)

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (p *Postgres) CreateConversation(ctx context.Context, input ConversationInput) (Conversation, error) {
	if input.UserID == "" {
		return Conversation{}, errors.New("conversation user is required")
	}
	if input.Mode != "chat" && input.Mode != "diagnose" {
		return Conversation{}, errors.New("conversation mode must be chat or diagnose")
	}
	pageContext, err := json.Marshal(input.PageContext)
	if err != nil {
		return Conversation{}, fmt.Errorf("marshal page context: %w", err)
	}
	scope, err := json.Marshal(input.Scope)
	if err != nil {
		return Conversation{}, fmt.Errorf("marshal conversation scope: %w", err)
	}
	var conversation Conversation
	var pageContextValue []byte
	var scopeValue []byte
	err = p.db.QueryRowContext(ctx, `
		INSERT INTO conversations (id, user_id, title, mode, page_context, scope)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, user_id, title, mode, page_context, scope, status, created_at, updated_at,
		          last_message_at, message_count
	`, newID("conv"), input.UserID, strings.TrimSpace(input.Title), input.Mode, pageContext, scope).Scan(
		&conversation.ID,
		&conversation.UserID,
		&conversation.Title,
		&conversation.Mode,
		&pageContextValue,
		&scopeValue,
		&conversation.Status,
		&conversation.CreatedAt,
		&conversation.UpdatedAt,
		&conversation.LastMessageAt,
		&conversation.MessageCount,
	)
	if err != nil {
		return Conversation{}, fmt.Errorf("create conversation: %w", err)
	}
	_ = json.Unmarshal(pageContextValue, &conversation.PageContext)
	_ = json.Unmarshal(scopeValue, &conversation.Scope)
	if conversation.Scope != nil && *conversation.Scope == (Scope{}) {
		conversation.Scope = nil
	}
	return conversation, nil
}

const conversationSelect = `
	SELECT
		c.id, c.user_id, c.title, c.mode, c.page_context, c.scope, c.status, c.created_at, c.updated_at,
		c.last_message_at, c.message_count, COALESCE(r.id, '')
	FROM conversations c
	LEFT JOIN agent_runs r ON r.conversation_id = c.id
		AND r.mode IN ('chat', 'diagnose')
		AND r.status IN ('queued', 'running')
`

func scanConversation(row rowScanner) (Conversation, error) {
	var conversation Conversation
	var pageContext []byte
	var scope []byte
	err := row.Scan(
		&conversation.ID,
		&conversation.UserID,
		&conversation.Title,
		&conversation.Mode,
		&pageContext,
		&scope,
		&conversation.Status,
		&conversation.CreatedAt,
		&conversation.UpdatedAt,
		&conversation.LastMessageAt,
		&conversation.MessageCount,
		&conversation.ActiveRunID,
	)
	if err != nil {
		return Conversation{}, err
	}
	if len(pageContext) > 0 {
		_ = json.Unmarshal(pageContext, &conversation.PageContext)
		if conversation.PageContext != nil && *conversation.PageContext == (PageContext{}) {
			conversation.PageContext = nil
		}
	}
	if len(scope) > 0 {
		_ = json.Unmarshal(scope, &conversation.Scope)
		if conversation.Scope != nil && *conversation.Scope == (Scope{}) {
			conversation.Scope = nil
		}
	}
	return conversation, nil
}

func (p *Postgres) UpdateConversationScope(ctx context.Context, userID, id string, scope Scope) error {
	encoded, err := json.Marshal(scope)
	if err != nil {
		return fmt.Errorf("marshal conversation scope: %w", err)
	}
	result, err := p.db.ExecContext(ctx, `
		UPDATE conversations
		SET scope = $3,
			updated_at = now()
		WHERE user_id = $1 AND id = $2
	`, userID, id, encoded)
	if err != nil {
		return fmt.Errorf("update conversation scope: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count conversation scope update: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListConversations(ctx context.Context, userID string, page, pageSize int) (ConversationPage, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM conversations WHERE user_id = $1`, userID).Scan(&total); err != nil {
		return ConversationPage{}, fmt.Errorf("count conversations: %w", err)
	}
	rows, err := p.db.QueryContext(ctx, conversationSelect+`
		WHERE c.user_id = $1
		ORDER BY c.updated_at DESC, c.id DESC
		LIMIT $2 OFFSET $3
	`, userID, pageSize, (page-1)*pageSize)
	if err != nil {
		return ConversationPage{}, fmt.Errorf("list conversations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := ConversationPage{Items: []Conversation{}, Total: total, Page: page, PageSize: pageSize}
	for rows.Next() {
		conversation, err := scanConversation(rows)
		if err != nil {
			return ConversationPage{}, fmt.Errorf("scan conversation: %w", err)
		}
		result.Items = append(result.Items, conversation)
	}
	if err := rows.Err(); err != nil {
		return ConversationPage{}, fmt.Errorf("list conversations: %w", err)
	}
	return result, nil
}

func (p *Postgres) GetConversation(ctx context.Context, userID, id string) (Conversation, error) {
	conversation, err := scanConversation(p.db.QueryRowContext(ctx, conversationSelect+` WHERE c.user_id = $1 AND c.id = $2`, userID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	if err != nil {
		return Conversation{}, fmt.Errorf("get conversation: %w", err)
	}
	return conversation, nil
}

const messageSelect = `
	SELECT id, conversation_id, role, content, status, created_at, COALESCE(run_id, ''),
	       tool_call, tool_calls, diagnosis_id, sequence_number
	FROM messages
`

func scanMessage(row rowScanner) (Message, error) {
	var message Message
	var toolCall []byte
	var toolCalls []byte
	err := row.Scan(
		&message.ID,
		&message.ConversationID,
		&message.Role,
		&message.Content,
		&message.Status,
		&message.CreatedAt,
		&message.RunID,
		&toolCall,
		&toolCalls,
		&message.DiagnosisID,
		&message.Sequence,
	)
	if err != nil {
		return Message{}, err
	}
	if len(toolCall) > 0 {
		message.ToolCall = &ToolCall{}
		_ = json.Unmarshal(toolCall, message.ToolCall)
	}
	if len(toolCalls) > 0 {
		_ = json.Unmarshal(toolCalls, &message.ToolCalls)
	}
	return message, nil
}

func encodeToolCalls(calls []ToolCall) ([]byte, error) {
	if calls == nil {
		calls = []ToolCall{}
	}
	return json.Marshal(calls)
}

func (p *Postgres) AppendMessage(ctx context.Context, input MessageInput) (Message, error) {
	toolCalls, err := encodeToolCalls(input.ToolCalls)
	if err != nil {
		return Message{}, fmt.Errorf("marshal tool calls: %w", err)
	}
	var toolCall []byte
	if input.ToolCall != nil {
		toolCall, err = json.Marshal(input.ToolCall)
		if err != nil {
			return Message{}, fmt.Errorf("marshal tool call: %w", err)
		}
	}
	var message Message
	err = p.db.QueryRowContext(ctx, `
		INSERT INTO messages (id, conversation_id, role, content, status, run_id, tool_call, tool_calls, diagnosis_id)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, $9)
		RETURNING id, conversation_id, role, content, status, created_at, COALESCE(run_id, ''),
		          tool_call, tool_calls, diagnosis_id, sequence_number
	`,
		newID("msg"), input.ConversationID, input.Role, input.Content, input.Status, input.RunID,
		toolCall, toolCalls, input.DiagnosisID,
	).Scan(
		&message.ID,
		&message.ConversationID,
		&message.Role,
		&message.Content,
		&message.Status,
		&message.CreatedAt,
		&message.RunID,
		&toolCall,
		&toolCalls,
		&message.DiagnosisID,
		&message.Sequence,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, fmt.Errorf("append message: %w", err)
	}
	if len(toolCall) > 0 {
		message.ToolCall = &ToolCall{}
		_ = json.Unmarshal(toolCall, message.ToolCall)
	}
	_ = json.Unmarshal(toolCalls, &message.ToolCalls)

	_, err = p.db.ExecContext(ctx, `
		UPDATE conversations
		SET message_count = message_count + 1, last_message_at = $2, updated_at = $2
		WHERE id = $1
	`, input.ConversationID, time.Now().UTC())
	if err != nil {
		return Message{}, fmt.Errorf("update conversation counters: %w", err)
	}
	return message, nil
}

func (p *Postgres) UpsertToolCard(ctx context.Context, runID string, toolCall ToolCall) (Message, error) {
	card, err := json.Marshal(toolCall)
	if err != nil {
		return Message{}, fmt.Errorf("marshal tool card: %w", err)
	}
	var toolCallValue []byte
	var toolCallsValue []byte
	var message Message
	err = p.db.QueryRowContext(ctx, `
		UPDATE messages
		SET tool_call = $2,
		    content = CASE WHEN $3 <> '' THEN $3 ELSE content END,
		    status = CASE WHEN $3 <> '' THEN 'complete' ELSE status END
		WHERE run_id = $1 AND tool_call->>'id' = $4
		RETURNING id, conversation_id, role, content, status, created_at, COALESCE(run_id, ''),
		          tool_call, tool_calls, diagnosis_id, sequence_number
	`, runID, card, toolCall.ResultSummary, toolCall.ID).Scan(
		&message.ID,
		&message.ConversationID,
		&message.Role,
		&message.Content,
		&message.Status,
		&message.CreatedAt,
		&message.RunID,
		&toolCallValue,
		&toolCallsValue,
		&message.DiagnosisID,
		&message.Sequence,
	)
	if errors.Is(err, sql.ErrNoRows) {
		var conversationID string
		err = p.db.QueryRowContext(ctx, `SELECT conversation_id FROM agent_runs WHERE id = $1`, runID).Scan(&conversationID)
		if errors.Is(err, sql.ErrNoRows) {
			return Message{}, ErrNotFound
		}
		if err != nil {
			return Message{}, fmt.Errorf("load tool card run: %w", err)
		}
		return p.AppendMessage(ctx, MessageInput{
			ConversationID: conversationID,
			RunID:          runID,
			Role:           "tool",
			Content:        toolCall.ResultSummary,
			Status:         "complete",
			ToolCall:       &toolCall,
		})
	}
	if err != nil {
		return Message{}, fmt.Errorf("update tool card: %w", err)
	}
	if len(toolCallValue) > 0 {
		message.ToolCall = &ToolCall{}
		_ = json.Unmarshal(toolCallValue, message.ToolCall)
	}
	_ = json.Unmarshal(toolCallsValue, &message.ToolCalls)
	return message, nil
}

func (p *Postgres) ListMessages(ctx context.Context, userID, conversationID string, page, pageSize int) (MessagePage, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	var total int
	err := p.db.QueryRowContext(ctx, `
		SELECT count(*) FROM messages m
		JOIN conversations c ON c.id = m.conversation_id
		WHERE c.user_id = $1 AND c.id = $2
	`, userID, conversationID).Scan(&total)
	if err != nil {
		return MessagePage{}, fmt.Errorf("count messages: %w", err)
	}
	rows, err := p.db.QueryContext(ctx, messageSelect+`
		WHERE conversation_id = $1
		ORDER BY sequence_number
		LIMIT $2 OFFSET $3
	`, conversationID, pageSize, (page-1)*pageSize)
	if err != nil {
		return MessagePage{}, fmt.Errorf("list messages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := MessagePage{Items: []Message{}, Total: total, Page: page, PageSize: pageSize}
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return MessagePage{}, fmt.Errorf("scan message: %w", err)
		}
		result.Items = append(result.Items, message)
	}
	if err := rows.Err(); err != nil {
		return MessagePage{}, fmt.Errorf("list messages: %w", err)
	}
	return result, nil
}

func (p *Postgres) ListConversationHistory(ctx context.Context, conversationID string, limit int) ([]Message, error) {
	if limit <= 0 || limit > 100 {
		limit = 40
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, conversation_id, role, content, status, created_at, COALESCE(run_id, ''),
		       tool_call, tool_calls, diagnosis_id, sequence_number
		FROM (
			SELECT id, conversation_id, role, content, status, created_at, run_id, tool_call, tool_calls, diagnosis_id, sequence_number
			FROM messages WHERE conversation_id = $1
			ORDER BY sequence_number DESC LIMIT $2
		) recent
		ORDER BY sequence_number
	`, conversationID, limit)
	if err != nil {
		return nil, fmt.Errorf("list conversation history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	messages := []Message{}
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan conversation history: %w", err)
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list conversation history: %w", err)
	}
	return messages, nil
}

func (p *Postgres) CreateAgentRun(ctx context.Context, conversationID, userID, mode, incidentID, prompt string) (AgentRun, error) {
	if mode != "chat" && mode != "diagnose" {
		return AgentRun{}, ErrNotFound
	}
	return p.createAgentRun(ctx, conversationID, userID, mode, "running", incidentID, prompt, "", "")
}

func (p *Postgres) CreateQueuedDiagnosisRun(ctx context.Context, conversationID, userID, incidentID, prompt string) (AgentRun, error) {
	return p.createAgentRun(ctx, conversationID, userID, "diagnose", "queued", incidentID, prompt, "", "")
}

func (p *Postgres) createAgentRun(
	ctx context.Context,
	conversationID, userID, mode, status, incidentID, prompt, parentRunID, researchRunID string,
) (AgentRun, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentRun{}, fmt.Errorf("begin agent run transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, agentRunLock); err != nil {
		return AgentRun{}, fmt.Errorf("lock agent runs: %w", err)
	}
	var ownerID, conversationMode string
	err = tx.QueryRowContext(ctx, `SELECT user_id, mode FROM conversations WHERE id = $1 FOR UPDATE`, conversationID).Scan(&ownerID, &conversationMode)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRun{}, ErrNotFound
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("load conversation: %w", err)
	}
	if ownerID != userID || conversationMode != mode {
		return AgentRun{}, ErrNotFound
	}
	var activeCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM agent_runs WHERE status = 'running'`).Scan(&activeCount); err != nil {
		return AgentRun{}, fmt.Errorf("count active runs: %w", err)
	}
	if activeCount >= 4 {
		return AgentRun{}, ErrConflict
	}
	now := time.Now().UTC()
	run := AgentRun{
		ID:             newID("run"),
		ConversationID: conversationID,
		Mode:           mode,
		Status:         status,
		IncidentID:     incidentID,
		Prompt:         prompt,
		CreatedAt:      now,
		ParentRunID:    parentRunID,
		ResearchRunID:  researchRunID,
	}
	if status == "running" {
		run.StartedAt = &now
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO agent_runs (
			id, conversation_id, user_id, mode, incident_id, status, prompt, created_at, started_at,
			parent_run_id, research_run_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, run.ID, run.ConversationID, userID, run.Mode, run.IncidentID, run.Status, run.Prompt, run.CreatedAt,
		run.StartedAt, run.ParentRunID, run.ResearchRunID)
	if isUniqueViolation(err) {
		return AgentRun{}, ErrConflict
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("create agent run: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return AgentRun{}, fmt.Errorf("commit agent run: %w", err)
	}
	return run, nil
}

func (p *Postgres) CreateResearchRun(ctx context.Context, parentRunID, userID, prompt string) (AgentRun, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentRun{}, fmt.Errorf("begin research run transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, agentRunLock); err != nil {
		return AgentRun{}, fmt.Errorf("lock agent runs: %w", err)
	}
	var conversationID, ownerID, parentMode, parentStatus, incidentID, researchRunID string
	err = tx.QueryRowContext(ctx, `
		SELECT conversation_id, user_id, mode, status, incident_id, research_run_id
		FROM agent_runs
		WHERE id = $1
		FOR UPDATE
	`, parentRunID).Scan(&conversationID, &ownerID, &parentMode, &parentStatus, &incidentID, &researchRunID)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRun{}, ErrNotFound
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("load parent run: %w", err)
	}
	if ownerID != userID {
		return AgentRun{}, ErrNotFound
	}
	if parentMode != "diagnose" || parentStatus != "queued" || researchRunID != "" {
		return AgentRun{}, ErrConflict
	}
	var conversationMode string
	if err := tx.QueryRowContext(ctx, `SELECT mode FROM conversations WHERE id = $1 FOR UPDATE`, conversationID).Scan(&conversationMode); err != nil {
		return AgentRun{}, fmt.Errorf("load parent conversation: %w", err)
	}
	if conversationMode != "diagnose" {
		return AgentRun{}, ErrConflict
	}
	var activeCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM agent_runs WHERE status = 'running'`).Scan(&activeCount); err != nil {
		return AgentRun{}, fmt.Errorf("count active runs: %w", err)
	}
	if activeCount >= 4 {
		return AgentRun{}, ErrConflict
	}
	now := time.Now().UTC()
	run := AgentRun{
		ID:             newID("run"),
		ConversationID: conversationID,
		Mode:           "research",
		Status:         "running",
		IncidentID:     incidentID,
		Prompt:         prompt,
		CreatedAt:      now,
		StartedAt:      &now,
		ParentRunID:    parentRunID,
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO agent_runs (
			id, conversation_id, user_id, mode, incident_id, status, prompt, created_at, started_at,
			parent_run_id, research_run_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, run.ID, run.ConversationID, userID, run.Mode, run.IncidentID, run.Status, run.Prompt,
		run.CreatedAt, run.StartedAt, run.ParentRunID, run.ResearchRunID)
	if isUniqueViolation(err) {
		return AgentRun{}, ErrConflict
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("create research run: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_runs SET research_run_id = $2 WHERE id = $1`, parentRunID, run.ID); err != nil {
		return AgentRun{}, fmt.Errorf("link research run: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return AgentRun{}, fmt.Errorf("commit research run: %w", err)
	}
	return run, nil
}

const agentRunSelectColumns = `
	id, conversation_id, mode, incident_id, status, prompt, created_at, started_at, finished_at,
	tool_call_count, error, aborted_reason, diagnosis_id, parent_run_id, research_run_id
`

func (p *Postgres) GetAgentRun(ctx context.Context, userID, id string) (AgentRun, error) {
	row := p.db.QueryRowContext(ctx,
		`SELECT `+agentRunSelectColumns+` FROM agent_runs WHERE id = $1 AND user_id = $2`,
		id, userID)
	run, err := scanAgentRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRun{}, ErrNotFound
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("get agent run: %w", err)
	}
	return run, nil
}

func (p *Postgres) GetAgentRunInternal(ctx context.Context, id string) (AgentRun, error) {
	row := p.db.QueryRowContext(ctx,
		`SELECT `+agentRunSelectColumns+` FROM agent_runs WHERE id = $1`,
		id)
	run, err := scanAgentRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRun{}, ErrNotFound
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("get agent run internally: %w", err)
	}
	return run, nil
}

func (p *Postgres) GetActiveIncidentRun(ctx context.Context, incidentID string) (AgentRun, error) {
	row := p.db.QueryRowContext(ctx,
		`SELECT `+agentRunSelectColumns+`
		 FROM agent_runs
		 WHERE incident_id = $1 AND mode IN ('chat', 'diagnose') AND status IN ('queued', 'running')
		 ORDER BY created_at DESC, id DESC
		 LIMIT 1`,
		incidentID)
	run, err := scanAgentRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRun{}, ErrNotFound
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("get active incident run: %w", err)
	}
	return run, nil
}

func scanAgentRun(row rowScanner) (AgentRun, error) {
	var run AgentRun
	err := row.Scan(
		&run.ID,
		&run.ConversationID,
		&run.Mode,
		&run.IncidentID,
		&run.Status,
		&run.Prompt,
		&run.CreatedAt,
		&run.StartedAt,
		&run.FinishedAt,
		&run.ToolCallCount,
		&run.Error,
		&run.AbortedReason,
		&run.DiagnosisID,
		&run.ParentRunID,
		&run.ResearchRunID,
	)
	return run, err
}

func (p *Postgres) StartAgentRun(ctx context.Context, id string) (AgentRun, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentRun{}, fmt.Errorf("begin start agent run transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, agentRunLock); err != nil {
		return AgentRun{}, fmt.Errorf("lock agent runs: %w", err)
	}
	var activeCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM agent_runs WHERE status = 'running'`).Scan(&activeCount); err != nil {
		return AgentRun{}, fmt.Errorf("count active runs: %w", err)
	}
	if activeCount >= 4 {
		return AgentRun{}, ErrConflict
	}
	row := tx.QueryRowContext(ctx, `
		UPDATE agent_runs
		SET status = 'running', started_at = COALESCE(started_at, now())
		WHERE id = $1 AND status = 'queued'
		RETURNING `+agentRunSelectColumns,
		id)
	run, err := scanAgentRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if existsErr := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_runs WHERE id = $1)`, id).Scan(&exists); existsErr != nil {
			return AgentRun{}, fmt.Errorf("check agent run: %w", existsErr)
		}
		if !exists {
			return AgentRun{}, ErrNotFound
		}
		return AgentRun{}, ErrConflict
	}
	if isUniqueViolation(err) {
		return AgentRun{}, ErrConflict
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("start agent run: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return AgentRun{}, fmt.Errorf("commit agent run start: %w", err)
	}
	return run, nil
}

func (p *Postgres) FinishAgentRun(ctx context.Context, id, status, errorMessage, abortedReason string) (AgentRun, error) {
	if status != "completed" && status != "aborted" && status != "failed" {
		return AgentRun{}, errors.New("invalid terminal run status")
	}
	row := p.db.QueryRowContext(ctx, `
		UPDATE agent_runs
		SET status = $2, error = $3, aborted_reason = $4,
		    finished_at = CASE WHEN finished_at IS NULL THEN now() ELSE finished_at END
		WHERE id = $1
		RETURNING `+agentRunSelectColumns,
		id, status, errorMessage, abortedReason)
	run, err := scanAgentRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRun{}, ErrNotFound
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("finish agent run: %w", err)
	}
	return run, nil
}

func (p *Postgres) IncrementRunToolCalls(ctx context.Context, id string) error {
	if _, err := p.db.ExecContext(ctx, `UPDATE agent_runs SET tool_call_count = tool_call_count + 1 WHERE id = $1`, id); err != nil {
		return fmt.Errorf("increment run tool calls: %w", err)
	}
	return nil
}

func (p *Postgres) SetRunDiagnosis(ctx context.Context, id, diagnosisID string) error {
	if _, err := p.db.ExecContext(ctx, `UPDATE agent_runs SET diagnosis_id = $2 WHERE id = $1`, id, diagnosisID); err != nil {
		return fmt.Errorf("set run diagnosis: %w", err)
	}
	return nil
}

func (p *Postgres) AppendRunEvent(ctx context.Context, runID, eventType string, payload json.RawMessage) (StoredRunEvent, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return StoredRunEvent{}, fmt.Errorf("begin event transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, runID); err != nil {
		return StoredRunEvent{}, fmt.Errorf("lock run events: %w", err)
	}
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(seq), -1) + 1 FROM agent_run_events WHERE run_id = $1`, runID).Scan(&seq); err != nil {
		return StoredRunEvent{}, fmt.Errorf("next event sequence: %w", err)
	}
	event := StoredRunEvent{RunID: runID, Seq: seq, Type: eventType, At: time.Now().UTC(), Payload: payload}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO agent_run_events (run_id, seq, type, payload, created_at)
		VALUES ($1, $2, $3, $4, $5)
	`, event.RunID, event.Seq, event.Type, []byte(event.Payload), event.At)
	if err != nil {
		return StoredRunEvent{}, fmt.Errorf("append run event: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return StoredRunEvent{}, fmt.Errorf("commit run event: %w", err)
	}
	return event, nil
}

func (p *Postgres) ListRunEventsAfter(ctx context.Context, runID string, afterSeq int64) ([]StoredRunEvent, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT run_id, seq, type, created_at, payload
		FROM agent_run_events WHERE run_id = $1 AND seq > $2
		ORDER BY seq
	`, runID, afterSeq)
	if err != nil {
		return nil, fmt.Errorf("list run events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	events := []StoredRunEvent{}
	for rows.Next() {
		var event StoredRunEvent
		if err := rows.Scan(&event.RunID, &event.Seq, &event.Type, &event.At, &event.Payload); err != nil {
			return nil, fmt.Errorf("scan run event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list run events: %w", err)
	}
	return events, nil
}

func (p *Postgres) ListRunMessages(ctx context.Context, runID string) ([]Message, error) {
	rows, err := p.db.QueryContext(ctx, messageSelect+` WHERE run_id = $1 ORDER BY sequence_number`, runID)
	if err != nil {
		return nil, fmt.Errorf("list run messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	messages := []Message{}
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan run message: %w", err)
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list run messages: %w", err)
	}
	return messages, nil
}
