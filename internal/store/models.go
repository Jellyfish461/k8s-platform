package store

import (
	"encoding/json"
	"time"

	"k8s-platform/internal/auth"
)

type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	DisplayName  string    `json:"display_name"`
	Role         auth.Role `json:"role"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

type Operation struct {
	ID         string          `json:"id"`
	Tool       string          `json:"tool"`
	Params     json.RawMessage `json:"params"`
	Target     json.RawMessage `json:"target"`
	Initiator  string          `json:"initiator"`
	IncidentID *string         `json:"incident_id,omitempty"`
	Status     string          `json:"status"`
	Result     *string         `json:"result,omitempty"`
	Auto       bool            `json:"auto"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

type OperationFilter struct {
	Status string
	Limit  int
}

type Decision struct {
	OperationID  string
	ApproverID   string
	ApproverName string
	Approve      bool
	Reason       string
}

type WhitelistRule struct {
	Tool          string `json:"tool"`
	ParamsPattern string `json:"params_pattern"`
}

type AutoExecution struct {
	Enabled   bool            `json:"enabled"`
	Whitelist []WhitelistRule `json:"whitelist"`
}
