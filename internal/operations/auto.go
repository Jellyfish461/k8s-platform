package operations

import (
	"encoding/json"
	"fmt"
	"strings"
)

type AutoExecutionRule struct {
	ID           string
	Tool         string
	ParamPattern string
	Enabled      bool
}

func ShouldAutoExecute(enabled bool, rules []AutoExecutionRule, tool string, params json.RawMessage) bool {
	if !enabled {
		return false
	}
	for _, rule := range rules {
		if rule.Enabled && rule.Tool == tool && MatchesParamPattern(rule.ParamPattern, params) {
			return true
		}
	}
	return false
}

func MatchesParamPattern(pattern string, params json.RawMessage) bool {
	wanted, err := parseParamPattern(pattern)
	if err != nil {
		return false
	}
	if len(wanted) == 0 {
		return true
	}
	var values map[string]any
	if len(params) == 0 || json.Unmarshal(params, &values) != nil || values == nil {
		return false
	}
	for key, wantedValue := range wanted {
		value, exists := values[key]
		if !exists || formatParamValue(value) != wantedValue {
			return false
		}
	}
	return true
}

func ValidateAutoExecution(enabled bool, rules []AutoExecutionRule) error {
	ids := make(map[string]struct{})
	for index, rule := range rules {
		if !IsWriteTool(rule.Tool) {
			return fmt.Errorf("第 %d 条白名单不是写入工具", index+1)
		}
		if rule.ID == "" {
			return fmt.Errorf("第 %d 条白名单缺少 id", index+1)
		}
		if _, exists := ids[rule.ID]; exists {
			return fmt.Errorf("白名单 id %s 重复", rule.ID)
		}
		ids[rule.ID] = struct{}{}
		if _, err := parseParamPattern(rule.ParamPattern); err != nil {
			return fmt.Errorf("第 %d 条白名单 %w", index+1, err)
		}
	}
	if enabled && len(rules) == 0 {
		return fmt.Errorf("开启自动执行至少需要一条白名单")
	}
	return nil
}

func parseParamPattern(pattern string) (map[string]string, error) {
	result := make(map[string]string)
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return result, nil
	}
	for _, item := range strings.FieldsFunc(pattern, func(r rune) bool { return r == ';' || r == '&' }) {
		key, value, found := strings.Cut(item, "=")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if !found || key == "" || value == "" {
			return nil, fmt.Errorf("参数模式必须使用 key=value，并以分号分隔")
		}
		if _, exists := result[key]; exists {
			return nil, fmt.Errorf("参数模式重复指定 %s", key)
		}
		result[key] = value
	}
	return result, nil
}

func formatParamValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return fmt.Sprintf("%v", typed)
	case bool:
		return fmt.Sprintf("%v", typed)
	case nil:
		return ""
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprintf("%v", typed)
		}
		return string(encoded)
	}
}
