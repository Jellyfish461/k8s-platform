package operations

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAutoExecutionMatching(t *testing.T) {
	rules := []AutoExecutionRule{
		{ID: "wl-1", Tool: "restart_workload", ParamPattern: "namespace=business;workload=api", Enabled: true},
		{ID: "wl-2", Tool: "scale_workload", Enabled: true},
		{ID: "wl-3", Tool: "delete_pod", ParamPattern: "namespace=business", Enabled: false},
	}
	tests := []struct {
		name    string
		enabled bool
		tool    string
		params  string
		want    bool
	}{
		{"switch off", false, "restart_workload", `{"namespace":"business","workload":"api"}`, false},
		{"exact match", true, "restart_workload", `{"namespace":"business","workload":"api"}`, true},
		{"wrong workload", true, "restart_workload", `{"namespace":"business","workload":"web"}`, false},
		{"missing param", true, "restart_workload", `{"namespace":"business"}`, false},
		{"wildcard", true, "scale_workload", `{"namespace":"business","workload":"api","replicas":1}`, true},
		{"disabled rule", true, "delete_pod", `{"namespace":"business","pod":"api"}`, false},
		{"unknown tool", true, "rollback_workload", `{}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShouldAutoExecute(tt.enabled, rules, tt.tool, json.RawMessage(tt.params)); got != tt.want {
				t.Fatalf("ShouldAutoExecute() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateAutoExecution(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		rules   []AutoExecutionRule
		wantErr string
	}{
		{"disabled empty", false, nil, ""},
		{"enabled requires rule", true, nil, "至少需要一条"},
		{"only write tools", false, []AutoExecutionRule{{ID: "wl", Tool: "restart_workload"}}, ""},
		{"reject read tool", false, []AutoExecutionRule{{ID: "wl", Tool: "get_incident"}}, "不是写入工具"},
		{"require id", false, []AutoExecutionRule{{Tool: "restart_workload"}}, "缺少 id"},
		{"duplicate id", false, []AutoExecutionRule{{ID: "same", Tool: "restart_workload"}, {ID: "same", Tool: "delete_pod"}}, "重复"},
		{"invalid pattern", false, []AutoExecutionRule{{ID: "wl", Tool: "restart_workload", ParamPattern: "namespace"}}, "参数模式"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAutoExecution(tt.enabled, tt.rules)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateAutoExecution() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateAutoExecution() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
