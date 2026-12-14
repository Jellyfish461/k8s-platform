package remediation

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"k8s-platform/internal/obs"
	"k8s-platform/internal/store"
)

const (
	StateEffective   = "effective"
	StateIneffective = "ineffective"
	StateUnknown     = "unknown"

	defaultPostconditionTimeout = 60 * time.Second
	defaultEvaluatePoll         = 2 * time.Second
)

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type SignalSource interface {
	GetIncident(ctx context.Context, id string) (store.IncidentDetail, error)
}

type MetricSource interface {
	QueryMetrics(ctx context.Context, targetID, query string, from, to time.Time, step time.Duration) (obs.MetricsResult, error)
}

type Check struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type Result struct {
	State      string  `json:"state"`
	Checks     []Check `json:"checks"`
	Suggestion string  `json:"suggestion,omitempty"`
}

type Input struct {
	Operation  store.Operation
	Definition Definition
	Incident   *store.IncidentDetail
	TargetID   string
	Signals    SignalSource
	Metrics    MetricSource
	Clock      Clock
	Poll       time.Duration
}

type systemClock struct{}

func (systemClock) Now() time.Time                                { return time.Now() }
func (systemClock) After(duration time.Duration) <-chan time.Time { return time.After(duration) }

func Evaluate(ctx context.Context, input Input) Result {
	definition := Expand(input.Definition, contextValues(input.Operation, input.Incident))
	clock := input.Clock
	if clock == nil {
		clock = systemClock{}
	}
	poll := input.Poll
	if poll <= 0 {
		poll = defaultEvaluatePoll
	}
	timeout := maxTimeout(definition.Postconditions)
	deadline := clock.Now().Add(timeout)
	for {
		result := evaluateOnce(ctx, definition, input)
		if result.State == StateEffective || permanentUnknown(result.Checks) {
			return result
		}
		if !clock.Now().Before(deadline) {
			return result
		}
		select {
		case <-ctx.Done():
			result.State = StateUnknown
			result.Checks = append(result.Checks, Check{Type: "evaluation", Status: StateUnknown, Detail: "后置条件检查被取消"})
			return result
		case <-clock.After(poll):
		}
	}
}

func contextValues(operation store.Operation, incident *store.IncidentDetail) map[string]string {
	values := map[string]string{
		"namespace": storeNamespace(operation),
		"workload":  storeWorkload(operation),
		"alertname": incidentAlertName(incident),
	}
	if incident != nil {
		values["incident_id"] = incident.Incident.ID
		values["target_id"] = incident.Incident.TargetID
	}
	return values
}

func evaluateOnce(ctx context.Context, definition Definition, input Input) Result {
	checks := make([]Check, 0, len(definition.Postconditions))
	for _, condition := range definition.Postconditions {
		checks = append(checks, evaluateCondition(ctx, condition, input))
	}
	state := StateEffective
	failed := false
	unknown := false
	for _, check := range checks {
		switch check.Status {
		case "failed":
			failed = true
		case StateUnknown:
			unknown = true
		}
	}
	if failed {
		state = StateIneffective
	} else if unknown {
		state = StateUnknown
	}
	result := Result{State: state, Checks: checks}
	if state == StateIneffective {
		result.Suggestion = "处置无效：先核对操作结果与故障时间线；若重启未恢复，尝试回滚最近一次变更，并参考诊断中的其他处置建议。"
	}
	return result
}

func evaluateCondition(ctx context.Context, condition Postcondition, input Input) Check {
	switch condition.Type {
	case TypeWorkloadRollout:
		return Check{Type: condition.Type, Status: "passed", Detail: "滚动更新已收敛"}
	case TypeAlertResolved:
		return evaluateAlert(ctx, condition, input)
	case TypeMetricThreshold:
		return evaluateMetric(ctx, condition, input)
	case TypeRestartRateZero:
		return evaluateRestartRate(ctx, condition, input)
	default:
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "不支持的后置条件类型"}
	}
}

func evaluateAlert(ctx context.Context, condition Postcondition, input Input) Check {
	if input.Incident == nil && input.Signals != nil && input.Operation.IncidentID != nil {
		detail, err := input.Signals.GetIncident(ctx, *input.Operation.IncidentID)
		if err == nil {
			input.Incident = &detail
		}
	}
	if input.Incident == nil {
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "故障数据不可得"}
	}
	matched := 0
	for _, signal := range input.Incident.Signals {
		if condition.AlertName != "" && !strings.EqualFold(signal.Name, condition.AlertName) {
			continue
		}
		matched++
		if signal.Status != "resolved" {
			return Check{
				Type: condition.Type, Status: "failed",
				Detail: fmt.Sprintf("告警 %s 仍处于 %s", signal.Name, signal.Status),
			}
		}
	}
	if matched == 0 {
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "故障中没有匹配的告警信号"}
	}
	return Check{Type: condition.Type, Status: "passed", Detail: "相关告警已恢复"}
}

