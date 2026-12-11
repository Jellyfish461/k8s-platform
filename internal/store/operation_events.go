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
