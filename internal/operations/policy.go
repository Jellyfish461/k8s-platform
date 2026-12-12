package operations

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

const (
	StatusPendingApproval = "pending_approval"
	StatusApproved        = "approved"
	StatusRejected        = "rejected"
	StatusExecuting       = "executing"
	StatusSucceeded       = "succeeded"
	StatusFailed          = "failed"

	GuardrailPassed    = "passed"
	GuardrailBlocked   = "blocked"
	GuardrailNotSet    = "not_checked"
	RiskRead           = "read"
	RiskWrite          = "write"
	RiskHigh           = "high_risk"
	TargetKubeSystem   = "kube-system"
	TargetMonitoring   = "monitoring"
	ProtectedReason    = "受保护命名空间禁止写入"
	InvalidParamsTitle = "参数无效"
)

var namespacePattern = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)

var transitions = map[string]map[string]bool{
	StatusPendingApproval: {StatusApproved: true, StatusRejected: true},
	StatusApproved:        {StatusExecuting: true},
	StatusExecuting:       {StatusSucceeded: true, StatusFailed: true},
}

type EntryKind string

const (
	EntryReadOnlyTool EntryKind = "read_only_tool"
	EntryApproval     EntryKind = "approval"
	EntryAutoApproval EntryKind = "auto_approval"
	EntryDiagnoseMode EntryKind = "diagnose_mode"
)

func InitialStatus(entry EntryKind, auto bool) (string, error) {
	switch entry {
	case EntryReadOnlyTool:
		return StatusExecuting, nil
	case EntryApproval:
		return StatusPendingApproval, nil
	case EntryAutoApproval:
		if !auto {
			return "", fmt.Errorf("auto entry requires a matching whitelist rule")
		}
		return StatusApproved, nil
	case EntryDiagnoseMode:
		return StatusFailed, nil
	default:
		return "", fmt.Errorf("unknown operation entry %q", entry)
	}
}

func IsInitialStatus(status string) bool {
	switch status {
	case StatusPendingApproval, StatusApproved, StatusExecuting, StatusFailed:
		return true
	default:
		return false
	}
}

func CanTransition(from, to string) bool {
	return transitions[from][to]
}

func IsHighRisk(tool string) bool {
	_, ok := writeTools[tool]
	return ok
}

func Risk(tool string) string {
	if IsHighRisk(tool) {
		return RiskHigh
	}
	return RiskRead
}

func IsProtectedNamespace(namespace string) bool {
	return namespace == TargetKubeSystem || namespace == TargetMonitoring
}

type WritePlan struct {
	Tool      string
	Params    json.RawMessage
	Namespace string
}

var writeTools = map[string]struct{}{
	"scale_workload":    {},
	"restart_workload":  {},
	"delete_pod":        {},
	"rollback_workload": {},
	"exec_in_pod":       {},
}

func IsWriteTool(tool string) bool {
	_, ok := writeTools[tool]
	return ok
}

func ParseWriteArguments(tool string, arguments json.RawMessage) (WritePlan, error) {
	if !IsWriteTool(tool) {
		return WritePlan{}, fmt.Errorf("%s 不是写入工具", tool)
	}
	var raw map[string]any
	if len(arguments) == 0 || string(arguments) == "null" {
		raw = map[string]any{}
	} else if err := json.Unmarshal(arguments, &raw); err != nil {
		return WritePlan{}, fmt.Errorf("%s: 参数必须是 JSON 对象", tool)
	}
	if raw == nil {
		raw = map[string]any{}
	}

	plan := WritePlan{Tool: tool}
	var err error
	switch tool {
	case "scale_workload":
		plan, err = parseScale(raw)
	case "restart_workload":
		plan, err = parseRestart(raw)
	case "delete_pod":
		plan, err = parseDeletePod(raw)
	case "rollback_workload":
		plan, err = parseRollback(raw)
	case "exec_in_pod":
		plan, err = parseExec(raw)
	default:
		err = fmt.Errorf("%s 不是写入工具", tool)
	}
	if err != nil {
		return WritePlan{}, fmt.Errorf("%s: %w", tool, err)
	}
	if !namespacePattern.MatchString(plan.Namespace) {
		return WritePlan{}, fmt.Errorf("%s: namespace 必须是合法 Kubernetes 名称", tool)
	}
	if IsProtectedNamespace(plan.Namespace) {
		return WritePlan{}, fmt.Errorf("%s: %s", tool, ProtectedReason)
	}
	if err := normalizeParams(&plan); err != nil {
		return WritePlan{}, fmt.Errorf("%s: %w", tool, err)
	}
	return plan, nil
}

