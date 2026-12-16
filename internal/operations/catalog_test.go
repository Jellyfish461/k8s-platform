package operations

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestToolCatalogHasTypedUniqueDefinitions(t *testing.T) {
	catalog := Catalog()
	if len(catalog) == 0 {
		t.Fatal("catalog is empty")
	}
	names := make(map[string]bool)
	for _, definition := range catalog {
		if definition.Name == "" || definition.Description == "" {
			t.Fatalf("incomplete definition: %+v", definition)
		}
		for _, promised := range []string{"用途：", "不用于：", "示例："} {
			if !strings.Contains(definition.Description, promised) {
				t.Fatalf("%s description is missing %q", definition.Name, promised)
			}
		}
		if !definition.Write && !strings.Contains(definition.Description, "返回形状：") {
			t.Fatalf("%s read description is missing return shape", definition.Name)
		}
		if names[definition.Name] {
			t.Fatalf("duplicate tool %s", definition.Name)
		}
		names[definition.Name] = true
		annotations := definition.Annotations()
		if annotations["readOnlyHint"] != !definition.Write || annotations["destructiveHint"] != definition.Write {
			t.Fatalf("%s annotations are not derived from write ownership", definition.Name)
		}
		schema := definition.InputSchema()
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no properties", definition.Name)
		}
		for _, parameter := range definition.Parameters {
			if properties[parameter.Name] == nil {
				t.Fatalf("%s parameter %s is not in schema", definition.Name, parameter.Name)
			}
		}
	}
}

func TestReadToolDecodeErrorsIncludeCorrectExample(t *testing.T) {
	definition, found := LookupTool("promql_query")
	if !found {
		t.Fatal("promql_query is missing")
	}
	err := definition.Decode(json.RawMessage(`{"query":"up","from":"2026-12-14T00:00:00Z","to":"2026-12-14T00:10:00Z","step":"30s"}`))
	if err == nil {
		t.Fatal("legacy from/to parameters were accepted")
	}
	for _, expected := range []string{"正确示例", `"start"`, `"end"`, `"step"`} {
		if !strings.Contains(err.Error(), expected) {
			t.Fatalf("decode error %q is missing %s", err, expected)
		}
	}
	definition, found = LookupTool("logql_query")
	if !found {
		t.Fatal("logql_query is missing")
	}
	err = definition.Decode(json.RawMessage(`{"query":"{}","start":"yesterday","end":"2026-12-14T00:10:00Z"}`))
	if err == nil || !strings.Contains(err.Error(), "RFC3339") ||
		!strings.Contains(err.Error(), "正确示例") {
		t.Fatalf("invalid timestamp error = %v", err)
	}
}

func TestToolCatalogDecodeUsesDefinition(t *testing.T) {
	definition, found := LookupTool("scale_workload")
	if !found {
		t.Fatal("scale_workload is missing")
	}
	if err := definition.Decode(json.RawMessage(`{"namespace":"business","workload":"api","replicas":2}`)); err != nil {
		t.Fatalf("valid arguments rejected: %v", err)
	}
	if err := definition.Decode(json.RawMessage(`{"namespace":"business","workload":"api","replicas":2,"unknown":true}`)); err == nil {
		t.Fatal("unknown argument accepted")
	}
	if err := definition.Decode(json.RawMessage(`{"namespace":"business","workload":"api"}`)); err == nil {
		t.Fatal("missing required argument accepted")
	}
}

func TestWriteToolNamesDeriveFromCatalog(t *testing.T) {
	expected := make(map[string]bool)
	for _, definition := range Catalog() {
		if definition.Write {
			expected[definition.Name] = true
		}
	}
	actual := WriteToolNames()
	if len(actual) != len(expected) {
		t.Fatalf("write tool count = %d, expected %d", len(actual), len(expected))
	}
	for _, name := range actual {
		if !expected[name] {
			t.Fatalf("unexpected write tool %s", name)
		}
	}
}

func TestAddingToolRequiresOnlyDefinitionAndHandler(t *testing.T) {
	definition := ToolDefinition{
		Name:        "test_probe",
		Description: "catalog extension probe",
		Parameters: []Parameter{
			{Name: "message", Type: "string", Required: true},
		},
	}
	called := ""
	definition.Handler = func(_ context.Context, _ any, arguments json.RawMessage, _ string) (ToolResult, string, error) {
		var args struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(arguments, &args); err != nil {
			return ToolResult{}, "", err
		}
		called = args.Message
		return ToolResult{Content: []map[string]any{{"type": "text", "text": args.Message}}}, args.Message, nil
	}
	RegisterToolDefinition(definition)
	defer RemoveToolDefinition("test_probe")

	stored, found := LookupTool("test_probe")
	if !found {
		t.Fatal("registered tool is missing")
	}
	if err := stored.Decode(json.RawMessage(`{"message":"dispatched"}`)); err != nil {
		t.Fatalf("registered tool decode failed: %v", err)
	}
	result, summary, err := stored.Handler(context.Background(), nil, json.RawMessage(`{"message":"dispatched"}`), "")
	if err != nil || called != "dispatched" || summary != "dispatched" || result.IsError {
		t.Fatalf("registered tool handler mismatch: result=%+v summary=%q err=%v", result, summary, err)
	}
	if _, found := LookupTool("test_probe"); !found {
		t.Fatal("tool disappeared before cleanup")
	}
}
