package store

import (
	"context"
	"fmt"
)

// ListClosedIncidentIDsMissingCorpus returns closed incidents whose factual
// corpus entry has not been written yet. Callers can use it to retry indexing
// after a transient embedding or database failure.
func (p *Postgres) ListClosedIncidentIDsMissingCorpus(ctx context.Context, limit int) ([]string, error) {
	if limit < 1 {
		limit = 50
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT i.id
		FROM incidents i
		WHERE i.closed_at IS NOT NULL
			AND NOT EXISTS (
				SELECT 1 FROM knowledge_entries e
				WHERE e.id = 'kb-corpus-' || i.id
			)
		ORDER BY i.closed_at, i.id
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("list closed incidents missing corpus: %w", err)
	}
	defer func() { _ = rows.Close() }()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan closed incident missing corpus: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate closed incidents missing corpus: %w", err)
	}
	return ids, nil
}
