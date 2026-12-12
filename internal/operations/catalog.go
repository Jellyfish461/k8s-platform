package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"k8s-platform/internal/incidents"
)

type ToolResult struct {
	Content           []map[string]any `json:"content"`
	StructuredContent any              `json:"structuredContent,omitempty"`
	IsError           bool             `json:"isError"`
}

type ToolHandler func(ctx context.Context, runtime any, arguments json.RawMessage, operationID string) (ToolResult, string, error)

type ExecutionOutcome struct {
	Summary string
	Detail  map[string]any
}

type ToolExecutor func(ctx context.Context, runtime any, kubeconfig string, params json.RawMessage) (ExecutionOutcome, error)

type Parameter struct {
	Name        string
	Type        string
	Description string
	Required    bool
	Enum        []string
	Examples    []string
	Format      string
	Default     any
	Minimum     *int
	Maximum     *int
	MinLength   *int
	MinItems    *int
	Items       *Parameter
}

type ToolDefinition struct {
	Name        string
	Description string
	Parameters  []Parameter
	Write       bool
	OpenWorld   bool
	Handler     ToolHandler
	Executor    ToolExecutor
}

func intPointer(value int) *int {
	return &value
}

func (definition ToolDefinition) LookupParameter(name string) (Parameter, bool) {
	for _, parameter := range definition.Parameters {
		if parameter.Name == name {
			return parameter, true
		}
	}
	return Parameter{}, false
}

