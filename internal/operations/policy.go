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

var writeIntentPattern = regexp.MustCompile(`回滚|处置|恢复|重启|删除|扩容|缩容|执行`)

func IsWriteIntent(prompt string) bool {
	return writeIntentPattern.MatchString(prompt)
}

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
	return IsWriteTool(tool)
}

func Risk(tool string) string {
	if IsWriteTool(tool) {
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

func ParseWriteArguments(tool string, arguments json.RawMessage) (WritePlan, error) {
	if !IsWriteTool(tool) {
		return WritePlan{}, fmt.Errorf("%s 不是写入工具", tool)
	}
	definition, found := LookupTool(tool)
	if !found || !definition.Write {
		return WritePlan{}, fmt.Errorf("%s 不是写入工具", tool)
	}
	if err := definition.Decode(arguments); err != nil {
		return WritePlan{}, fmt.Errorf("%s: %w", tool, err)
	}
	raw, err := decodedArguments(arguments)
	if err != nil {
		return WritePlan{}, fmt.Errorf("%s: %w", tool, err)
	}
	applyDefaults(definition, raw)
	normalizeDefinitionValues(definition, raw)
	namespace, ok := raw["namespace"].(string)
	if !ok || strings.TrimSpace(namespace) == "" {
		return WritePlan{}, fmt.Errorf("%s: namespace 必填", tool)
	}
	namespace = strings.TrimSpace(namespace)
	raw["namespace"] = namespace
	if !namespacePattern.MatchString(namespace) {
		return WritePlan{}, fmt.Errorf("%s: namespace 必须是合法 Kubernetes 名称", tool)
	}
	if IsProtectedNamespace(namespace) {
		return WritePlan{}, fmt.Errorf("%s: %s", tool, ProtectedReason)
	}
	params := mustJSON(raw)
	return WritePlan{Tool: tool, Params: params, Namespace: namespace}, nil
}

func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}
