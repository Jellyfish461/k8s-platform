package store

import "time"

type EventFilter struct {
	Namespace string
	Pod       string
	TargetID  string
	From      *time.Time
	To        *time.Time
	Limit     int
}

type EventPage struct {
	Items []Signal `json:"items"`
	Total int      `json:"total"`
}
