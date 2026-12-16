package api

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/store"
)

type contractSchema struct {
	Ref                  string                    `yaml:"$ref"`
	Type                 string                    `yaml:"type"`
	Enum                 []any                     `yaml:"enum"`
	Required             []string                  `yaml:"required"`
	Properties           map[string]contractSchema `yaml:"properties"`
	Items                *contractSchema           `yaml:"items"`
	AdditionalProperties *contractAdditional       `yaml:"additionalProperties"`
	MinLength            int                       `yaml:"minLength"`
	Minimum              *float64                  `yaml:"minimum"`
	Format               string                    `yaml:"format"`
	AllOf                []contractSchema          `yaml:"allOf"`
}

type contractAdditional struct {
	Bool   bool
	Schema *contractSchema
}

func (value *contractAdditional) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&value.Bool)
	}
	value.Schema = &contractSchema{}
	return node.Decode(value.Schema)
}

func loadContractSchemas(t *testing.T) map[string]contractSchema {
	t.Helper()
	source, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatalf("read OpenAPI contract: %v", err)
	}
	var document struct {
		Components struct {
			Schemas map[string]contractSchema `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(source, &document); err != nil {
		t.Fatalf("decode OpenAPI contract: %v", err)
	}
	for _, name := range []string{
		"AgentRunRequest", "MessageDeltaEvent", "ToolStartedEvent", "ToolFinishedEvent",
		"RunStatusEvent", "RunCompletedEvent", "RunAbortedEvent", "RunFailedEvent", "DiagnosisOutput",
	} {
		if _, found := document.Components.Schemas[name]; !found {
			t.Fatalf("OpenAPI contract is missing %s", name)
		}
	}
	return document.Components.Schemas
}

func resolveContractSchema(schemas map[string]contractSchema, schema contractSchema) contractSchema {
	if schema.Ref == "" {
		return schema
	}
	name := strings.TrimPrefix(schema.Ref, "#/components/schemas/")
	resolved, found := schemas[name]
	if !found {
		panic(fmt.Sprintf("unknown contract reference %s", schema.Ref))
	}
	return resolved
}

func validateContractValue(schemas map[string]contractSchema, schema contractSchema, value any, path string) error {
	schema = resolveContractSchema(schemas, schema)
	for _, branch := range schema.AllOf {
		if err := validateContractValue(schemas, branch, value, path); err != nil {
			return err
		}
	}
	if len(schema.Enum) > 0 {
		matches := false
		for _, allowed := range schema.Enum {
			if fmt.Sprint(allowed) == fmt.Sprint(value) {
				matches = true
				break
			}
		}
		if !matches {
			return fmt.Errorf("%s is not one of %v", path, schema.Enum)
		}
	}
	switch schema.Type {
	case "string":
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("%s is not a string", path)
		}
		if schema.MinLength > 0 && len(text) < schema.MinLength {
			return fmt.Errorf("%s is shorter than %d", path, schema.MinLength)
		}
		if schema.Format == "date-time" {
			if _, err := time.Parse(time.RFC3339Nano, text); err != nil {
				return fmt.Errorf("%s is not date-time: %w", path, err)
			}
		}
	case "integer":
		number, ok := value.(float64)
		if !ok || number != float64(int64(number)) {
			return fmt.Errorf("%s is not an integer", path)
		}
		if schema.Minimum != nil && number < *schema.Minimum {
			return fmt.Errorf("%s is below %f", path, *schema.Minimum)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s is not a boolean", path)
		}
	case "array":
		items, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s is not an array", path)
		}
		if schema.Items != nil {
			for index, item := range items {
				if err := validateContractValue(schemas, *schema.Items, item, fmt.Sprintf("%s[%d]", path, index)); err != nil {
					return err
				}
			}
		}
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is not an object", path)
		}
		for _, name := range schema.Required {
			if _, found := object[name]; !found {
				return fmt.Errorf("%s.%s is required", path, name)
			}
		}
		for name, property := range schema.Properties {
			item, found := object[name]
			if !found || item == nil {
				continue
			}
			if err := validateContractValue(schemas, property, item, path+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateContractJSON(t *testing.T, schemas map[string]contractSchema, schemaName string, payload []byte) {
	t.Helper()
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		t.Fatalf("decode %s sample: %v", schemaName, err)
	}
	if err := validateContractValue(schemas, schemas[schemaName], value, schemaName); err != nil {
		t.Fatalf("%s sample drifted from OpenAPI: %v; payload=%s", schemaName, err, payload)
	}
}

func mustContractJSON(t *testing.T, value any) []byte {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal contract sample: %v", err)
	}
	return payload
}

func TestSerializedAgentContractMatchesOpenAPI(t *testing.T) {
	schemas := loadContractSchemas(t)
	observedAt := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	operationID := "op-contract"
	runID := "run-contract"

	request := agentclient.RunRequest{
		RunID:          runID,
		ConversationID: "conv-contract",
		Mode:           "chat",
		Prompt:         "检查 checkout-api",
		UserID:         "usr-contract",
		UserRole:       "admin",
		IncidentID:     "inc-contract",
		PageContext: &store.PageContext{
			Route: "/incidents/inc-contract", PageTitle: "故障详情", IncidentID: "inc-contract",
		},
		Context: &agentclient.RunContext{
			Targets:    []agentclient.TargetPrompt{{ID: "tgt-business", Name: "business", Kind: "cluster", Status: "connected"}},
			Namespaces: []string{"business"},
			Incident: &agentclient.IncidentPrompt{
				ID: "inc-contract", Title: "checkout-api CrashLoopBackOff", Status: "open", Severity: "critical",
				Namespace: "business", Workload: "checkout-api", Node: "k8s-worker1",
				Signals: []agentclient.SignalPrompt{{
					Kind: "alert", Name: "KubePodCrashLooping", Message: "Pod restarting", Severity: "critical",
					Status: "active", Namespace: "business", Workload: "checkout-api", Pod: "checkout-api",
					Labels: map[string]string{"target_id": "tgt-business"}, Count: 12,
					FirstSeen: observedAt.Format(time.RFC3339), LastSeen: observedAt.Format(time.RFC3339),
				}},
				RuleDiagnosis: &agentclient.DiagnosisPrompt{
					Summary: "配置引用缺失",
					Steps:   []store.DiagnosisStep{{Order: 1, Title: "读取故障", Status: "completed"}},
				},
				Timeline:      []agentclient.TimelinePrompt{{At: observedAt.Format(time.RFC3339), Type: "alert", Title: "告警触发"}},
				KnowledgeRefs: []agentclient.KnowledgePrompt{{Ref: "kb-contract", Body: "检查 envFrom"}},
			},
			PageContext: &store.PageContext{Route: "/incidents/inc-contract"},
		},
		MCPToken:          "mcp-token",
		MCPTokenExpiresAt: observedAt.Add(time.Hour).Format(time.RFC3339),
		Previous:          []agentclient.PreviousTurn{{Role: "user", Content: "上一轮"}},
	}
	validateContractJSON(t, schemas, "AgentRunRequest", mustContractJSON(t, request))

	envelope := func(eventType string, data any) eventEnvelope {
		return eventEnvelope{
			RunID: runID, Seq: 1, At: observedAt.Format(time.RFC3339Nano), Type: eventType,
			Data: mustContractJSON(t, data),
		}
	}
	started := toolStartedData{
		ToolCallID: "tc-contract", Tool: "k8s_get", Params: json.RawMessage(`{"namespace":"business","kind":"Pod","name":"checkout-api-1"}`),
		Status: "running", Risk: "read", RequiresApproval: false,
	}
	finished := toolFinishedData{
		ToolCallID: "tc-contract", Tool: "k8s_get", Params: json.RawMessage(`{"namespace":"business","kind":"Pod","name":"checkout-api-1"}`),
		Status: "executed", Summary: "读取 Pod", OperationID: operationID, RequiresApproval: false,
	}
	contract := diagnosisContract{
		RootCauses: []store.RootCauseCandidate{{
			Cause: "配置引用缺失", Confidence: 0.9,
			Evidence: []store.RootCauseEvidence{{Kind: "resource", Summary: "ConfigMap 不存在", Ref: "k8s_get", ObservedAt: &observedAt}},
		}},
		Remediation: []store.Remediation{{
			Description: "回滚 workload", Tool: "rollback_workload",
			Params: map[string]any{"namespace": "business", "workload": "checkout-api", "revision": float64(41)},
			Risk:   "high_risk", RequiresApproval: true, Status: "proposed", OperationID: operationID,
		}},
		Summary: "配置引用缺失",
	}
	steps := []store.DiagnosisStep{{
		Order: 1, Title: "调用 k8s_get", Tool: "k8s_get", ToolCallID: "tc-contract",
		OperationID: operationID, Status: "completed", StartedAt: &observedAt, FinishedAt: &observedAt,
	}}
	completed := runCompletedData{
		Message: &store.Message{
			ID: "msg-contract", ConversationID: "conv-contract", Role: "assistant",
			Content: "已完成检查", Status: "complete", CreatedAt: observedAt,
		},
		Contract:   mustContractJSON(t, contract),
		StepsTaken: mustContractJSON(t, steps),
		Summary:    contract.Summary,
	}

	validateContractJSON(t, schemas, "MessageDeltaEvent", mustContractJSON(t, envelope("message.delta", messageDeltaData{MessageID: "msg-contract", Delta: "当前"})))
	validateContractJSON(t, schemas, "ToolStartedEvent", mustContractJSON(t, envelope("tool.started", started)))
	validateContractJSON(t, schemas, "ToolFinishedEvent", mustContractJSON(t, envelope("tool.finished", finished)))
	validateContractJSON(t, schemas, "RunStatusEvent", mustContractJSON(t, envelope("run.status", runStatusData{Status: "running", Message: "运行中"})))
	validateContractJSON(t, schemas, "RunCompletedEvent", mustContractJSON(t, envelope("run.completed", completed)))
	validateContractJSON(t, schemas, "RunAbortedEvent", mustContractJSON(t, envelope("run.aborted", runAbortedData{Reason: "已中止"})))
	validateContractJSON(t, schemas, "RunFailedEvent", mustContractJSON(t, envelope("run.failed", runFailedData{Error: "agent_failed", Message: "失败", Retryable: true})))
	validateContractJSON(t, schemas, "DiagnosisOutput", mustContractJSON(t, contract))
}
