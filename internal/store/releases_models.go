package store

import "time"

type ReleaseRecord struct {
	ID               string     `json:"id"`
	Kind             string     `json:"kind"`
	Version          string     `json:"version"`
	ImageSHA         string     `json:"image_sha"`
	Operator         string     `json:"operator"`
	Status           string     `json:"status"`
	PreviousVersion  string     `json:"previous_version,omitempty"`
	PreviousImageSHA string     `json:"previous_image_sha,omitempty"`
	Detail           string     `json:"detail,omitempty"`
	StartedAt        time.Time  `json:"started_at"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type ReleaseRecordInput struct {
	Kind             string
	Version          string
	ImageSHA         string
	Operator         string
	PreviousVersion  string
	PreviousImageSHA string
}

type ReleaseRecordFilter struct {
	Kind     string
	Page     int
	PageSize int
}

type ReleaseRecordPage struct {
	Items    []ReleaseRecord `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
}