func evaluateMetric(ctx context.Context, condition Postcondition, input Input) Check {
	if input.Metrics == nil || strings.TrimSpace(condition.Query) == "" {
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "指标数据不可得"}
	}
	now := time.Now()
	if input.Clock != nil {
		now = input.Clock.Now()
	}
	result, err := input.Metrics.QueryMetrics(ctx, input.TargetID, condition.Query, now.Add(-5*time.Minute), now, 30*time.Second)
	if err != nil {
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "指标查询失败：" + err.Error()}
	}
	value, ok := lastMetricValue(result)
	if !ok {
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "指标没有数据"}
	}
	if compareMetric(value, condition.Operator, condition.Threshold) {
		return Check{Type: condition.Type, Status: "passed", Detail: fmt.Sprintf("指标 %s 当前为 %g", condition.Query, value)}
	}
	return Check{Type: condition.Type, Status: "failed", Detail: fmt.Sprintf("指标 %s 当前为 %g，未满足 %s %g", condition.Query, value, condition.Operator, condition.Threshold)}
}

func evaluateRestartRate(ctx context.Context, condition Postcondition, input Input) Check {
	if input.Metrics == nil {
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "指标数据不可得"}
	}
	now := time.Now()
	if input.Clock != nil {
		now = input.Clock.Now()
	}
	query := fmt.Sprintf(
		`sum(increase(kube_pod_container_status_restarts_total{namespace=%q,pod=~%q}[5m]))`,
		condition.Namespace, condition.Workload+"-.*",
	)
	result, err := input.Metrics.QueryMetrics(ctx, input.TargetID, query, now.Add(-5*time.Minute), now, 30*time.Second)
	if err != nil {
		return Check{Type: condition.Type, Status: StateUnknown, Detail: "重启率查询失败：" + err.Error()}
	}
	value, ok := lastMetricValue(result)
	if !ok {
		return Check{Type: condition.Type, Status: "passed", Detail: "没有观察到重启"}
	}
	if value <= 0 {
		return Check{Type: condition.Type, Status: "passed", Detail: "工作负载重启率已归零"}
	}
	return Check{Type: condition.Type, Status: "failed", Detail: fmt.Sprintf("工作负载仍有重启，5 分钟内增加 %g 次", value)}
}

func lastMetricValue(result obs.MetricsResult) (float64, bool) {
	for index := len(result.Series) - 1; index >= 0; index-- {
		points := result.Series[index].Points
		if len(points) == 0 {
			continue
		}
		value := points[len(points)-1].Value
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		return value, true
	}
	return 0, false
}

func compareMetric(value float64, operator string, threshold float64) bool {
	switch operator {
	case "<":
		return value < threshold
	case "<=", "":
		return value <= threshold
	case ">":
		return value > threshold
	case ">=":
		return value >= threshold
	case "==":
		return value == threshold
	case "!=":
		return value != threshold
	default:
		return false
	}
}

func permanentUnknown(checks []Check) bool {
	if len(checks) == 0 {
		return true
	}
	for _, check := range checks {
		if check.Status != StateUnknown {
			return false
		}
		if check.Detail != "故障数据不可得" && check.Detail != "指标数据不可得" && check.Detail != "不支持的后置条件类型" {
			return false
		}
	}
	return true
}

func maxTimeout(conditions []Postcondition) time.Duration {
	timeout := time.Duration(0)
	for _, condition := range conditions {
		candidate := time.Duration(condition.TimeoutSeconds) * time.Second
		if candidate > timeout {
			timeout = candidate
		}
	}
	if timeout <= 0 {
		return defaultPostconditionTimeout
	}
	return timeout
}

func storeNamespace(operation store.Operation) string {
	var params map[string]any
	if err := json.Unmarshal(operation.Params, &params); err != nil {
		return ""
	}
	value, _ := params["namespace"].(string)
	return value
}

func storeWorkload(operation store.Operation) string {
	var params map[string]any
	if err := json.Unmarshal(operation.Params, &params); err != nil {
		return ""
	}
	value, _ := params["workload"].(string)
	return value
}

func incidentAlertName(incident *store.IncidentDetail) string {
	if incident == nil {
		return ""
	}
	for _, signal := range incident.Signals {
		if signal.Kind == "alert" && signal.Name != "" {
			return signal.Name
		}
	}
	return ""
}
