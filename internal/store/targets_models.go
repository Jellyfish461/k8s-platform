package store

import "time"

type TargetSecretRef struct {
	Namespace   string   `json:"namespace,omitempty"`
	Name        string   `json:"name"`
	Keys        []string `json:"keys"`
	Description string   `json:"description,omitempty"`
}

type ClusterProfile struct {
	Purpose         string           `json:"purpose,omitempty"`
	Environment     string           `json:"environment,omitempty"`
	Owner           string           `json:"owner,omitempty"`
	OnCall          string           `json:"oncall,omitempty"`
	KeyWorkloads    []string         `json:"key_workloads,omitempty"`
	Dependencies    []string         `json:"dependencies,omitempty"`
	DependencyEdges []DependencyEdge `json:"dependency_edges,omitempty"`
	KnownQuirks     []string         `json:"known_quirks,omitempty"`
	MaintenancePlan string           `json:"maintenance_plan,omitempty"`
}

// DependencyEdge declares that a workload depends on a middleware target or
// another workload. The first version drives suppression, not incident grouping.
type DependencyEdge struct {
	Namespace         string `json:"namespace,omitempty"`
	Workload          string `json:"workload"`
	UpstreamKind      string `json:"upstream_kind"`
	Upstream          string `json:"upstream"`
	UpstreamNamespace string `json:"upstream_namespace,omitempty"`
	Reason            string `json:"reason,omitempty"`
}

type Target struct {
	ID                     string            `json:"id"`
	Name                   string            `json:"name"`
	Kind                   string            `json:"kind"`
	Type                   string            `json:"type,omitempty"`
	Address                string            `json:"address,omitempty"`
	Port                   int               `json:"port,omitempty"`
	SecretRef              *TargetSecretRef  `json:"secret_ref,omitempty"`
	KubeconfigPath         string            `json:"kubeconfig_path,omitempty"`
	KubeContext            string            `json:"kube_context,omitempty"`
	ClusterID              string            `json:"cluster_id,omitempty"`
	PrometheusURL          string            `json:"prometheus_url,omitempty"`
	LokiURL                string            `json:"loki_url,omitempty"`
	Status                 string            `json:"status"`
	AlertIngressPath       string            `json:"alert_ingress_path,omitempty"`
	AlertIngressConfigured bool              `json:"alert_ingress_configured"`
	AlertTokenHash         string            `json:"-"`
	LastCheckedAt          *time.Time        `json:"last_checked_at,omitempty"`
	LastLatencyMS          int               `json:"-"`
	LastError              string            `json:"last_error,omitempty"`
	Labels                 map[string]string `json:"labels"`
	Profile                *ClusterProfile   `json:"profile,omitempty"`
	CreatedAt              time.Time         `json:"created_at"`
	UpdatedAt              time.Time         `json:"updated_at"`
}

type TargetInput struct {
	Name           string
	Kind           string
	Type           string
	Address        string
	Port           int
	SecretRef      *TargetSecretRef
	KubeconfigPath string
	KubeContext    string
	ClusterID      string
	PrometheusURL  string
	LokiURL        string
	Labels         map[string]string
	Profile        *ClusterProfile
}

type BootstrapClusterTarget struct {
	ID             string
	Name           string
	KubeconfigPath string
	KubeContext    string
	PrometheusURL  string
	LokiURL        string
}

type TargetFilter struct {
	Kind     string
	Type     string
	Status   string
	Page     int
	PageSize int
}

type TargetPage struct {
	Items    []Target `json:"items"`
	Total    int      `json:"total"`
	Page     int      `json:"page"`
	PageSize int      `json:"page_size"`
}

type TargetCheck struct {
	Key       string  `json:"key"`
	Label     string  `json:"label"`
	Status    string  `json:"status"`
	Value     float64 `json:"value,omitempty"`
	Unit      string  `json:"unit,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
	Message   string  `json:"message,omitempty"`
}

type TargetStatus struct {
	TargetID  string         `json:"target_id"`
	Status    string         `json:"status"`
	CheckedAt time.Time      `json:"checked_at"`
	LatencyMS int            `json:"latency_ms,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	Checks    []TargetCheck  `json:"checks"`
	Details   map[string]any `json:"details,omitempty"`
}

type TargetConnectionResult struct {
	TargetID  string    `json:"target_id"`
	OK        bool      `json:"ok"`
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
	LatencyMS int       `json:"latency_ms"`
	Message   string    `json:"message"`
}
