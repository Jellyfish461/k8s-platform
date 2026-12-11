package testsupport

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	postgresImage = "pgvector/pgvector:pg16"
	redisImage    = "redis:7-alpine"
)

var (
	postgresMutex     sync.Mutex
	postgresContainer testcontainers.Container
	postgresRefcount  int
	postgresDSN       string

	redisMutex     sync.Mutex
	redisContainer testcontainers.Container
	redisRefcount  int
	redisAddr      string
)

func Postgres(t *testing.T) string {
	t.Helper()
	dsn := postgresDatabase(t)
	t.Cleanup(func() { releasePostgres(t) })
	return dsn
}

func postgresDatabase(t *testing.T) string {
	t.Helper()
	baseDSN := postgresServer(t)
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse PostgreSQL test DSN: %v", err)
	}
	database := fmt.Sprintf("k8s_platform_test_%d_%d", time.Now().UnixNano(), os.Getpid())
	parsed.Path = "/" + database

	admin := *parsed
	admin.Path = "/postgres"
	adminDB, err := sql.Open("pgx", admin.String())
	if err != nil {
		t.Fatalf("open PostgreSQL admin connection: %v", err)
	}
	adminCtx, cancelAdmin := context.WithTimeout(context.Background(), 20*time.Second)
	err = adminDB.PingContext(adminCtx)
	cancelAdmin()
	if err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping PostgreSQL admin connection: %v", err)
	}
	createCtx, cancelCreate := context.WithTimeout(context.Background(), 20*time.Second)
	_, err = adminDB.ExecContext(createCtx, fmt.Sprintf(
		`CREATE DATABASE %q ENCODING 'UTF8' TEMPLATE template0`,
		database,
	))
	cancelCreate()
	_ = adminDB.Close()
	if err != nil {
		t.Fatalf("create isolated PostgreSQL database: %v", err)
	}

	t.Cleanup(func() {
		dropDB, dropErr := sql.Open("pgx", admin.String())
		if dropErr != nil {
			return
		}
		defer func() { _ = dropDB.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		deadline := time.Now().Add(15 * time.Second)
		for {
			if _, dropErr = dropDB.ExecContext(ctx, fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, database)); dropErr == nil {
				return
			}
			if time.Now().After(deadline) {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
	return parsed.String()
}

func postgresServer(t *testing.T) string {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("K8S_PLATFORM_TEST_DATABASE_URL")); dsn != "" {
		return dsn
	}
	postgresMutex.Lock()
	defer postgresMutex.Unlock()
	if postgresContainer != nil {
		postgresRefcount++
		return postgresDSN
	}
	_ = os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	container, startErr := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        postgresImage,
			ExposedPorts: []string{"5432/tcp"},
			Env: map[string]string{
				"POSTGRES_USER":     "postgres",
				"POSTGRES_PASSWORD": "postgres",
				"POSTGRES_DB":       "postgres",
			},
			WaitingFor: wait.ForListeningPort("5432/tcp"),
		},
		Started: true,
	})
	if startErr != nil {
		skipOrFatal(t, startErr, "PostgreSQL")
	}
	host, hostErr := container.Host(ctx)
	if hostErr != nil {
		skipOrFatal(t, hostErr, "PostgreSQL")
	}
	port, portErr := container.MappedPort(ctx, "5432/tcp")
	if portErr != nil {
		skipOrFatal(t, portErr, "PostgreSQL")
	}
	postgresContainer = container
	postgresDSN = "postgres://postgres:postgres@" + host + ":" + port.Port() + "/postgres?sslmode=disable"
	postgresRefcount = 1
	return postgresDSN
}

func releasePostgres(t *testing.T) {
	t.Helper()
	postgresMutex.Lock()
	defer postgresMutex.Unlock()
	postgresRefcount--
}

func Redis(t *testing.T) *redis.Client {
	t.Helper()
	connection := acquireRedis(t)
	t.Cleanup(func() { releaseRedis(t) })
	clientOptions, err := redis.ParseURL(connection)
	if err != nil {
		t.Fatalf("parse Redis test connection: %v", err)
	}
	client := redis.NewClient(clientOptions)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if pingErr := client.Ping(ctx).Err(); pingErr != nil {
		_ = client.Close()
		t.Fatalf("connect test Redis: %v", pingErr)
	}
	if flushErr := client.FlushDB(ctx).Err(); flushErr != nil {
		_ = client.Close()
		t.Fatalf("flush test Redis database: %v", flushErr)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.FlushDB(ctx).Err()
		_ = client.Close()
	})
	return client
}

func acquireRedis(t *testing.T) string {
	t.Helper()
	if redisURL := strings.TrimSpace(os.Getenv("K8S_PLATFORM_TEST_REDIS_URL")); redisURL != "" {
		return redisURL
	}
	redisMutex.Lock()
	defer redisMutex.Unlock()
	if redisContainer != nil {
		redisRefcount++
		return redisAddr
	}
	_ = os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	password := make([]byte, 24)
	if _, passwordErr := rand.Read(password); passwordErr != nil {
		skipOrFatal(t, passwordErr, "Redis")
	}
	passwordText := hex.EncodeToString(password)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	container, startErr := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        redisImage,
			ExposedPorts: []string{"6379/tcp"},
			Cmd:          []string{"redis-server", "--appendonly", "no", "--requirepass", passwordText},
			WaitingFor:   wait.ForListeningPort("6379/tcp"),
		},
		Started: true,
	})
	if startErr != nil {
		skipOrFatal(t, startErr, "Redis")
	}
	host, hostErr := container.Host(ctx)
	if hostErr != nil {
		skipOrFatal(t, hostErr, "Redis")
	}
	port, portErr := container.MappedPort(ctx, "6379/tcp")
	if portErr != nil {
		skipOrFatal(t, portErr, "Redis")
	}
	redisContainer = container
	redisAddr = "redis://:" + passwordText + "@" + host + ":" + port.Port()
	redisRefcount = 1
	return redisAddr
}

func releaseRedis(t *testing.T) {
	t.Helper()
	redisMutex.Lock()
	defer redisMutex.Unlock()
	redisRefcount--
}

func Main(m *testing.M) int {
	code := m.Run()
	postgresMutex.Lock()
	if postgresContainer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_ = postgresContainer.Terminate(ctx)
		cancel()
		postgresContainer = nil
		postgresDSN = ""
	}
	postgresRefcount = 0
	postgresMutex.Unlock()

	redisMutex.Lock()
	if redisContainer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_ = redisContainer.Terminate(ctx)
		cancel()
		redisContainer = nil
		redisAddr = ""
	}
	redisRefcount = 0
	redisMutex.Unlock()
	return code
}

func skipOrFatal(t *testing.T, err error, service string) {
	t.Helper()
	message := strings.ToLower(err.Error())
	if os.Getenv("CI") == "" && isLocalDockerUnavailable(message) {
		t.Skipf("local Docker unavailable; %s fixture skipped: %v", service, err)
	}
	t.Fatalf("%s fixture unavailable: %v", service, err)
}

func isLocalDockerUnavailable(message string) bool {
	markers := []string{
		"cannot connect to the docker daemon",
		"is the docker daemon running",
		"no such file or directory",
		"connection refused",
		"docker daemon unreachable",
	}
	for _, marker := range markers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
