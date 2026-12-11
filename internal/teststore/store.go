package teststore

import (
	"context"
	"testing"

	"k8s-platform/internal/store"
	"k8s-platform/internal/testsupport"
)

func Repository(t *testing.T) *store.Postgres {
	t.Helper()
	repository, err := store.Open(context.Background(), testsupport.Postgres(t))
	if err != nil {
		t.Fatalf("open test repository: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	return repository
}
