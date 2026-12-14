package store

import "time"

type KnowledgeEntry struct {
	ID                   string                 `json:"id"`
	Type                 string                 `json:"type"`
	Title                string                 `json:"title"`
	Summary              string                 `json:"summary"`
	Body                 string                 `json:"body"`
	Tags                 []string               `json:"tags"`
	AlertNames           []string               `json:"alert_names"`
	RootCauseTags        []string               `json:"root_cause_tags"`
	MiddlewareType       string                 `json:"middleware_type,omitempty"`
	IncidentRef          string                 `json:"incident_ref,omitempty"`
	Scope                ScopeRef               `json:"scope"`
	Status               string                 `json:"status"`
	EmbeddingStatus      string                 `json:"embedding_status"`
	EmbeddingError       string                 `json:"embedding_error,omitempty"`
	ReferencedByRules    []string               `json:"referenced_by_rule_ids"`
	EffectiveRemediation []EffectiveRemediation `json:"effective_remediation"`
	Chunks               []KnowledgeChunk       `json:"chunks,omitempty"`
	ChunkID              string                 `json:"chunk_id,omitempty"`
	Heading              string                 `json:"heading,omitempty"`
	Snippet              string                 `json:"snippet,omitempty"`
	Highlights           []string               `json:"highlights,omitempty"`
	MatchChannels        []string               `json:"match_channels,omitempty"`
	Score                float64                `json:"score,omitempty"`
	CreatedBy            *UserSummary           `json:"created_by,omitempty"`
	CreatedAt            time.Time              `json:"created_at"`
	UpdatedAt            time.Time              `json:"updated_at"`
}

type KnowledgeInput struct {
	ID                   string
	Type                 string
	Title                string
	Summary              string
	Body                 string
	Tags                 []string
	AlertNames           []string
	RootCauseTags        []string
	MiddlewareType       string
	IncidentRef          string
	Scope                ScopeRef
	Status               string
	CreatedBy            string
	EffectiveRemediation []EffectiveRemediation
}

type KnowledgeChunk struct {
	ID              string     `json:"id"`
	EntryID         string     `json:"entry_id"`
	Ordinal         int        `json:"ordinal"`
	Heading         string     `json:"heading"`
	Content         string     `json:"content"`
	EmbeddingStatus string     `json:"embedding_status"`
	EmbeddingError  string     `json:"embedding_error,omitempty"`
	EmbeddingAt     *time.Time `json:"embedding_updated_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type KnowledgeChunkInput struct {
	Ordinal int
	Heading string
	Content string
}

type EffectiveRemediation struct {
	OperationID   string         `json:"operation_id"`
	Tool          string         `json:"tool"`
	Params        map[string]any `json:"params,omitempty"`
	Summary       string         `json:"summary,omitempty"`
	Effectiveness string         `json:"effectiveness"`
}

type KnowledgeFilter struct {
	Query               string
	Type                string
	Tag                 string
	MiddlewareType      string
	QueryMiddlewareType string
	AlertNames          []string
	Keywords            []string
	RootCauseTags       []string
	IncidentRef         string
	UserID              string
	Role                string
	Status              string
	Embedding           []float32
	TargetID            string
	Environment         string
	EnforceScope        bool
	Page                int
	PageSize            int
}

type KnowledgePage struct {
	Items    []KnowledgeEntry `json:"items"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"page_size"`
	Warning  string           `json:"warning,omitempty"`
}