func (definition ToolDefinition) InputSchema() map[string]any {
	required := make([]string, 0)
	properties := make(map[string]any)
	for _, parameter := range definition.Parameters {
		if parameter.Required {
			required = append(required, parameter.Name)
		}
		properties[parameter.Name] = parameter.schema()
	}
	sort.Strings(required)
	schema := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func (parameter Parameter) schema() map[string]any {
	schema := map[string]any{"type": parameter.Type}
	if parameter.Description != "" {
		schema["description"] = parameter.Description
	}
	if len(parameter.Enum) > 0 {
		schema["enum"] = parameter.Enum
	}
	if len(parameter.Examples) > 0 {
		schema["examples"] = parameter.Examples
	}
	if parameter.Format != "" {
		schema["format"] = parameter.Format
	}
	if parameter.Default != nil {
		schema["default"] = parameter.Default
	}
	if parameter.Minimum != nil {
		schema["minimum"] = *parameter.Minimum
	}
	if parameter.Maximum != nil {
		schema["maximum"] = *parameter.Maximum
	}
	if parameter.MinLength != nil {
		schema["minLength"] = *parameter.MinLength
	}
	if parameter.MinItems != nil {
		schema["minItems"] = *parameter.MinItems
	}
	if parameter.Items != nil {
		schema["items"] = parameter.Items.schema()
	}
	return schema
}

func (definition ToolDefinition) Annotations() map[string]any {
	return map[string]any{
		"readOnlyHint":    !definition.Write,
		"destructiveHint": definition.Write,
		"idempotentHint":  !definition.Write,
		"openWorldHint":   definition.OpenWorld,
	}
}

func (definition ToolDefinition) Descriptor() map[string]any {
	return map[string]any{
		"name":        definition.Name,
		"description": definition.Description,
		"inputSchema": definition.InputSchema(),
		"annotations": definition.Annotations(),
	}
}

func (definition ToolDefinition) Decode(arguments json.RawMessage) error {
	var value map[string]any
	if len(arguments) == 0 || string(arguments) == "null" {
		value = map[string]any{}
	} else if err := json.Unmarshal(arguments, &value); err != nil {
		return fmt.Errorf("参数格式不正确")
	}
	if value == nil {
		value = map[string]any{}
	}
	for name := range value {
		if _, ok := definition.LookupParameter(name); !ok {
			return fmt.Errorf("未知参数 %s", name)
		}
	}
	for _, parameter := range definition.Parameters {
		raw, present := value[parameter.Name]
		if !present || raw == nil {
			if parameter.Required {
				return fmt.Errorf("%s 必填", parameter.Name)
			}
			continue
		}
		if err := validateParameter(parameter, raw); err != nil {
			return err
		}
	}
	return nil
}

func validateParameter(parameter Parameter, raw any) error {
	if err := validateJSONType(parameter.Type, raw); err != nil {
		return fmt.Errorf("%s 必须是 %s", parameter.Name, parameter.Type)
	}
	switch parameter.Type {
	case "string":
		value := raw.(string)
		if parameter.MinLength != nil && len([]rune(value)) < *parameter.MinLength {
			return fmt.Errorf("%s 长度不足", parameter.Name)
		}
		if len(parameter.Enum) > 0 && !containsString(parameter.Enum, value) {
			return fmt.Errorf("%s 取值不合法", parameter.Name)
		}
	case "integer":
		value := raw.(float64)
		if value != float64(int(value)) {
			return fmt.Errorf("%s 必须是整数", parameter.Name)
		}
		if parameter.Minimum != nil && value < float64(*parameter.Minimum) {
			return fmt.Errorf("%s 小于最小值", parameter.Name)
		}
		if parameter.Maximum != nil && value > float64(*parameter.Maximum) {
			return fmt.Errorf("%s 大于最大值", parameter.Name)
		}
	case "number":
		value := raw.(float64)
		if parameter.Minimum != nil && value < float64(*parameter.Minimum) {
			return fmt.Errorf("%s 小于最小值", parameter.Name)
		}
		if parameter.Maximum != nil && value > float64(*parameter.Maximum) {
			return fmt.Errorf("%s 大于最大值", parameter.Name)
		}
	case "array":
		values := raw.([]any)
		if parameter.MinItems != nil && len(values) < *parameter.MinItems {
			return fmt.Errorf("%s 数量不足", parameter.Name)
		}
		if parameter.Items != nil {
			for _, item := range values {
				if err := validateParameter(*parameter.Items, item); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateJSONType(expected string, raw any) error {
	switch expected {
	case "string":
		_, ok := raw.(string)
		return typeError(ok)
	case "boolean":
		_, ok := raw.(bool)
		return typeError(ok)
	case "integer", "number":
		_, ok := raw.(float64)
		return typeError(ok)
	case "array":
		_, ok := raw.([]any)
		return typeError(ok)
	case "object":
		_, ok := raw.(map[string]any)
		return typeError(ok)
	default:
		return nil
	}
}

func typeError(ok bool) error {
	if ok {
		return nil
	}
	return fmt.Errorf("参数类型不正确")
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func incidentListStatusParameter() Parameter {
	return Parameter{
		Name: "status",
		Type: "array",
		Items: &Parameter{
			Type: "string",
			Enum: []string{incidents.StatusOpen, incidents.StatusDiagnosed, incidents.StatusClosed},
		},
	}
}

func incidentListSeverityParameter() Parameter {
	return Parameter{
		Name: "severity",
		Type: "array",
		Items: &Parameter{
			Type: "string",
			Enum: []string{"critical", "warning", "info"},
		},
	}
}

func pageParameters() []Parameter {
	return []Parameter{
		{Name: "page", Type: "integer", Minimum: intPointer(1), Default: 1},
		{Name: "page_size", Type: "integer", Minimum: intPointer(1), Maximum: intPointer(100), Default: 20},
	}
}

func timeParameter(name string) Parameter {
	return Parameter{Name: name, Type: "string", Format: "date-time"}
}

func writeAuditParameters() []Parameter {
	return []Parameter{
		{Name: "target_id", Type: "string"},
		{Name: "incident_id", Type: "string"},
		{Name: "diagnosis_id", Type: "string"},
		{Name: "remediation_index", Type: "integer", Minimum: intPointer(0)},
	}
}

var toolCatalog = []ToolDefinition{
	{
		Name:        "list_incidents",
		Description: "按时间、状态、严重级别、namespace 等条件分页查询平台故障。",
		Parameters: append([]Parameter{
			incidentListStatusParameter(),
			incidentListSeverityParameter(),
			{Name: "namespace", Type: "array", Items: &Parameter{Type: "string"}},
			timeParameter("from"),
			timeParameter("to"),
			{Name: "q", Type: "string"},
			{Name: "sort", Type: "string", Enum: []string{"opened_at_desc", "opened_at_asc", "severity_desc", "last_signal_at_desc"}},
		}, pageParameters()...),
	},
	{
		Name:        "get_incident",
		Description: "读取一个故障的详情，包含信号、诊断、时间线与相关操作。",
		Parameters:  []Parameter{{Name: "incident_id", Type: "string", Required: true}},
	},
	{
		Name:        "get_events",
		Description: "查询已收敛的 Kubernetes Warning 事件信号，可按 namespace、Pod 和时间范围过滤。",
		Parameters: []Parameter{
			{Name: "namespace", Type: "string"},
			{Name: "pod", Type: "string"},
			timeParameter("from"),
			timeParameter("to"),
			{Name: "limit", Type: "integer", Minimum: intPointer(1), Maximum: intPointer(500), Default: 100},
		},
	},
	{
		Name:        "query_metrics",
		Description: "执行只读 Prometheus range 查询。start/end 使用 RFC3339，step 使用 duration。",
		OpenWorld:   true,
		Parameters: []Parameter{
			{Name: "query", Type: "string", Required: true, Description: "PromQL 查询"},
			withRequired(timeParameter("start")),
			withRequired(timeParameter("end")),
			{Name: "step", Type: "string", Required: true, Examples: []string{"30s", "1m"}},
			{Name: "target_id", Type: "string", Description: "cluster 目标；仅一个 cluster 目标时可省略"},
		},
	},
	{
		Name:        "query_logs",
		Description: "执行只读 Loki range 查询，返回最多 500 条日志并支持 namespace/pod/container 约束。",
		OpenWorld:   true,
		Parameters: []Parameter{
			{Name: "query", Type: "string", Required: true, Description: "LogQL 流选择器或管道查询"},
			{Name: "namespace", Type: "string"},
			{Name: "pod", Type: "string"},
			{Name: "container", Type: "string"},
			withRequired(timeParameter("from")),
			withRequired(timeParameter("to")),
			{Name: "limit", Type: "integer", Minimum: intPointer(1), Maximum: intPointer(500), Default: 200},
			{Name: "target_id", Type: "string", Description: "cluster 目标；仅一个 cluster 目标时可省略"},
		},
	},
	{
		Name:        "get_target_status",
		Description: "读取 Redis、Kafka、MySQL 或 Nginx 目标的只读状态与采集摘要。",
		OpenWorld:   true,
		Parameters:  []Parameter{{Name: "target_id", Type: "string", Required: true}},
	},
	{
		Name:        "list_inspection_reports",
		Description: "按目标、状态和时间范围分页查询中间件巡检报告。",
		Parameters: append([]Parameter{
			{Name: "target_id", Type: "string"},
			{Name: "status", Type: "array", Items: &Parameter{Type: "string", Enum: []string{"ok", "warn", "crit"}}},
			timeParameter("from"),
			timeParameter("to"),
		}, pageParameters()...),
	},
	{
		Name:        "search_knowledge",
		Description: "按关键词与语义混合检索已发布的 SOP 和案例。",
		Parameters: []Parameter{
			{Name: "q", Type: "string", Required: true, MinLength: intPointer(1)},
			{Name: "type", Type: "string", Enum: []string{"", "sop", "case"}},
			{Name: "tag", Type: "string"},
			{Name: "middleware_type", Type: "string", Enum: []string{"", "redis", "kafka", "mysql", "nginx"}},
			{Name: "incident_ref", Type: "string"},
			{Name: "page", Type: "integer", Minimum: intPointer(1), Default: 1},
			{Name: "page_size", Type: "integer", Minimum: intPointer(1), Maximum: intPointer(100), Default: 20},
		},
	},
	{
		Name:        "get_resource",
		Description: "读取 Kubernetes 资源的 API 对象（不含 Secret）。",
		OpenWorld:   true,
		Parameters: []Parameter{
			{Name: "namespace", Type: "string", Required: true, Description: "cluster-scoped 资源留空"},
			{Name: "kind", Type: "string", Required: true, Examples: []string{"Pod", "Deployment", "Service", "Node"}},
			{Name: "name", Type: "string", Required: true},
			{Name: "target_id", Type: "string", Description: "cluster 目标；仅一个 cluster 目标时可省略"},
			{Name: "incident_id", Type: "string", Description: "诊断时用于审计关联，可选"},
		},
	},
	{
		Name:        "describe_resource",
		Description: "读取 Kubernetes 资源对象，并附带相关 Pod 与 Warning 事件摘要。",
		OpenWorld:   true,
		Parameters: []Parameter{
			{Name: "namespace", Type: "string", Required: true, Description: "cluster-scoped 资源留空"},
			{Name: "kind", Type: "string", Required: true, Examples: []string{"Pod", "Deployment", "Service", "Node"}},
			{Name: "name", Type: "string", Required: true},
			{Name: "target_id", Type: "string", Description: "cluster 目标；仅一个 cluster 目标时可省略"},
			{Name: "incident_id", Type: "string", Description: "诊断时用于审计关联，可选"},
		},
	},
	{
		Name:        "get_operation",
		Description: "读取操作状态、结果摘要、发起者与审批信息。",
		Parameters:  []Parameter{{Name: "operation_id", Type: "string", Required: true}},
	},
	newWriteToolDefinition("scale_workload", "调整 Deployment 或 StatefulSet 副本数；调用创建待审批操作。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "kind", Type: "string", Enum: []string{"Deployment", "StatefulSet"}, Default: "Deployment"},
		{Name: "workload", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "replicas", Type: "integer", Required: true, Minimum: intPointer(0), Maximum: intPointer(1000)},
	}...)...),
	newWriteToolDefinition("restart_workload", "触发 Deployment、StatefulSet 或 DaemonSet 滚动重启；调用创建待审批操作。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "kind", Type: "string", Enum: []string{"Deployment", "StatefulSet", "DaemonSet"}, Default: "Deployment"},
		{Name: "workload", Type: "string", Required: true, MinLength: intPointer(1)},
	}...)...),
	newWriteToolDefinition("delete_pod", "删除指定 Pod；调用创建待审批操作。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "pod", Type: "string", Required: true, MinLength: intPointer(1)},
	}...)...),
	newWriteToolDefinition("rollback_workload", "回滚 Deployment 到历史 revision；revision 缺省时回滚到上一个版本。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "kind", Type: "string", Enum: []string{"Deployment"}, Default: "Deployment"},
		{Name: "workload", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "revision", Type: "integer", Minimum: intPointer(0)},
	}...)...),
	newWriteToolDefinition("exec_in_pod", "在指定 Pod 容器内执行命令；调用创建待审批操作。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "pod", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "container", Type: "string"},
		{Name: "command", Type: "array", Required: true, MinItems: intPointer(1), Items: &Parameter{Type: "string", MinLength: intPointer(1)}},
	}...)...),
}

