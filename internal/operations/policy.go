package operations

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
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
	GuardrailRejected  = "mode_rejected"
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

type GuardrailOutcome string

const (
	OutcomeGuardrailBlocked GuardrailOutcome = "guardrail_blocked"
	OutcomeInvalidParams    GuardrailOutcome = "invalid_params"
	OutcomeModeRejected     GuardrailOutcome = "mode_rejected"
	OutcomePassed           GuardrailOutcome = "passed"
)

type GuardrailDecision struct {
	Outcome GuardrailOutcome
	Status  string
	Reason  string
}

func (decision GuardrailDecision) Passed() bool {
	return decision.Outcome == OutcomePassed
}

type GuardrailError struct {
	Decision GuardrailDecision
	cause    error
}

func (err *GuardrailError) Error() string {
	if err == nil || err.cause == nil {
		return ""
	}
	return err.cause.Error()
}

func (err *GuardrailError) Unwrap() error {
	if err == nil {
		return nil
	}
	return err.cause
}

func ParseWriteArgumentsDetailed(tool string, arguments json.RawMessage) (WritePlan, GuardrailDecision, error) {
	if !IsWriteTool(tool) {
		cause := fmt.Errorf("%s 不是写入工具", tool)
		return WritePlan{}, invalidDecision(cause.Error()), cause
	}
	definition, found := LookupTool(tool)
	if !found || !definition.Write {
		cause := fmt.Errorf("%s 不是写入工具", tool)
		return WritePlan{}, invalidDecision(cause.Error()), cause
	}
	if err := definition.Decode(arguments); err != nil {
		cause := fmt.Errorf("%s: %w", tool, err)
		return WritePlan{}, invalidDecision(cause.Error()), cause
	}
	raw, err := decodedArguments(arguments)
	if err != nil {
		cause := fmt.Errorf("%s: %w", tool, err)
		return WritePlan{}, invalidDecision(cause.Error()), cause
	}
	applyDefaults(definition, raw)
	normalizeDefinitionValues(definition, raw)
	namespace, ok := raw["namespace"].(string)
	if !ok || strings.TrimSpace(namespace) == "" {
		cause := fmt.Errorf("%s: namespace 必填", tool)
		return WritePlan{}, invalidDecision(cause.Error()), cause
	}
	namespace = strings.TrimSpace(namespace)
	raw["namespace"] = namespace
	if !namespacePattern.MatchString(namespace) {
		cause := fmt.Errorf("%s: namespace 必须是合法 Kubernetes 名称", tool)
		return WritePlan{}, invalidDecision(cause.Error()), cause
	}
	params := mustJSON(raw)
	if tool == "exec_in_pod" {
		command, commandErr := execCommandFrom(raw)
		if commandErr != nil {
			cause := fmt.Errorf("%s: %w", tool, commandErr)
			return WritePlan{Tool: tool, Params: params, Namespace: namespace}, GuardrailDecision{
				Outcome: OutcomeGuardrailBlocked, Status: GuardrailBlocked, Reason: cause.Error(),
			}, nil
		}
		if err := ValidateExecCommand(command); err != nil {
			cause := fmt.Errorf("%s: %w", tool, err)
			return WritePlan{Tool: tool, Params: params, Namespace: namespace}, GuardrailDecision{
				Outcome: OutcomeGuardrailBlocked, Status: GuardrailBlocked, Reason: cause.Error(),
			}, nil
		}
	}
	if !IsProtectedNamespace(namespace) {
		return WritePlan{Tool: tool, Params: params, Namespace: namespace}, GuardrailDecision{
			Outcome: OutcomePassed, Status: GuardrailPassed,
		}, nil
	}
	reason := fmt.Sprintf("%s: %s", tool, ProtectedReason)
	return WritePlan{Tool: tool, Params: params, Namespace: namespace}, GuardrailDecision{
		Outcome: OutcomeGuardrailBlocked, Status: GuardrailBlocked, Reason: reason,
	}, nil
}

