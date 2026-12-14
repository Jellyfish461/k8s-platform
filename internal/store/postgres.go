package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"k8s-platform/internal/auth"
	"k8s-platform/migrations"
)

var ErrSchemaOutOfDate = errors.New("database schema is not current")

type Postgres struct {
	db              *sql.DB
	operationEvents chan string
	listenerMu      sync.Mutex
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

func OpenVerified(ctx context.Context, dsn string) (*Postgres, error) {
	repository, err := open(ctx, dsn, false)
	if err != nil {
		return nil, err
	}
	if err := repository.VerifySchema(ctx); err != nil {
		_ = repository.Close()
		return nil, err
	}
	return repository, nil
}

func Migrate(ctx context.Context, dsn string) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = db.Close() }()

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return migrate(db)
}

func (p *Postgres) VerifySchema(ctx context.Context) error {
	current, err := goose.GetDBVersionContext(ctx, p.db)
	if err != nil {
		return fmt.Errorf("read database schema version: %w", err)
	}
	latest, err := LatestSchemaVersion()
	if err != nil {
		return err
	}
	if current != latest {
		return fmt.Errorf("%w: database=%d required=%d; run platform --migrate", ErrSchemaOutOfDate, current, latest)
	}
	return nil
}

func LatestSchemaVersion() (int64, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return 0, fmt.Errorf("read embedded migrations: %w", err)
	}
	versions := make([]int64, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			continue
		}
		version, parseErr := strconv.ParseInt(prefix, 10, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("parse migration version %q: %w", entry.Name(), parseErr)
		}
		versions = append(versions, version)
	}
	if len(versions) == 0 {
		return 0, errors.New("no embedded migrations found")
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })
	return versions[len(versions)-1], nil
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
	p.listenerMu.Lock()
	listenerConn := p.listenerConn
	p.listenerConn = nil
	p.listenerMu.Unlock()
	if p.listenerConn != nil {
		_ = listenerConn.Close()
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
	go p.receiveOperations(ctx, conn)
	return nil
}

func (p *Postgres) receiveOperations(ctx context.Context, conn *sql.Conn) {
	for ctx.Err() == nil {
		_ = conn.Raw(func(driverConn any) error {
			pgConn := driverConn.(*stdlib.Conn).Conn()
			for {
				notification, err := pgConn.WaitForNotification(ctx)
				if err != nil {
					return err
				}
				select {
				case p.operationEvents <- notification.Payload:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		})
		if ctx.Err() != nil {
			return
		}
		_ = conn.Close()
		reconnected, err := p.reconnectListener(ctx)
		if err != nil {
			return
		}
		conn = reconnected
	}
	_ = conn.Close()
}

func (p *Postgres) reconnectListener(ctx context.Context) (*sql.Conn, error) {
	for retry := 0; retry < 5; retry++ {
		conn, err := p.db.Conn(ctx)
		if err == nil {
			err = conn.Raw(func(driverConn any) error {
				pgConn := driverConn.(*stdlib.Conn).Conn()
				_, listenErr := pgConn.Exec(ctx, "LISTEN operations_updates")
				return listenErr
			})
			if err == nil {
				p.listenerMu.Lock()
				p.listenerConn = conn
				p.listenerMu.Unlock()
				return conn, nil
			}
			_ = conn.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(retry+1) * 100 * time.Millisecond):
		}
	}
	return nil, errors.New("listener reconnect failed")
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

func (p *Postgres) EnsureAdmin(ctx context.Context, email, displayName, passwordHash string) (User, error) {
	var user User
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO users (email, display_name, role, password_hash)
		VALUES (lower($1), $2, 'admin', $3)
		ON CONFLICT (email) DO NOTHING
		RETURNING id, email, display_name, role, password_hash, created_at
	`, email, displayName, passwordHash).Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.Role,
		&user.PasswordHash,
		&user.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return p.FindUserByEmail(ctx, email)
	}
	if err != nil {
		return User{}, fmt.Errorf("seed admin: %w", err)
	}
	return user, nil
}

func (p *Postgres) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return count, nil
}

func (p *Postgres) RegisterUser(
	ctx context.Context,
	input RegisterUserInput,
	allowRegistration bool,
	defaultRole auth.Role,
) (User, bool, error) {
	if !defaultRole.Valid() || defaultRole == auth.RoleAdmin {
		return User{}, false, fmt.Errorf("invalid registration role %q", defaultRole)
	}
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 20 * time.Millisecond)
		}
		user, firstUser, retryErr := p.registerUserOnce(ctx, input, allowRegistration, defaultRole)
		if retryErr == nil {
			return user, firstUser, nil
		}
		var pgErr *pgconn.PgError
		if errors.As(retryErr, &pgErr) && pgErr.Code == "40001" && attempt < 2 {
			continue
		}
		if errors.Is(retryErr, ErrRegistrationClosed) || errors.Is(retryErr, ErrEmailTaken) {
			return User{}, false, retryErr
		}
		return User{}, false, retryErr
	}
	return User{}, false, errors.New("registration serialization retries exhausted")
}

func (p *Postgres) registerUserOnce(
	ctx context.Context,
	input RegisterUserInput,
	allowRegistration bool,
	defaultRole auth.Role,
) (User, bool, error) {
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return User{}, false, fmt.Errorf("begin registration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(91337001)`); err != nil {
		return User{}, false, fmt.Errorf("lock registration: %w", err)
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return User{}, false, fmt.Errorf("count users: %w", err)
	}
	firstUser := count == 0
	if !firstUser && !allowRegistration {
		return User{}, false, ErrRegistrationClosed
	}
	role := defaultRole
	if firstUser {
		role = auth.RoleAdmin
	}

	var user User
	err = tx.QueryRowContext(ctx, `
		INSERT INTO users (email, display_name, role, password_hash)
		VALUES (lower($1), $2, $3, $4)
		RETURNING id, email, display_name, role, password_hash, created_at
	`, input.Email, input.DisplayName, role, input.PasswordHash).Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.Role,
		&user.PasswordHash,
		&user.CreatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return User{}, false, ErrEmailTaken
		}
		return User{}, false, fmt.Errorf("register user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return User{}, false, fmt.Errorf("commit registration: %w", err)
	}
	return user, firstUser, nil
}