func withRequired(parameter Parameter) Parameter {
	parameter.Required = true
	return parameter
}

func newWriteToolDefinition(name, description string, parameters ...Parameter) ToolDefinition {
	return ToolDefinition{Name: name, Description: description, Parameters: parameters, Write: true, OpenWorld: true}
}

func Catalog() []ToolDefinition {
	catalog := make([]ToolDefinition, len(toolCatalog))
	copy(catalog, toolCatalog)
	return catalog
}

func WriteToolNames() []string {
	names := make([]string, 0)
	for _, definition := range toolCatalog {
		if definition.Write {
			names = append(names, definition.Name)
		}
	}
	return names
}

func LookupTool(name string) (ToolDefinition, bool) {
	for _, definition := range toolCatalog {
		if definition.Name == name {
			return definition, true
		}
	}
	return ToolDefinition{}, false
}

func AttachToolHandler(name string, handler ToolHandler) {
	for index := range toolCatalog {
		if toolCatalog[index].Name == name {
			toolCatalog[index].Handler = handler
			return
		}
	}
}

func AttachToolExecutor(name string, executor ToolExecutor) {
	for index := range toolCatalog {
		if toolCatalog[index].Name == name {
			toolCatalog[index].Executor = executor
			return
		}
	}
}

func RemoveToolDefinition(name string) {
	for index, definition := range toolCatalog {
		if definition.Name == name {
			toolCatalog = append(toolCatalog[:index], toolCatalog[index+1:]...)
			return
		}
	}
}

