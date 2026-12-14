package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	defaultReadResultBytes = 12 << 10
	defaultReadListLimit   = 10
)

type readShapeOptions struct {
	full  bool
	limit int
}

func readShapeOptionsFrom(arguments json.RawMessage) readShapeOptions {
	options := readShapeOptions{limit: defaultReadListLimit}
	if len(arguments) == 0 {
		return options
	}
	var raw map[string]any
	if err := json.Unmarshal(arguments, &raw); err != nil {
		return options
	}
	if value, ok := raw["full"].(bool); ok {
		options.full = value
	}
	if value, ok := raw["limit"].(float64); ok && int(value) > 0 {
		options.limit = int(value)
	}
	return options
}

func shapeReadResult(value any, arguments json.RawMessage) any {
	options := readShapeOptionsFrom(arguments)
	if options.full || value == nil {
		return value
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var node any
	if err := json.Unmarshal(encoded, &node); err != nil {
		return value
	}
	listLimit := options.limit
	stringLimit := 800
	for attempt := 0; attempt < 6; attempt++ {
		shaped, truncated := shapeNode(node, listLimit, stringLimit)
		shaped = compactRoot(shaped, truncated, listLimit)
		encoded, err = json.Marshal(shaped)
		if err == nil && len(encoded) <= defaultReadResultBytes {
			return shaped
		}
		if listLimit > 1 {
			listLimit = max(1, listLimit/2)
		}
		if stringLimit > 100 {
			stringLimit /= 2
		}
	}
	if len(encoded) >= 200 {
		preview := string(encoded[:200])
		for !utf8.ValidString(preview) && len(preview) > 0 {
			preview = preview[:len(preview)-1]
		}
		return map[string]any{
			"truncated":       true,
			"truncated_bytes": len(encoded),
			"limit_bytes":     defaultReadResultBytes,
			"hint":            "结果超过单次只读上限。请收窄查询，或传 full=true 获取全量。",
			"preview":         preview,
		}
	}
	return value
}

func shapeNode(node any, listLimit, stringLimit int) (any, int) {
	switch value := node.(type) {
	case map[string]any:
		truncated := 0
		for key, item := range value {
			if list, ok := item.([]any); ok {
				total := len(list)
				if total > listLimit {
					list = list[:listLimit]
					truncated += total - listLimit
				}
				trimmed := make([]any, 0, len(list))
				for _, element := range list {
					shaped, count := shapeNode(element, listLimit, stringLimit)
					truncated += count
					trimmed = append(trimmed, shaped)
				}
				value[key] = trimmed
				if total > len(trimmed) {
					if _, exists := value[key+"_total"]; !exists {
						value[key+"_total"] = total
					}
					if _, exists := value[key+"_returned"]; !exists {
						value[key+"_returned"] = len(trimmed)
					}
				}
				continue
			}
			shaped, count := shapeNode(item, listLimit, stringLimit)
			truncated += count
			value[key] = shaped
		}
		return value, truncated
	case []any:
		truncated := 0
		if len(value) > listLimit {
			truncated += len(value) - listLimit
			value = value[:listLimit]
		}
		trimmed := make([]any, 0, len(value))
		for _, item := range value {
			shaped, count := shapeNode(item, listLimit, stringLimit)
			truncated += count
			trimmed = append(trimmed, shaped)
		}
		return trimmed, truncated
	case string:
		runes := []rune(value)
		if len(runes) <= stringLimit {
			return value, 0
		}
		return string(runes[:stringLimit]) + "…[截断]", len(runes) - stringLimit
	default:
		return value, 0
	}
}

func compactRoot(node any, truncated, listLimit int) any {
	root, ok := node.(map[string]any)
	if !ok {
		if list, isList := node.([]any); isList {
			total := len(list)
			return map[string]any{
				"items":     list,
				"total":     total,
				"returned":  len(list),
				"truncated": truncated > 0,
				"hint":      "结果已按默认上限裁剪；传 limit 或 full=true 获取更多。",
			}
		}
		return node
	}
	if truncated > 0 {
		root["truncated"] = true
		root["truncated_items"] = truncated
		if _, exists := root["returned_limit"]; !exists {
			root["returned_limit"] = listLimit
		}
		if _, exists := root["hint"]; !exists {
			root["hint"] = fmt.Sprintf(
				"结果已按默认上限裁剪（每类列表最多 %d 项、长文本截断）。请收窄查询，或传 limit / full=true 获取更多。",
				listLimit,
			)
		}
	} else if _, exists := root["hint"]; !exists {
		for _, key := range []string{"items", "series", "entries", "patterns"} {
			if list, ok := root[key].([]any); ok {
				root["returned"] = len(list)
				break
			}
		}
	}
	return root
}

func readShapeParameters() []struct {
	name        string
	description string
} {
	return []struct {
		name        string
		description string
	}{
		{name: "limit", description: "列表默认返回条数；不传时使用工具默认值"},
		{name: "full", description: "true 时绕过默认条数与字节裁剪；仅在明确需要全量时使用"},
	}
}

func isReadShapeParameter(name string) bool {
	return strings.TrimSpace(name) == "limit" || strings.TrimSpace(name) == "full"
}
