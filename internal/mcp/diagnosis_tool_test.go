package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"k8s-platform/internal/auth"
)

func TestMCPSubmitDiagnosisSchemaValidation(t *testing.T) {
	handler, _, signer, _ := newTestMCP(t)
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-submit-diagnosis-tool",
		UserID:         "viewer-1",
		Mode:           auth.SessionModeDiagnose,
	})
	if err != nil {
		t.Fatalf("sign diagnose token: %v", err)
	}
	call := func(arguments string) toolResult {
		t.Helper()
		response := performMCP(t, handler, token,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_diagnosis","arguments":`+arguments+`}}`)
		if response.Code != http.StatusOK {
			t.Fatalf("submit_diagnosis status = %d, body = %s", response.Code, response.Body.String())
		}
		return decodeToolResult(t, response)
	}
	contentText := func(result toolResult) string {
		t.Helper()
		if len(result.Content) == 0 {
			t.Fatal("tool result has no content")
		}
		text, _ := result.Content[0]["text"].(string)
		return text
	}
	type submittedRemediation struct {
		ID               string         `json:"id"`
		Tool             string         `json:"tool"`
		Risk             string         `json:"risk"`
		RequiresApproval bool           `json:"requires_approval"`
		Params           map[string]any `json:"params"`
	}
	type submittedResult struct {
		Data struct {
			Accepted  bool `json:"accepted"`
			Diagnosis struct {
				Summary     string                 `json:"summary"`
				Remediation []submittedRemediation `json:"remediation"`
			} `json:"diagnosis"`
		} `json:"data"`
	}
	decodeSubmitted := func(result toolResult) submittedResult {
		t.Helper()
		encoded, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatalf("encode structured result: %v", err)
		}
		var submitted submittedResult
		if err := json.Unmarshal(encoded, &submitted); err != nil {
			t.Fatalf("decode structured result: %v", err)
		}
		return submitted
	}

	valid := `{"root_causes":[{"cause":"ConfigMap 缺少配置","confidence":0.9,"evidence":[{"kind":"event","summary":"CreateContainerConfigError","observed_at":"2026-12-16T09:00:00Z"}]}],"remediation":[{"description":"修复 ConfigMap 后重启","tool":"restart_workload","params":{"namespace":"business","workload":"checkout-api"}}],"summary":"ConfigMap 缺失导致启动失败"}`
	result := call(valid)
	if result.IsError {
		t.Fatalf("valid diagnosis was rejected: %s", contentText(result))
	}
	submitted := decodeSubmitted(result)
	if !submitted.Data.Accepted || submitted.Data.Diagnosis.Summary != "ConfigMap 缺失导致启动失败" {
		t.Fatalf("unexpected submit_diagnosis result: %+v", submitted)
	}
	withPlatformFields := strings.Replace(
		valid,
		`"params":{"namespace":"business","workload":"checkout-api"}`,
		`"params":{"namespace":"business","workload":"checkout-api"},"requires_approval":false,"status":"proposed"`,
		1,
	)
	if result := call(withPlatformFields); result.IsError {
		t.Fatalf("submit_diagnosis rejected platform-generated fields: %s", contentText(result))
	}

	normalizationCases := []struct {
		name             string
		arguments        string
		wantID           string
		wantTool         string
		wantRisk         string
		wantApproval     bool
		wantParamsRemain bool
	}{
		{
			name: "known matching definition is retained",
			arguments: strings.Replace(valid, `"description":"修复 ConfigMap 后重启"`,
				`"id":"restart-and-verify","description":"修复 ConfigMap 后重启"`, 1),
			wantID:           "restart-and-verify",
			wantTool:         "restart_workload",
			wantRisk:         "high_risk",
			wantApproval:     true,
			wantParamsRemain: true,
		},
		{
			name: "unknown definition is downgraded",
			arguments: strings.Replace(valid, `"description":"修复 ConfigMap 后重启"`,
				`"id":"missing-definition","description":"修复 ConfigMap 后重启"`, 1),
			wantTool:         "restart_workload",
			wantRisk:         "high_risk",
			wantApproval:     true,
			wantParamsRemain: true,
		},
		{
			name: "mismatched definition is downgraded",
			arguments: strings.Replace(strings.Replace(valid, `"description":"修复 ConfigMap 后重启"`,
				`"id":"restart-and-verify","description":"修复 ConfigMap 后重启"`, 1),
				`"tool":"restart_workload"`, `"tool":"scale_workload"`, 1),
			wantTool:         "scale_workload",
			wantRisk:         "high_risk",
			wantApproval:     true,
			wantParamsRemain: true,
		},
		{
			name: "unsupported tool becomes a text suggestion",
			arguments: strings.Replace(strings.Replace(valid, `"description":"修复 ConfigMap 后重启"`,
				`"id":"update-configmap","description":"修复 ConfigMap 后重启"`, 1),
				`"tool":"restart_workload"`, `"tool":"update_configmap","risk":"high_risk"`, 1),
			wantApproval:     false,
			wantParamsRemain: false,
		},
		{
			name: "arbitrary risk is normalized for an executable tool",
			arguments: strings.Replace(valid, `"tool":"restart_workload"`,
				`"tool":"restart_workload","risk":"medium"`, 1),
			wantTool:         "restart_workload",
			wantRisk:         "high_risk",
			wantApproval:     true,
			wantParamsRemain: true,
		},
	}
	for _, testCase := range normalizationCases {
		t.Run(testCase.name, func(t *testing.T) {
			result := call(testCase.arguments)
			if result.IsError {
				t.Fatalf("submit_diagnosis rejected a recoverable remediation: %s", contentText(result))
			}
			submitted := decodeSubmitted(result)
			if len(submitted.Data.Diagnosis.Remediation) != 1 {
				t.Fatalf("unexpected remediation count: %+v", submitted.Data.Diagnosis.Remediation)
			}
			remediation := submitted.Data.Diagnosis.Remediation[0]
			if remediation.ID != testCase.wantID || remediation.Tool != testCase.wantTool ||
				remediation.Risk != testCase.wantRisk || remediation.RequiresApproval != testCase.wantApproval {
				t.Fatalf("unexpected normalized remediation: %+v", remediation)
			}
			if (remediation.Params != nil) != testCase.wantParamsRemain {
				t.Fatalf("unexpected remediation params: %+v", remediation.Params)
			}
		})
	}

	cases := []struct {
		name        string
		arguments   string
		want        string
		wantExample bool
	}{
		{
			name:        "confidence out of range",
			arguments:   strings.Replace(valid, `"confidence":0.9`, `"confidence":1.5`, 1),
			want:        "confidence",
			wantExample: true,
		},
		{
			name:        "invalid observed time",
			arguments:   strings.Replace(valid, `"2026-12-16T09:00:00Z"`, `"yesterday"`, 1),
			want:        "RFC3339",
			wantExample: true,
		},
		{
			name:        "steps_taken removed from contract",
			arguments:   strings.Replace(valid, `"summary":`, `"steps_taken":[],"summary":`, 1),
			want:        "steps_taken",
			wantExample: true,
		},
		{
			name:        "missing summary",
			arguments:   strings.Replace(valid, `,"summary":"ConfigMap 缺失导致启动失败"`, ``, 1),
			want:        "summary",
			wantExample: true,
		},
		{
			name:        "unknown nested field has a clean path",
			arguments:   strings.Replace(valid, `"confidence":0.9`, `"confidence":0.9,"extra":true`, 1),
			want:        "root_causes[0]: extra 是未知字段",
			wantExample: true,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := call(testCase.arguments)
			if !result.IsError {
				t.Fatalf("invalid arguments were accepted: %s", contentText(result))
			}
			text := contentText(result)
			if !strings.Contains(text, testCase.want) {
				t.Fatalf("validation error %q is missing %q", text, testCase.want)
			}
			if testCase.wantExample && !strings.Contains(text, "正确示例") {
				t.Fatalf("schema validation error is missing a correct example: %q", text)
			}
		})
	}
}
