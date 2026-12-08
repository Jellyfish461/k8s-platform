package store

import (
	"context"
	"errors"
)

var (
	ErrNotFound     = errors.New("store: not found")
	ErrConflict     = errors.New("store: conflict")
	ErrSelfApproval = errors.New("store: initiator cannot approve own operation")
	ErrReasonNeeded = errors.New("store: rejection reason is required")
)

type Repository interface {
	FindUserByEmail(ctx context.Context, email string) (User, error)
	FindUserByID(ctx context.Context, id string) (User, error)
	UpsertAdmin(ctx context.Context, email, displayName, passwordHash string) (User, error)

	ListOperations(ctx context.Context, filter OperationFilter) ([]Operation, error)
	GetOperation(ctx context.Context, id string) (Operation, error)
	DecideOperation(ctx context.Context, decision Decision) (Operation, error)

	GetAutoExecution(ctx context.Context) (AutoExecution, error)
	SaveAutoExecution(ctx context.Context, settings AutoExecution) (AutoExecution, error)
}
