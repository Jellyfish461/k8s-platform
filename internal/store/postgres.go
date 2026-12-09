package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"k8s-platform/migrations"
)

type Postgres struct {
	db *sql.DB
}

func Open(ctx context.Context, dsn string) (*Postgres, error) {
	return open(ctx, dsn, true)
}

func OpenWithoutMigrations(ctx context.Context, dsn string) (*Postgres, error) {
	return open(ctx, dsn, false)
}

func open(ctx context.Context, dsn string, runMigrations bool) (*Postgres, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	if runMigrations {
		if err := migrate(db); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return &Postgres{db: db}, nil
}

func migrate(db *sql.DB) error {
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("configure migrations: %w", err)
	}
	if err := goose.Up(db, "."); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	return nil
}

func (p *Postgres) Close() error {
	return p.db.Close()
}

func (p *Postgres) FindUserByEmail(ctx context.Context, email string) (User, error) {
	return p.findUser(ctx, `SELECT id, email, display_name, role, password_hash, created_at FROM users WHERE lower(email) = lower($1)`, email)
}

func (p *Postgres) FindUserByID(ctx context.Context, id string) (User, error) {
	return p.findUser(ctx, `SELECT id, email, display_name, role, password_hash, created_at FROM users WHERE id = $1`, id)
}

func (p *Postgres) findUser(ctx context.Context, query string, arg any) (User, error) {
	var user User
	err := p.db.QueryRowContext(ctx, query, arg).Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.Role,
		&user.PasswordHash,
		&user.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("find user: %w", err)
	}
	return user, nil
}

func (p *Postgres) UpsertAdmin(ctx context.Context, email, displayName, passwordHash string) (User, error) {
	var user User
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO users (email, display_name, role, password_hash)
		VALUES (lower($1), $2, 'admin', $3)
		ON CONFLICT (email) DO UPDATE
		SET display_name = EXCLUDED.display_name,
		    role = 'admin',
		    password_hash = EXCLUDED.password_hash,
		    updated_at = now()
		RETURNING id, email, display_name, role, password_hash, created_at
	`, email, displayName, passwordHash).Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.Role,
		&user.PasswordHash,
		&user.CreatedAt,
	)
	if err != nil {
		return User{}, fmt.Errorf("seed admin: %w", err)
	}
	return user, nil
}

func (p *Postgres) ListOperations(ctx context.Context, filter OperationFilter) ([]Operation, error) {
	if filter.Limit <= 0 || filter.Limit > 200 {
		filter.Limit = 100
	}

	query := `
		SELECT id, tool, params, target, initiator, incident_id, status, result, auto, created_at, updated_at
		FROM operations
		WHERE ($1 = '' OR status = $1)
		ORDER BY created_at DESC
		LIMIT $2
	`
	rows, err := p.db.QueryContext(ctx, query, filter.Status, filter.Limit)
	if err != nil {
		return nil, fmt.Errorf("list operations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	operations := make([]Operation, 0)
	for rows.Next() {
		operation, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		operations = append(operations, operation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list operations: %w", err)
	}
	return operations, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanOperation(row rowScanner) (Operation, error) {
	var operation Operation
	var params, target []byte
	var incidentID, result sql.NullString
	err := row.Scan(
		&operation.ID,
		&operation.Tool,
		&params,
		&target,
		&operation.Initiator,
		&incidentID,
		&operation.Status,
		&result,
		&operation.Auto,
		&operation.CreatedAt,
		&operation.UpdatedAt,
	)
	if err != nil {
		return Operation{}, fmt.Errorf("scan operation: %w", err)
	}
	operation.Params = json.RawMessage(params)
	operation.Target = json.RawMessage(target)
	if incidentID.Valid {
		operation.IncidentID = &incidentID.String
	}
	if result.Valid {
		operation.Result = &result.String
	}
	return operation, nil
}

func (p *Postgres) GetOperation(ctx context.Context, id string) (Operation, error) {
	row := p.db.QueryRowContext(ctx, `
		SELECT id, tool, params, target, initiator, incident_id, status, result, auto, created_at, updated_at
		FROM operations
		WHERE id = $1
	`, id)
	operation, err := scanOperation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, ErrNotFound
	}
	if err != nil {
		return Operation{}, err
	}
	return operation, nil
}

func (p *Postgres) DecideOperation(ctx context.Context, decision Decision) (Operation, error) {
	if !decision.Approve && decision.Reason == "" {
		return Operation{}, ErrReasonNeeded
	}

	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return Operation{}, fmt.Errorf("begin decision transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var initiator, status string
	err = tx.QueryRowContext(ctx, `SELECT initiator, status FROM operations WHERE id = $1 FOR UPDATE`, decision.OperationID).Scan(&initiator, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, ErrNotFound
	}
	if err != nil {
		return Operation{}, fmt.Errorf("lock operation: %w", err)
	}
	if initiator == "user:"+decision.ApproverID {
		return Operation{}, ErrSelfApproval
	}
	if status != "pending_approval" {
		return Operation{}, ErrConflict
	}

	nextStatus := "rejected"
	decisionLabel := "rejected"
	if decision.Approve {
		nextStatus = "approved"
		decisionLabel = "approved"
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO approvals (operation_id, approver_id, decision, reason)
		VALUES ($1, $2, $3, $4)
	`, decision.OperationID, decision.ApproverID, decisionLabel, decision.Reason); err != nil {
		return Operation{}, fmt.Errorf("record approval: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE operations
		SET status = $2, updated_at = now()
		WHERE id = $1
	`, decision.OperationID, nextStatus); err != nil {
		return Operation{}, fmt.Errorf("update operation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Operation{}, fmt.Errorf("commit decision: %w", err)
	}
	return p.GetOperation(ctx, decision.OperationID)
}

func (p *Postgres) GetAutoExecution(ctx context.Context) (AutoExecution, error) {
	var settings AutoExecution
	var whitelist []byte
	err := p.db.QueryRowContext(ctx, `
		SELECT auto_execute_enabled, whitelist
		FROM app_settings
		WHERE id = 1
	`).Scan(&settings.Enabled, &whitelist)
	if errors.Is(err, sql.ErrNoRows) {
		return AutoExecution{Enabled: false, Whitelist: []WhitelistRule{}}, nil
	}
	if err != nil {
		return AutoExecution{}, fmt.Errorf("get auto execution settings: %w", err)
	}
	if err := json.Unmarshal(whitelist, &settings.Whitelist); err != nil {
		return AutoExecution{}, fmt.Errorf("decode whitelist: %w", err)
	}
	if settings.Whitelist == nil {
		settings.Whitelist = []WhitelistRule{}
	}
	return settings, nil
}

func (p *Postgres) SaveAutoExecution(ctx context.Context, settings AutoExecution) (AutoExecution, error) {
	if settings.Whitelist == nil {
		settings.Whitelist = []WhitelistRule{}
	}
	whitelist, err := json.Marshal(settings.Whitelist)
	if err != nil {
		return AutoExecution{}, fmt.Errorf("encode whitelist: %w", err)
	}
	_, err = p.db.ExecContext(ctx, `
		INSERT INTO app_settings (id, auto_execute_enabled, whitelist, updated_at)
		VALUES (1, $1, $2, now())
		ON CONFLICT (id) DO UPDATE
		SET auto_execute_enabled = EXCLUDED.auto_execute_enabled,
		    whitelist = EXCLUDED.whitelist,
		    updated_at = now()
	`, settings.Enabled, whitelist)
	if err != nil {
		return AutoExecution{}, fmt.Errorf("save auto execution settings: %w", err)
	}
	return settings, nil
}
