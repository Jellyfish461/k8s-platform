package store

import "time"

// ChangeEvent is a compact record of a cluster change. It is incident context,
// not a signal: it never enters dedup, suppression or grouping.
type ChangeEvent struct {
	ID         string            `json:"id"`
	TargetID   string            `json:"target_id"`
	Kind       string            `json:"kind"`
	ObjectKind string            `json:"object_kind"`
	Namespace  string            `json:"namespace,omitempty"`
	Name       string            `json:"name"`
	ChangeType string            `json:"change_type"`
	Summary    string            `json:"summary"`
	Actor      string            `json:"actor,omitempty"`
	OccurredAt time.Time         `json:"occurred_at"`
	Labels     map[string]string `json:"labels,omitempty"`
	RawRef     string            `json:"raw_ref,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
}

type ChangeInput struct {
	ID         string
	TargetID   string
	Kind       string
	ObjectKind string
	Namespace  string
	Name       string
	ChangeType string
	Summary    string
	Actor      string
	OccurredAt time.Time
	Labels     map[string]string
	RawRef     string
}

type ChangeFilter struct {
	TargetID  string
	Kind      string
	Namespace string
	Workload  string
	From      time.Time
	To        time.Time
	Limit     int
}

type ChangePage struct {
	Items []ChangeEvent `json:"items"`
	Total int           `json:"total"`
}