func RegisterToolDefinition(definition ToolDefinition) {
	toolCatalog = append(toolCatalog, definition)
}

func IsWriteTool(tool string) bool {
	definition, ok := LookupTool(tool)
	return ok && definition.Write
}

func decodedArguments(arguments json.RawMessage) (map[string]any, error) {
	var raw map[string]any
	if len(arguments) == 0 || string(arguments) == "null" {
		raw = map[string]any{}
	} else if err := json.Unmarshal(arguments, &raw); err != nil {
		return nil, fmt.Errorf("参数必须是 JSON 对象")
	}
	if raw == nil {
		raw = map[string]any{}
	}
	return raw, nil
}

func applyDefaults(definition ToolDefinition, raw map[string]any) {
	for _, parameter := range definition.Parameters {
		if parameter.Default != nil {
			if _, exists := raw[parameter.Name]; !exists {
				raw[parameter.Name] = parameter.Default
			}
		}
	}
}

func normalizeDefinitionValues(definition ToolDefinition, raw map[string]any) {
	for _, parameter := range definition.Parameters {
		value, exists := raw[parameter.Name]
		if !exists || value == nil {
			delete(raw, parameter.Name)
			continue
		}
		switch parameter.Type {
		case "string":
			text, ok := value.(string)
			if !ok {
				continue
			}
			text = strings.TrimSpace(text)
			if text == "" {
				delete(raw, parameter.Name)
				continue
			}
			raw[parameter.Name] = text
		case "integer":
			number, ok := value.(float64)
			if !ok || number != float64(int64(number)) {
				continue
			}
			raw[parameter.Name] = int64(number)
		case "array":
			items, ok := value.([]any)
			if !ok {
				continue
			}
			normalized := make([]any, 0, len(items))
			for _, item := range items {
				if parameter.Items == nil || parameter.Items.Type != "string" {
					normalized = append(normalized, item)
					continue
				}
				text, ok := item.(string)
				if !ok || strings.TrimSpace(text) == "" {
					continue
				}
				normalized = append(normalized, strings.TrimSpace(text))
			}
			raw[parameter.Name] = normalized
		}
	}
}

func ToolRisk(tool string) string {
	if IsWriteTool(tool) {
		return RiskHigh
	}
	return RiskRead
}
