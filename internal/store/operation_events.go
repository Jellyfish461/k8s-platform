package store

import (
	"context"
	"fmt"
)

func (p *Postgres) ListOperationToolCards(ctx context.Context, operationID string) ([]Message, error) {
	rows, err := p.db.QueryContext(ctx, messageSelect+`
		WHERE tool_call->>'operation_id' = $1
		ORDER BY created_at, id
	`, operationID)
	if err != nil {
		return nil, fmt.Errorf("list operation tool cards: %w", err)
	}
	defer func() { _ = rows.Close() }()
	messages := []Message{}
	for rows.Next() {
		message, scanErr := scanMessage(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan operation tool card: %w", scanErr)
		}
		if message.ToolCall != nil {
			messages = append(messages, message)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list operation tool cards: %w", err)
	}
	return messages, nil
}

func (p *Postgres) CreateDiagnosisOperationToolCard(ctx context.Context, diagnosisID string, operation Operation) error {
	var runID string
	if err := p.db.QueryRowContext(ctx, `
		SELECT id
		FROM agent_runs
		WHERE diagnosis_id = $1
		ORDER BY created_at DESC
		LIMIT 1
	`, diagnosisID).Scan(&runID); err != nil {
		return fmt.Errorf("find diagnosis run: %w", err)
	}
	_, err := p.UpsertToolCard(ctx, runID, ToolCall{
		ID:               operation.ID,
		OperationID:      operation.ID,
		Tool:             operation.Tool,
		Args:             operation.Params,
		Risk:             operation.Risk,
		Status:           operation.Status,
		RequiresApproval: true,
	})
	if err != nil {
		return fmt.Errorf("create diagnosis operation card: %w", err)
	}
	return nil
}
