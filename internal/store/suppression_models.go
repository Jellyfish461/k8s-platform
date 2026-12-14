package store

import (
	"encoding/json"
	"time"
)

type SuppressionRuleRecord struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Enabled     bool            `json:"enabled"`
	Priority    int             `json:"priority"`
	Trigger     json.RawMessage `json:"trigger"`
	Target      json.RawMessage `json:"target"`
	Scope       string          `json:"scope"`
	Reason      string          `json:"reason"`
	SourceFile  string          `json:"source_file"`
	YAML        string          `json:"yaml"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type SignalSuppression struct {
	SignalID         string
	SuppressedBy     string
	Reason           string
	ExternalUpstream bool
}