var readOnlyExecCommands = map[string]struct{}{
	"cat": {}, "head": {}, "tail": {}, "grep": {}, "egrep": {}, "fgrep": {},
	"ls": {}, "stat": {}, "file": {}, "readlink": {}, "wc": {}, "sort": {},
	"uniq": {}, "cut": {}, "tr": {}, "ps": {}, "top": {}, "env": {},
	"printenv": {}, "id": {}, "whoami": {}, "hostname": {}, "uname": {},
	"uptime": {}, "date": {}, "df": {}, "du": {}, "free": {}, "vmstat": {},
	"iostat": {}, "netstat": {}, "ss": {}, "dig": {}, "nslookup": {},
	"getent": {}, "journalctl": {}, "dmesg": {}, "nproc": {}, "lscpu": {},
	"lsblk": {}, "find": {}, "nginx": {},
}

func execCommandFrom(raw map[string]any) ([]string, error) {
	values, ok := raw["command"].([]any)
	if !ok || len(values) == 0 {
		return nil, errors.New("command 必填")
	}
	command := make([]string, 0, len(values))
	for _, value := range values {
		text, ok := value.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, errors.New("command 必须是非空字符串数组")
		}
		command = append(command, text)
	}
	return command, nil
}

// ValidateExecCommand is intentionally hard-coded. ADR-0004 keeps command
// boundaries in code, not in administrator-editable configuration.
func ValidateExecCommand(command []string) error {
	if len(command) == 0 {
		return errors.New("command 必填")
	}
	binary := path.Base(command[0])
	if _, ok := readOnlyExecCommands[binary]; !ok {
		return fmt.Errorf("命令 %s 不在只读白名单内", binary)
	}
	switch binary {
	case "find":
		for _, argument := range command[1:] {
			switch argument {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete":
				return fmt.Errorf("find 参数 %s 会修改文件系统，已拒绝", argument)
			}
			if strings.HasPrefix(argument, "-fprint") || argument == "-fls" {
				return fmt.Errorf("find 参数 %s 会写入文件系统，已拒绝", argument)
			}
		}
	case "sort":
		for _, argument := range command[1:] {
			if sortWritesOutput(argument) ||
				strings.HasPrefix(argument, "--output") ||
				strings.HasPrefix(argument, "--compress-program") {
				return fmt.Errorf("sort 参数 %s 会写入文件或执行程序，已拒绝", argument)
			}
		}
	case "date":
		for _, argument := range command[1:] {
			if argument == "-s" || strings.HasPrefix(argument, "--set") {
				return errors.New("date 不允许修改系统时间")
			}
		}
	case "hostname":
		if len(command) > 1 {
			return errors.New("hostname 只允许读取，不接受参数")
		}
	case "nginx":
		allowed := false
		for _, argument := range command[1:] {
			if argument == "-t" || argument == "-T" {
				allowed = true
			}
		}
		if !allowed {
			return errors.New("nginx 只允许 -t 或 -T 配置校验")
		}
	}
	return nil
}

func sortWritesOutput(argument string) bool {
	if argument == "--output" || strings.HasPrefix(argument, "--output=") {
		return true
	}
	return strings.HasPrefix(argument, "-") &&
		!strings.HasPrefix(argument, "--") &&
		strings.Contains(argument[1:], "o")
}

func ParseWriteArguments(tool string, arguments json.RawMessage) (WritePlan, error) {
	plan, decision, err := ParseWriteArgumentsDetailed(tool, arguments)
	if err != nil {
		return WritePlan{}, err
	}
	if !decision.Passed() {
		return WritePlan{}, &GuardrailError{Decision: decision, cause: errors.New(decision.Reason)}
	}
	return plan, nil
}

func invalidDecision(reason string) GuardrailDecision {
	return GuardrailDecision{Outcome: OutcomeInvalidParams, Status: GuardrailNotSet, Reason: reason}
}

func ModeRejection(tool string, mode string) GuardrailDecision {
	return GuardrailDecision{
		Outcome: OutcomeModeRejected,
		Status:  GuardrailRejected,
		Reason:  fmt.Sprintf("%s: %s 模式禁止调用写入工具", tool, mode),
	}
}

func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}
