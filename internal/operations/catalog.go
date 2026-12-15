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

type ToolExecutor func(ctx context.Context, runtime any, kubeconfig, kubeContext string, params json.RawMessage) (ExecutionOutcome, error)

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
	hasLimitParameter := false
	for _, parameter := range definition.Parameters {
		if parameter.Required {
			required = append(required, parameter.Name)
		}
		properties[parameter.Name] = parameter.schema()
		if parameter.Name == "limit" {
			hasLimitParameter = true
		}
	}
	if !definition.Write {
		if !hasLimitParameter {
			properties["limit"] = map[string]any{
				"type":        "integer",
				"minimum":     1,
				"maximum":     100,
				"description": "列表默认返回条数；不传时使用工具默认值",
			}
		}
		properties["full"] = map[string]any{
			"type":        "boolean",
			"description": "true 时绕过默认条数与字节裁剪；仅在明确需要全量时使用",
		}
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
		if !definition.Write && name == "full" {
			continue
		}
		if !definition.Write && name == "limit" {
			if _, exists := definition.LookupParameter("limit"); !exists {
				continue
			}
		}
		if _, ok := definition.LookupParameter(name); !ok {
			return fmt.Errorf("未知参数 %s", name)
		}
	}
	if !definition.Write {
		if raw, present := value["full"]; present && raw != nil {
			if _, ok := raw.(bool); !ok {
				return fmt.Errorf("full 必须是 boolean")
			}
		}
		if raw, present := value["limit"]; present && raw != nil {
			if _, exists := definition.LookupParameter("limit"); !exists {
				number, ok := raw.(float64)
				if !ok || number < 1 || number > 100 {
					return fmt.Errorf("limit 必须是 1 到 100 的整数")
				}
			}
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
		Description: "用途：按时间、状态、严重级别、namespace 等条件分页查询平台故障。不用于：读取单个故障详情或原始信号。示例：{\"status\":[\"open\"],\"page\":1,\"page_size\":20}。",
		Parameters: append([]Parameter{
			incidentListStatusParameter(),
			incidentListSeverityParameter(),
			{Name: "namespace", Type: "array", Items: &Parameter{Type: "string"}},
			{Name: "target_id", Type: "string", Description: "cluster 目标；省略时使用会话作用域"},
			timeParameter("from"),
			timeParameter("to"),
			{Name: "q", Type: "string"},
			{Name: "sort", Type: "string", Enum: []string{"opened_at_desc", "opened_at_asc", "severity_desc", "last_signal_at_desc"}},
		}, pageParameters()...),
	},
	{
		Name:        "get_incident",
		Description: "用途：读取一个故障的详情，包含信号、诊断、时间线与相关操作。不用于：列出故障或查询已收敛事件。示例：{\"incident_id\":\"inc-123\"}。",
		Parameters:  []Parameter{{Name: "incident_id", Type: "string", Required: true}},
	},
	{
		Name:        "get_events",
		Description: "用途：查询已收敛的 Kubernetes Warning 事件信号。不用于：读取 Pod 日志或全部 Kubernetes Event。示例：{\"namespace\":\"business\",\"pod\":\"checkout-api-1\",\"limit\":100}。",
		Parameters: []Parameter{
			{Name: "namespace", Type: "string"},
			{Name: "pod", Type: "string"},
			{Name: "target_id", Type: "string", Description: "cluster 目标；省略时使用会话作用域"},
			timeParameter("from"),
			timeParameter("to"),
			{Name: "limit", Type: "integer", Minimum: intPointer(1), Maximum: intPointer(500), Default: 100},
		},
	},
	{
		Name:        "query_metrics",
		Description: "用途：执行只读 Prometheus range 查询。不用于：写指标或查询 Loki 日志。示例：{\"query\":\"rate(container_cpu_usage_seconds_total[5m])\",\"start\":\"2026-12-14T00:00:00Z\",\"end\":\"2026-12-14T00:10:00Z\",\"step\":\"30s\"}。",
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
		Description: "用途：执行只读 Loki range 查询，返回最多 500 条日志。不用于：查询指标或 Kubernetes Event。示例：{\"query\":\"{namespace=\\\"business\\\"}\",\"from\":\"2026-12-14T00:00:00Z\",\"to\":\"2026-12-14T00:10:00Z\",\"limit\":200}。",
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
			{Name: "pattern", Type: "string", Description: "按已归并的模式精确展开，缺省返回 Top 模式与样例"},
		},
	},
	{
		Name:        "list_metric_templates",
		Description: "用途：列出本环境可用的故障指标模板（key、名称、单位与说明）。不用于：查询实际指标数值。示例：{}。",
		Parameters:  []Parameter{},
	},
	{
		Name:        "get_target_status",
		Description: "用途：读取 Redis、Kafka、MySQL 或 Nginx 目标的只读状态与采集摘要。不用于：修改目标配置或执行中间件命令。示例：{\"target_id\":\"tgt-order-mysql\"}。",
		OpenWorld:   true,
		Parameters:  []Parameter{{Name: "target_id", Type: "string", Description: "cluster 目标；省略时使用会话作用域"}},
	},
	{
		Name:        "list_targets",
		Description: "用途：列出平台管理的 cluster 与 middleware 目标及其连接状态。不用于：读取凭据、修改目标或获取中间件详细指标。示例：{\"kind\":\"cluster\",\"status\":\"connected\",\"page\":1}。",
		Parameters: append([]Parameter{
			{Name: "kind", Type: "string", Enum: []string{"cluster", "middleware"}},
			{Name: "type", Type: "string", Enum: []string{"redis", "kafka", "mysql", "nginx"}},
			{Name: "status", Type: "string", Enum: []string{"connected", "degraded", "unreachable", "unknown"}},
		}, pageParameters()...),
	},
	{
		Name:        "list_remediation_definitions",
		Description: "用途：列出平台内置的处置定义（工具、参数与后置条件）。不用于：直接执行处置或代替审批。示例：{}。",
		Parameters:  []Parameter{},
	},
	{
		Name:        "get_target_profile",
		Description: "用途：读取当前作用域目标（或指定 cluster 目标）的结构化集群档案，包括用途、负责人、关键业务、依赖与已知怪癖。不用于：修改档案或读取凭据。示例：{\"target_id\":\"tgt-business\"}。",
		Parameters:  []Parameter{{Name: "target_id", Type: "string", Description: "cluster 目标；省略时使用会话作用域"}},
	},
	{
		Name:        "list_changes",
		Description: "用途：按集群目标、时间窗、变更类型与命名空间列出变更事件（工作负载、配置、HPA、节点与 Normal 事件线索）。不用于：读取信号、触发发布或修改资源。示例：{\"target_id\":\"tgt-business\",\"from\":\"2026-12-14T08:00:00Z\",\"to\":\"2026-12-14T09:00:00Z\",\"kind\":\"workload\",\"limit\":20}。",
		Parameters: []Parameter{
			{Name: "target_id", Type: "string", Description: "cluster 目标；省略时使用会话作用域"},
			{Name: "kind", Type: "string", Enum: []string{"workload", "config", "hpa", "node", "event"}},
			{Name: "namespace", Type: "string"},
			{Name: "workload", Type: "string"},
			timeParameter("from"),
			timeParameter("to"),
			{Name: "limit", Type: "integer", Minimum: intPointer(1), Maximum: intPointer(200), Default: 50},
		},
	},
	{
		Name:        "list_inspection_reports",
		Description: "用途：按目标、状态和时间范围分页查询巡检报告。不用于：触发巡检或读取单个检查项的原始日志。示例：{\"status\":[\"warn\",\"crit\"],\"page\":1}。",
		Parameters: append([]Parameter{
			{Name: "target_id", Type: "string"},
			{Name: "status", Type: "array", Items: &Parameter{Type: "string", Enum: []string{"ok", "warn", "crit"}}},
			timeParameter("from"),
			timeParameter("to"),
		}, pageParameters()...),
	},
	{
		Name:        "search_knowledge",
		Description: "用途：按结构化键、关键词与语义三路召回已发布 SOP 和案例，返回块级片段、高亮与父条目。可用 incident_id 自动从故障信号构造查询。不用于：读取未发布草稿或修改知识条目。示例：{\"incident_id\":\"inc-123\",\"q\":\"CrashLoopBackOff envFrom\",\"type\":\"sop\",\"page_size\":5}。",
		Parameters: []Parameter{
			{Name: "q", Type: "string", MinLength: intPointer(1)},
			{Name: "type", Type: "string", Enum: []string{"", "sop", "case"}},
			{Name: "tag", Type: "string"},
			{Name: "middleware_type", Type: "string", Enum: []string{"", "redis", "kafka", "mysql", "nginx"}},
			{Name: "incident_ref", Type: "string"},
			{Name: "incident_id", Type: "string", Description: "从故障信号构造结构化查询；可选"},
			{Name: "target_id", Type: "string", Description: "按集群目标收窄；缺省使用会话作用域"},
			{Name: "environment", Type: "string", Description: "按环境标签收窄；缺省从目标档案读取"},
			{Name: "page", Type: "integer", Minimum: intPointer(1), Default: 1},
			{Name: "page_size", Type: "integer", Minimum: intPointer(1), Maximum: intPointer(100), Default: 20},
		},
	},
	{
		Name:        "get_knowledge_entry",
		Description: "用途：按条目 ID 读取知识全文（含分块与嵌入状态）。不用于：检索、修改或删除知识条目。示例：{\"entry_id\":\"SOP-RedisMemory\"}。",
		Parameters:  []Parameter{{Name: "entry_id", Type: "string", Required: true, MinLength: intPointer(1)}},
	},
	{
		Name:        "list_resources",
		Description: "用途：按类型、命名空间、标签与状态列出 Kubernetes 资源，返回紧凑行（名称、就绪、状态、重启、节点、年龄）。支持 pods、deployments、statefulsets、daemonsets、services、configmaps、persistentvolumeclaims、persistentvolumes、nodes、namespaces、jobs、cronjobs、ingresses、networkpolicies 等，可用常见简写（如 pvc、deploy、svc）。不用于：读取完整对象或 Secret。示例：{\"kind\":\"pvc\",\"namespace\":\"business\"}。",
		OpenWorld:   true,
		Parameters: []Parameter{
			{Name: "kind", Type: "string", Required: true, Examples: []string{"pods", "deployments", "statefulsets", "services", "pvc", "nodes", "configmaps"}},
			{Name: "namespace", Type: "string", Description: "namespaced 资源必填；cluster-scoped 资源留空"},
			{Name: "label_selector", Type: "string", Description: "Kubernetes label selector，例如 app=checkout-api"},
			{Name: "status", Type: "string", Description: "按返回状态子串过滤，例如 CrashLoopBackOff 或 NotReady"},
			{Name: "target_id", Type: "string", Description: "cluster 目标；仅一个 cluster 目标时可省略"},
			{Name: "incident_id", Type: "string", Description: "诊断时用于审计关联，可选"},
		},
	},
	{
		Name:        "get_resource",
		Description: "用途：读取 Kubernetes 资源的 API 对象（不含 Secret）。不用于：列出一类资源或查看相关事件。示例：{\"namespace\":\"business\",\"kind\":\"Pod\",\"name\":\"checkout-api-1\"}。",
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
		Description: "用途：读取 Kubernetes 资源对象，并附带相关 Pod 与 Warning 事件摘要。不用于：修改资源或读取 Secret。示例：{\"namespace\":\"business\",\"kind\":\"Deployment\",\"name\":\"checkout-api\"}。",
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
		Description: "用途：读取操作状态、结果摘要、发起者与审批信息。不用于：批准、拒绝或重新执行操作。示例：{\"operation_id\":\"op-123\"}。",
		Parameters:  []Parameter{{Name: "operation_id", Type: "string", Required: true}},
	},
	newWriteToolDefinition("scale_workload", "用途：调整 Deployment 或 StatefulSet 副本数并创建待审批操作。不用于：绕过 HPA 或直接修改 Pod。示例：{\"target_id\":\"tgt-example\",\"namespace\":\"business\",\"kind\":\"Deployment\",\"workload\":\"checkout-api\",\"replicas\":2}。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "kind", Type: "string", Enum: []string{"Deployment", "StatefulSet"}, Default: "Deployment"},
		{Name: "workload", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "replicas", Type: "integer", Required: true, Minimum: intPointer(0), Maximum: intPointer(1000)},
	}...)...),
	newWriteToolDefinition("restart_workload", "用途：触发 Deployment、StatefulSet 或 DaemonSet 滚动重启并创建待审批操作。不用于：删除 Pod 或修改容器命令。示例：{\"target_id\":\"tgt-example\",\"namespace\":\"business\",\"kind\":\"Deployment\",\"workload\":\"checkout-api\"}。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "kind", Type: "string", Enum: []string{"Deployment", "StatefulSet", "DaemonSet"}, Default: "Deployment"},
		{Name: "workload", Type: "string", Required: true, MinLength: intPointer(1)},
	}...)...),
	newWriteToolDefinition("delete_pod", "用途：删除指定 Pod 并创建待审批操作，由控制器按工作负载策略重建。不用于：删除工作负载、批量清理或绕过 PDB。示例：{\"target_id\":\"tgt-example\",\"namespace\":\"business\",\"pod\":\"checkout-api-1\"}。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "pod", Type: "string", Required: true, MinLength: intPointer(1)},
	}...)...),
	newWriteToolDefinition("rollback_workload", "用途：把 Deployment 回滚到指定历史 revision 并创建待审批操作。不用于：修改镜像标签或回滚 StatefulSet。示例：{\"target_id\":\"tgt-example\",\"namespace\":\"business\",\"workload\":\"checkout-api\",\"revision\":3}。", append(writeAuditParameters(), []Parameter{
		{Name: "namespace", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "kind", Type: "string", Enum: []string{"Deployment"}, Default: "Deployment"},
		{Name: "workload", Type: "string", Required: true, MinLength: intPointer(1)},
		{Name: "revision", Type: "integer", Minimum: intPointer(0)},
	}...)...),
	newWriteToolDefinition("exec_in_pod", "用途：在指定 Pod 容器内执行诊断命令并创建待审批操作。不用于：交互式 Shell、写文件或修改系统状态；仅允许硬编码的只读诊断命令白名单，其余在创建操作前拒绝。示例：{\"target_id\":\"tgt-example\",\"namespace\":\"business\",\"pod\":\"checkout-api-1\",\"command\":[\"cat\",\"/proc/1/environ\"]}。", append(writeAuditParameters(), []Parameter{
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
