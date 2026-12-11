package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"k8s-platform/internal/auth"
	"k8s-platform/migrations"
)

type Postgres struct {
	db              *sql.DB
	operationEvents chan string
	listenerCtx     context.Context
	listenerCancel  context.CancelFunc
	listenerConn    *sql.Conn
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
	repository := &Postgres{db: db, operationEvents: make(chan string, 128)}
	if err := repository.listenOperations(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return repository, nil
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
	if p.listenerCancel != nil {
		p.listenerCancel()
	}
	if p.listenerConn != nil {
		_ = p.listenerConn.Close()
	}
	return p.db.Close()
}

func (p *Postgres) listenOperations() error {
	ctx, cancel := context.WithCancel(context.Background())
	conn, err := p.db.Conn(ctx)
	if err != nil {
		cancel()
		return fmt.Errorf("acquire operation listener connection: %w", err)
	}
	if err := conn.Raw(func(driverConn any) error {
		pgConn := driverConn.(*stdlib.Conn).Conn()
		_, err := pgConn.Exec(ctx, "LISTEN operations_updates")
		return err
	}); err != nil {
		_ = conn.Close()
		cancel()
		return fmt.Errorf("listen operation updates: %w", err)
	}

	p.listenerCtx = ctx
	p.listenerCancel = cancel
	p.listenerConn = conn
	go func() {
		_ = conn.Raw(func(driverConn any) error {
			pgConn := driverConn.(*stdlib.Conn).Conn()
			for {
				notification, err := pgConn.WaitForNotification(ctx)
				if err != nil {
					return err
				}
				select {
				case p.operationEvents <- notification.Payload:
				default:
				}
			}
		})
	}()
	return nil
}

func (p *Postgres) OperationEvents() <-chan string {
	return p.operationEvents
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

func (p *Postgres) GetAutoExecution(ctx context.Context) (AutoExecution, error) {
	var settings AutoExecution
	var whitelist []byte
	var updatedByID sql.NullString
	var updatedByEmail sql.NullString
	var updatedByName sql.NullString
	var updatedByRole sql.NullString
	var updatedByCreatedAt sql.NullTime
	err := p.db.QueryRowContext(ctx, `
		SELECT s.auto_execute_enabled, s.whitelist, s.updated_at,
		       u.id, u.email, u.display_name, u.role, u.created_at
		FROM app_settings s
		LEFT JOIN users u ON u.id = s.updated_by_user_id
		WHERE s.id = 1
	`).Scan(
		&settings.Enabled, &whitelist, &settings.UpdatedAt,
		&updatedByID, &updatedByEmail, &updatedByName,
		&updatedByRole, &updatedByCreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AutoExecution{Enabled: false, Whitelist: []WhitelistRule{}, UpdatedAt: time.Now().UTC()}, nil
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
	if updatedByID.Valid {
		settings.UpdatedBy = &UserSummary{
			ID:          updatedByID.String,
			Email:       updatedByEmail.String,
			DisplayName: updatedByName.String,
			Role:        auth.Role(updatedByRole.String),
			CreatedAt:   updatedByCreatedAt.Time,
		}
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
	var updaterID any
	if settings.UpdatedBy != nil {
		updaterID = settings.UpdatedBy.ID
	}
	_, err = p.db.ExecContext(ctx, `
		INSERT INTO app_settings (id, auto_execute_enabled, whitelist, updated_at, updated_by_user_id)
		VALUES (1, $1, $2, now(), $3)
		ON CONFLICT (id) DO UPDATE
		SET auto_execute_enabled = EXCLUDED.auto_execute_enabled,
		    whitelist = EXCLUDED.whitelist,
		    updated_at = now(),
		    updated_by_user_id = EXCLUDED.updated_by_user_id
	`, settings.Enabled, whitelist, updaterID)
	if err != nil {
		return AutoExecution{}, fmt.Errorf("save auto execution settings: %w", err)
	}
	return settings, nil
}
