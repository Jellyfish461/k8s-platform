package remediation

import "strings"

const (
	TypeWorkloadRollout = "workload_rollout"
	TypeAlertResolved   = "alert_resolved"
	TypeMetricThreshold = "metric_threshold"
	TypeRestartRateZero = "restart_rate_zero"
	RestartAndVerifyID  = "restart-and-verify"
)

type Postcondition struct {
	Type           string  `json:"type"`
	AlertName      string  `json:"alert_name,omitempty"`
	Query          string  `json:"query,omitempty"`
	Operator       string  `json:"operator,omitempty"`
	Threshold      float64 `json:"threshold,omitempty"`
	Namespace      string  `json:"namespace,omitempty"`
	Workload       string  `json:"workload,omitempty"`
	TimeoutSeconds int     `json:"timeout_seconds,omitempty"`
}

type Definition struct {
	ID             string          `json:"id"`
	Title          string          `json:"title"`
	Description    string          `json:"description"`
	Tool           string          `json:"tool"`
	Params         map[string]any  `json:"params,omitempty"`
	Postconditions []Postcondition `json:"postconditions"`
}

var catalog = []Definition{
	{
		ID:          RestartAndVerifyID,
		Title:       "重启并验证",
		Description: "滚动重启工作负载，等待副本收敛，再确认相关告警恢复且重启率归零。",
		Tool:        "restart_workload",
		Postconditions: []Postcondition{
			{
				Type: TypeAlertResolved, AlertName: "{alertname}", TimeoutSeconds: 60,
			},
			{
				Type: TypeRestartRateZero, Namespace: "{namespace}", Workload: "{workload}", TimeoutSeconds: 60,
			},
		},
	},
}

func Catalog() []Definition {
	result := make([]Definition, len(catalog))
	copy(result, catalog)
	return result
}

func Lookup(id string) (Definition, bool) {
	id = strings.TrimSpace(id)
	for _, definition := range catalog {
		if definition.ID == id {
			return definition, true
		}
	}
	return Definition{}, false
}

func Expand(definition Definition, values map[string]string) Definition {
	expanded := definition
	expanded.Postconditions = make([]Postcondition, len(definition.Postconditions))
	for index, condition := range definition.Postconditions {
		condition.AlertName = expandPlaceholders(condition.AlertName, values)
		condition.Query = expandPlaceholders(condition.Query, values)
		condition.Namespace = expandPlaceholders(condition.Namespace, values)
		condition.Workload = expandPlaceholders(condition.Workload, values)
		expanded.Postconditions[index] = condition
	}
	return expanded
}

func expandPlaceholders(value string, values map[string]string) string {
	for key, replacement := range values {
		value = strings.ReplaceAll(value, "{"+key+"}", replacement)
	}
	return value
}
