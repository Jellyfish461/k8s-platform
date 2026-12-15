package store

import (
	"errors"
)

var (
	ErrNotFound           = errors.New("store: not found")
	ErrConflict           = errors.New("store: conflict")
	ErrSelfApproval       = errors.New("store: initiator cannot approve own operation")
	ErrReasonNeeded       = errors.New("store: rejection reason is required")
	ErrEmailTaken         = errors.New("store: email already registered")
	ErrRegistrationClosed = errors.New("store: registration is closed")
	ErrLastAdmin          = errors.New("store: cannot remove the last administrator")
)
