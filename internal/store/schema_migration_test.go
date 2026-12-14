package store

import (
	"context"
	"errors"
	"testing"

	"k8s-platform/internal/testsupport"
)

func TestOpenVerifiedRejectsOutdatedSchema(t *testing.T) {
	dsn := testsupport.Postgres(t)

	_, err := OpenVerified(context.Background(), dsn)
	if !errors.Is(err, ErrSchemaOutOfDate) {
		t.Fatalf("OpenVerified error = %v, want ErrSchemaOutOfDate", err)
	}
}

func TestMigrateIsIdempotentAndMakesSchemaCurrent(t *testing.T) {
	dsn := testsupport.Postgres(t)
	ctx := context.Background()

	if err := Migrate(ctx, dsn); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	repository, err := OpenVerified(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenVerified after Migrate: %v", err)
	}
	_ = repository.Close()
}
