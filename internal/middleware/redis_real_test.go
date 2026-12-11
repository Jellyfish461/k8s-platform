package middleware

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/testsupport"
)

func TestRedisCollectorRealConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client := testsupport.Redis(t)
	host, portText, found := strings.Cut(client.Options().Addr, ":")
	if !found {
		t.Fatalf("Redis address is missing a port: %q", client.Options().Addr)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse Redis port: %v", err)
	}
	target := store.Target{Type: "redis", Address: host, Port: port}
	credentials := Credentials{}
	if password := client.Options().Password; password != "" {
		credentials["redis-password"] = password
	}
	checks, details, err := NewRedisCollector().Collect(ctx, target, credentials)
	if err != nil {
		t.Fatalf("real Redis collect: %v", err)
	}
	if len(checks) == 0 || details["maxmemory_policy"] == nil {
		t.Fatalf("real Redis collect incomplete: checks=%+v details=%+v", checks, details)
	}
}
