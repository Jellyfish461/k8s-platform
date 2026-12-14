package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (p *Postgres) CreateResearchNote(ctx context.Context, input ResearchNoteInput) (ResearchNote, error) {
	if strings.TrimSpace(input.IncidentID) == "" || strings.TrimSpace(input.RunID) == "" ||
		strings.TrimSpace(input.ConversationID) == "" || strings.TrimSpace(input.Summary) == "" {
		return ResearchNote{}, errors.New("research note requires incident, run, conversation and summary")
	}
	findings := input.Findings
	if findings == nil {
		findings = []ResearchFinding{}
	}
	encoded, err := json.Marshal(findings)
	if err != nil {
		return ResearchNote{}, fmt.Errorf("marshal research findings: %w", err)
	}
	note := ResearchNote{
		ID:             newID("note"),
		IncidentID:     input.IncidentID,
		RunID:          input.RunID,
		ConversationID: input.ConversationID,
		Summary:        input.Summary,
		Findings:       findings,
	}
	var findingsValue []byte
	err = p.db.QueryRowContext(ctx, `
		INSERT INTO incident_research_notes (id, incident_id, run_id, conversation_id, summary, findings, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, incident_id, run_id, conversation_id, summary, findings, created_at
	`, note.ID, note.IncidentID, note.RunID, note.ConversationID, note.Summary, encoded, time.Now().UTC()).Scan(
		&note.ID,
		&note.IncidentID,
		&note.RunID,
		&note.ConversationID,
		&note.Summary,
		&findingsValue,
		&note.CreatedAt,
	)
	if isUniqueViolation(err) {
		return ResearchNote{}, ErrConflict
	}
	if err != nil {
		return ResearchNote{}, fmt.Errorf("create research note: %w", err)
	}
	if len(findingsValue) > 0 {
		_ = json.Unmarshal(findingsValue, &note.Findings)
	}
	note.CreatedAt = note.CreatedAt.UTC()
	return note, nil
}

func (p *Postgres) ListIncidentResearchNotes(ctx context.Context, incidentID string) ([]ResearchNote, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, incident_id, run_id, conversation_id, summary, findings, created_at
		FROM incident_research_notes
		WHERE incident_id = $1
		ORDER BY created_at DESC, id DESC
	`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("list incident research notes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	notes := []ResearchNote{}
	for rows.Next() {
		var note ResearchNote
		var findingsValue []byte
		if err := rows.Scan(
			&note.ID,
			&note.IncidentID,
			&note.RunID,
			&note.ConversationID,
			&note.Summary,
			&findingsValue,
			&note.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan research note: %w", err)
		}
		if len(findingsValue) > 0 {
			_ = json.Unmarshal(findingsValue, &note.Findings)
		}
		if note.Findings == nil {
			note.Findings = []ResearchFinding{}
		}
		note.CreatedAt = note.CreatedAt.UTC()
		notes = append(notes, note)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incident research notes: %w", err)
	}
	return notes, nil
}
