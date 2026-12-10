package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"k8s-platform/internal/store"
)

func TestRedisCollectorRealConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	t.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		t.Fatalf("generate runtime password: %v", err)
	}
	password := hex.EncodeToString(random)
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "redis:7-alpine",
			ExposedPorts: []string{"6379/tcp"},
			Cmd:          []string{"redis-server", "--requirepass", password},
			WaitingFor:   wait.ForLog("* Ready to accept connections"),
		},
		Started: true,
	})
	if err != nil {
		t.Skipf("testcontainers Redis unavailable: %v", err)
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = container.Terminate(shutdownCtx)
	})
	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("container host: %v", err)
	}
	port, err := container.MappedPort(ctx, "6379/tcp")
	if err != nil {
		t.Fatalf("container port: %v", err)
	}
	target := store.Target{Type: "redis", Address: host, Port: port.Int()}
	collector := NewRedisCollector()
	checks, details, err := collector.Collect(ctx, target, Credentials{"redis-password": password})
	if err != nil {
		t.Fatalf("real Redis collect: %v", err)
	}
	if len(checks) == 0 || details["maxmemory_policy"] == nil {
		t.Fatalf("real Redis collect incomplete: checks=%+v details=%+v", checks, details)
	}
	if strings.TrimSpace(host) == "" {
		t.Fatal("empty container host")
	}
}