func (p *Postgres) ListUsers(ctx context.Context, page, pageSize int) (UserPage, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&total); err != nil {
		return UserPage{}, fmt.Errorf("count users: %w", err)
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, email, display_name, role, password_hash, created_at
		FROM users
		ORDER BY created_at ASC, id ASC
		LIMIT $1 OFFSET $2
	`, pageSize, (page-1)*pageSize)
	if err != nil {
		return UserPage{}, fmt.Errorf("list users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]User, 0)
	for rows.Next() {
		var user User
		if err := rows.Scan(&user.ID, &user.Email, &user.DisplayName, &user.Role, &user.PasswordHash, &user.CreatedAt); err != nil {
			return UserPage{}, fmt.Errorf("scan user: %w", err)
		}
		items = append(items, user)
	}
	if err := rows.Err(); err != nil {
		return UserPage{}, fmt.Errorf("list users: %w", err)
	}
	return UserPage{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

func (p *Postgres) CreateUser(ctx context.Context, input RegisterUserInput, role auth.Role) (User, error) {
	if !role.Valid() {
		return User{}, fmt.Errorf("invalid role %q", role)
	}
	var user User
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO users (email, display_name, role, password_hash)
		VALUES (lower($1), $2, $3, $4)
		RETURNING id, email, display_name, role, password_hash, created_at
	`, input.Email, input.DisplayName, role, input.PasswordHash).Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.Role,
		&user.PasswordHash,
		&user.CreatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return User{}, ErrEmailTaken
		}
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return user, nil
}

func (p *Postgres) UpdateUserRole(ctx context.Context, id string, role auth.Role) (User, error) {
	if !role.Valid() {
		return User{}, fmt.Errorf("invalid role %q", role)
	}
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return User{}, fmt.Errorf("begin role update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var current auth.Role
	if err := tx.QueryRowContext(ctx, `SELECT role FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&current); errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	} else if err != nil {
		return User{}, fmt.Errorf("lock user: %w", err)
	}
	if current == auth.RoleAdmin && role != auth.RoleAdmin {
		var admins int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role = 'admin'`).Scan(&admins); err != nil {
			return User{}, fmt.Errorf("count administrators: %w", err)
		}
		if admins <= 1 {
			return User{}, ErrLastAdmin
		}
	}
	var user User
	if err := tx.QueryRowContext(ctx, `
		UPDATE users SET role = $2, updated_at = now()
		WHERE id = $1
		RETURNING id, email, display_name, role, password_hash, created_at
	`, id, role).Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.Role,
		&user.PasswordHash,
		&user.CreatedAt,
	); err != nil {
		return User{}, fmt.Errorf("update user role: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return User{}, fmt.Errorf("commit role update: %w", err)
	}
	return user, nil
}

func (p *Postgres) ResetUserPassword(ctx context.Context, id, passwordHash string) (User, error) {
	var user User
	err := p.db.QueryRowContext(ctx, `
		UPDATE users SET password_hash = $2, updated_at = now()
		WHERE id = $1
		RETURNING id, email, display_name, role, password_hash, created_at
	`, id, passwordHash).Scan(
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
		return User{}, fmt.Errorf("reset user password: %w", err)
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