func parseScale(raw map[string]any) (WritePlan, error) {
	namespace, _, err := namespaceWorkload(raw)
	if err != nil {
		return WritePlan{}, err
	}
	kind := stringField(raw, "kind", "Deployment")
	if kind != "Deployment" && kind != "StatefulSet" {
		return WritePlan{}, fmt.Errorf("kind 只能是 Deployment 或 StatefulSet")
	}
	replicas, ok := number[int32](raw["replicas"])
	if !ok || replicas < 0 || replicas > 1000 {
		return WritePlan{}, fmt.Errorf("replicas 必须是 0 到 1000 的整数")
	}
	raw["replicas"] = replicas
	raw["kind"] = kind
	return WritePlan{Params: mustJSON(raw), Namespace: namespace}, nil
}

func parseRestart(raw map[string]any) (WritePlan, error) {
	namespace, _, err := namespaceWorkload(raw)
	if err != nil {
		return WritePlan{}, err
	}
	kind := stringField(raw, "kind", "Deployment")
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet":
	default:
		return WritePlan{}, fmt.Errorf("kind 只能是 Deployment、StatefulSet 或 DaemonSet")
	}
	raw["kind"] = kind
	return WritePlan{Params: mustJSON(raw), Namespace: namespace}, nil
}

func parseDeletePod(raw map[string]any) (WritePlan, error) {
	namespace, err := requiredName(raw, "namespace")
	if err != nil {
		return WritePlan{}, err
	}
	pod, err := requiredName(raw, "pod")
	if err != nil {
		return WritePlan{}, err
	}
	raw["pod"] = pod
	return WritePlan{Params: mustJSON(raw), Namespace: namespace}, nil
}

func parseRollback(raw map[string]any) (WritePlan, error) {
	namespace, _, err := namespaceWorkload(raw)
	if err != nil {
		return WritePlan{}, err
	}
	kind := stringField(raw, "kind", "Deployment")
	if kind != "Deployment" {
		return WritePlan{}, fmt.Errorf("kind 只能是 Deployment")
	}
	if revision, ok := raw["revision"]; ok && revision != nil {
		value, valid := number[int64](revision)
		if !valid || value < 0 {
			return WritePlan{}, fmt.Errorf("revision 必须是非负整数")
		}
		raw["revision"] = value
	}
	raw["kind"] = kind
	return WritePlan{Params: mustJSON(raw), Namespace: namespace}, nil
}

func parseExec(raw map[string]any) (WritePlan, error) {
	namespace, err := requiredName(raw, "namespace")
	if err != nil {
		return WritePlan{}, err
	}
	pod, err := requiredName(raw, "pod")
	if err != nil {
		return WritePlan{}, err
	}
	commandValue, ok := raw["command"].([]any)
	if !ok || len(commandValue) == 0 {
		return WritePlan{}, fmt.Errorf("command 必须是非空字符串数组")
	}
	command := make([]string, 0, len(commandValue))
	for index, item := range commandValue {
		value, ok := item.(string)
		if !ok || strings.TrimSpace(value) == "" {
			return WritePlan{}, fmt.Errorf("command[%d] 必须是非空字符串", index)
		}
		command = append(command, value)
	}
	container := stringField(raw, "container", "")
	raw["pod"] = pod
	raw["container"] = container
	raw["command"] = command
	return WritePlan{Params: mustJSON(raw), Namespace: namespace}, nil
}

func normalizeParams(plan *WritePlan) error {
	var decoded map[string]any
	if err := json.Unmarshal(plan.Params, &decoded); err != nil {
		return err
	}
	normalized := map[string]any{}
	for key, value := range decoded {
		if value == nil {
			continue
		}
		normalized[key] = value
	}
	plan.Params = mustJSON(normalized)
	return nil
}

func namespaceWorkload(raw map[string]any) (string, string, error) {
	namespace, err := requiredName(raw, "namespace")
	if err != nil {
		return "", "", err
	}
	workload, err := requiredName(raw, "workload")
	if err != nil {
		return "", "", err
	}
	return namespace, workload, nil
}

func requiredName(raw map[string]any, key string) (string, error) {
	value := strings.TrimSpace(stringField(raw, key, ""))
	if value == "" {
		return "", fmt.Errorf("%s 必填", key)
	}
	raw[key] = value
	return value, nil
}

func stringField(raw map[string]any, key, fallback string) string {
	if value, ok := raw[key].(string); ok && strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	return fallback
}

func number[T int32 | int64](value any) (T, bool) {
	switch typed := value.(type) {
	case float64:
		if typed < 0 || typed != float64(int64(typed)) {
			return 0, false
		}
		return T(typed), true
	default:
		return 0, false
	}
}

func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}
