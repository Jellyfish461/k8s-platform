package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

const releaseRecordSelect = `
	SELECT id, kind, version, image_sha, operator, status,
	       previous_version, previous_image_sha, detail,
	       started_at, finished_at, created_at, updated_at
	FROM release_records
`

func (p *Postgres) CreateReleaseRecord(ctx context.Context, input ReleaseRecordInput) (ReleaseRecord, error) {
	record := ReleaseRecord{
		ID:               newID("rel"),
		Kind:             input.Kind,
		Version:          input.Version,
		ImageSHA:         input.ImageSHA,
		Operator:         input.Operator,
		Status:           "running",
		PreviousVersion:  input.PreviousVersion,
		PreviousImageSHA: input.PreviousImageSHA,
		StartedAt:        time.Now().UTC(),
	}
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO release_records (
			id, kind, version, image_sha, operator, status,
			previous_version, previous_image_sha, started_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at
	`, record.ID, record.Kind, record.Version, record.ImageSHA, record.Operator,
		record.Status, record.PreviousVersion, record.PreviousImageSHA, record.StartedAt,
	).Scan(&record.CreatedAt, &record.UpdatedAt)
	if err != nil {
		return ReleaseRecord{}, fmt.Errorf("insert release record: %w", err)
	}
	return record, nil
}

func (p *Postgres) FinishReleaseRecord(ctx context.Context, id, status, detail string) (ReleaseRecord, error) {
	var record ReleaseRecord
	err := p.db.QueryRowContext(ctx, `
		UPDATE release_records
		SET status = $2, detail = $3, finished_at = now(), updated_at = now()
		WHERE id = $1
		RETURNING id, kind, version, image_sha, operator, status,
		          previous_version, previous_image_sha, detail,
		          started_at, finished_at, created_at, updated_at
	`, id, status, detail).Scan(
		&record.ID, &record.Kind, &record.Version, &record.ImageSHA, &record.Operator,
		&record.Status, &record.PreviousVersion, &record.PreviousImageSHA, &record.Detail,
		&record.StartedAt, &record.FinishedAt, &record.CreatedAt, &record.UpdatedAt,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return ReleaseRecord{}, ErrNotFound
		}
		return ReleaseRecord{}, fmt.Errorf("finish release record: %w", err)
	}
	return record, nil
}

func (p *Postgres) ListReleaseRecords(ctx context.Context, filter ReleaseRecordFilter) (ReleaseRecordPage, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}
	where := make([]string, 0, 1)
	args := make([]any, 0, 1)
	if filter.Kind != "" {
		args = append(args, filter.Kind)
		where = append(where, fmt.Sprintf("kind = $%d", len(args)))
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM release_records`+whereSQL, args...).Scan(&total); err != nil {
		return ReleaseRecordPage{}, fmt.Errorf("count release records: %w", err)
	}
	queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := p.db.QueryContext(ctx, releaseRecordSelect+whereSQL+
		fmt.Sprintf(" ORDER BY started_at DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2),
		queryArgs...)
	if err != nil {
		return ReleaseRecordPage{}, fmt.Errorf("list release records: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]ReleaseRecord, 0)
	for rows.Next() {
		record, scanErr := scanReleaseRecord(rows)
		if scanErr != nil {
			return ReleaseRecordPage{}, scanErr
		}
		items = append(items, record)
	}
	if err := rows.Err(); err != nil {
		return ReleaseRecordPage{}, fmt.Errorf("read release records: %w", err)
	}
	return ReleaseRecordPage{Items: items, Total: total, Page: filter.Page, PageSize: filter.PageSize}, nil
}

type releaseRecordScanner interface {
	Scan(dest ...any) error
}

func scanReleaseRecord(scanner releaseRecordScanner) (ReleaseRecord, error) {
	var record ReleaseRecord
	err := scanner.Scan(
		&record.ID, &record.Kind, &record.Version, &record.ImageSHA, &record.Operator,
		&record.Status, &record.PreviousVersion, &record.PreviousImageSHA, &record.Detail,
		&record.StartedAt, &record.FinishedAt, &record.CreatedAt, &record.UpdatedAt,
	)
	if err != nil {
		return ReleaseRecord{}, fmt.Errorf("scan release record: %w", err)
	}
	return record, nil
}
