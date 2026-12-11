package store

import "time"

type InspectionCheck struct {
	ID        string         `json:"id"`
	ReportID  string         `json:"report_id,omitempty"`
	Key       string         `json:"key"`
	Name      string         `json:"name"`
	Status    string         `json:"status"`
	Summary   string         `json:"summary"`
	Detail    string         `json:"detail,omitempty"`
	Metric    string         `json:"metric,omitempty"`
	Observed  *float64       `json:"observed,omitempty"`
	Threshold *float64       `json:"threshold,omitempty"`
	Unit      string         `json:"unit,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type InspectionReport struct {
	ID                 string            `json:"id"`
	TargetID           string            `json:"target_id"`
	TargetName         string            `json:"target_name"`
	TargetType         string            `json:"target_type"`
	Status             string            `json:"status"`
	StartedAt          time.Time         `json:"started_at"`
	FinishedAt         time.Time         `json:"finished_at"`
	CheckCount         int               `json:"check_count"`
	FindingsCount      int               `json:"findings_count"`
	DurationMS         int               `json:"duration_ms"`
	Summary            string            `json:"summary,omitempty"`
	Notes              string            `json:"notes,omitempty"`
	RetentionExpiresAt time.Time         `json:"retention_expires_at"`
	Checks             []InspectionCheck `json:"checks"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
}

type InspectionReportDetail struct {
	InspectionReport
	Findings []Signal `json:"findings"`
}

type InspectionFinding struct {
	ID        string
	ReportID  string
	CheckID   string
	SignalID  string
	Severity  string
	Resolved  bool
	CreatedAt time.Time
}

type InspectionReportFilter struct {
	TargetID string
	Statuses []string
	From     *time.Time
	To       *time.Time
	Page     int
	PageSize int
}

type InspectionReportPage struct {
	Items    []InspectionReport `json:"items"`
	Total    int                `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
}

type InspectionThreshold struct {
	Warn float64
	Crit float64
}
