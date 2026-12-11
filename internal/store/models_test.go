package store

import (
	"encoding/json"
	"testing"
)

func TestWhitelistRuleAcceptsLegacyAndCurrentPatterns(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		pattern string
	}{
		{"current", `{"id":"wl","tool":"restart_workload","param_pattern":"namespace=business","enabled":true}`, "namespace=business"},
		{"legacy", `{"id":"wl","tool":"restart_workload","params_pattern":"namespace=business","enabled":true}`, "namespace=business"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var rule WhitelistRule
			if err := json.Unmarshal([]byte(test.body), &rule); err != nil {
				t.Fatalf("unmarshal whitelist: %v", err)
			}
			if rule.ParamPattern != test.pattern || rule.Tool != "restart_workload" || !rule.Enabled {
				t.Fatalf("decoded rule = %+v", rule)
			}
		})
	}
}
