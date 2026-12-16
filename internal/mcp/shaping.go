package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"k8s-platform/internal/auth"
)

const (
	defaultReadResultBytes   = 12 << 10
	diagnosisReadResultBytes = 18 << 10
	defaultReadListLimit     = 10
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

func shapeReadResultForMode(value any, arguments json.RawMessage, mode auth.SessionMode) any {
	if mode == auth.SessionModeDiagnose {
		return shapeDiagnosisReadResult(value)
	}
	return shapeReadResult(value, arguments)
}

func shapeDiagnosisReadResult(value any) any {
	if value == nil {
		return value
	}
	encoded, err := json.Marshal(value)
	if err != nil || len(encoded) <= diagnosisReadResultBytes {
		return value
	}
	var node any
	if err := json.Unmarshal(encoded, &node); err != nil {
		return value
	}
	if root, ok := node.(map[string]any); ok {
		if compact, ok := compactDiagnosisKnowledgeResult(root); ok {
			return compact
		}
		if _, ok := root["series"]; ok {
			if compact, ok := compactDiagnosisMetricsResult(root); ok {
				return compact
			}
		}
		if _, ok := root["resource"]; ok {
			if compact, ok := compactDiagnosisResourceResult(root); ok {
				return compact
			}
		}
		if _, ok := root["incident"]; ok {
			if compact, ok := compactDiagnosisIncidentResult(root); ok {
				return compact
			}
		}
		if _, ok := root["items"]; ok {
			return compactDiagnosisListResult(root)
		}
	}
	statusCounts := map[string]int{}
	names := make([]string, 0)
	var collect func(any)
	collect = func(current any) {
		switch item := current.(type) {
		case map[string]any:
			keys := make([]string, 0, len(item))
			for key := range item {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				child := item[key]
				if list, ok := child.([]any); ok {
					for _, entry := range list {
						record, ok := entry.(map[string]any)
						if !ok {
							continue
						}
						if status := firstString(record, "status", "reason", "phase"); status != "" {
							statusCounts[status]++
						}
						if name := displayName(record); name != "" {
							names = append(names, name)
						}
					}
					continue
				}
				collect(child)
			}
		case []any:
			for _, child := range item {
				collect(child)
			}
		}
	}
	collect(node)
	if len(names) > 0 {
		sort.Strings(names)
	}
	summaryStatusCounts := make(map[string]int, len(statusCounts))
	for status, count := range statusCounts {
		summaryStatusCounts[status] = count
	}
	summary := map[string]any{
		"status_counts": summaryStatusCounts,
		"names":         names,
		"hint":          "以上已列出全部对象的名称与状态分布，其余已全部列在此处，不要重复查询。",
	}
	if root, ok := node.(map[string]any); ok {
		for key, item := range root {
			switch key {
			case "items", "series", "entries", "patterns", "signals", "timeline", "operations", "changes",
				"names", "status_counts", "hint", "truncated", "limit_bytes", "original_bytes":
				continue
			}
			switch item.(type) {
			case map[string]any, []any:
			default:
				summary[key] = item
			}
		}
	}
	return summary
}

func compactDiagnosisMetricsResult(root map[string]any) (map[string]any, bool) {
	series, ok := root["series"].([]any)
	if !ok {
		return nil, false
	}
	rows := make([]any, 0, len(series))
	for _, raw := range series {
		seriesItem, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		row := map[string]any{}
		for _, key := range []string{"key", "label", "unit", "labels"} {
			if value, exists := seriesItem[key]; exists {
				row[key] = value
			}
		}
		points, _ := seriesItem["points"].([]any)
		row["point_count"] = len(points)
		if count, firstAt, firstValue, lastAt, lastValue, minValue, maxValue, hasValues := metricSummary(points); count > 0 {
			row["point_count"] = count
			if hasValues {
				row["first_at"] = firstAt
				row["first_value"] = firstValue
				row["last_at"] = lastAt
				row["last_value"] = lastValue
				row["min_value"] = minValue
				row["max_value"] = maxValue
			}
		}
		rows = append(rows, row)
	}
	result := map[string]any{
		"series":       rows,
		"series_count": len(rows),
		"hint":         "以上已列出全部指标序列及点数、首末样本与极值，不要重复查询。",
	}
	for _, key := range []string{"from", "to", "step", "message", "warning"} {
		if value, exists := root[key]; exists {
			result[key] = value
		}
	}
	for pass := 0; pass < 4; pass++ {
		encoded, err := json.Marshal(result)
		if err == nil && len(encoded) <= diagnosisReadResultBytes {
			return result, true
		}
		switch pass {
		case 0:
			for _, raw := range rows {
				row, _ := raw.(map[string]any)
				delete(row, "labels")
			}
		case 1:
			for _, raw := range rows {
				row, _ := raw.(map[string]any)
				for _, key := range []string{"key", "label"} {
					if value, ok := row[key].(string); ok {
						row[key] = clipRunes(value, 160)
					}
				}
			}
		case 2:
			for _, raw := range rows {
				row, _ := raw.(map[string]any)
				for key := range row {
					switch key {
					case "key", "label", "point_count", "last_value":
					default:
						delete(row, key)
					}
				}
			}
		}
	}
	encoded, err := json.Marshal(result)
	return result, err == nil && len(encoded) <= diagnosisReadResultBytes
}

func metricSummary(points []any) (
	count int,
	firstAt string,
	firstValue float64,
	lastAt string,
	lastValue float64,
	minValue float64,
	maxValue float64,
	hasValues bool,
) {
	for _, raw := range points {
		point, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		count++
		value, valueOK := point["value"].(float64)
		if !valueOK {
			continue
		}
		timestamp, _ := point["timestamp"].(string)
		if !hasValues {
			firstAt, firstValue = timestamp, value
			minValue, maxValue = value, value
			hasValues = true
		}
		if value < minValue {
			minValue = value
		}
		if value > maxValue {
			maxValue = value
		}
		lastAt, lastValue = timestamp, value
	}
	return
}

func compactDiagnosisResourceResult(root map[string]any) (map[string]any, bool) {
	if _, ok := root["resource"]; !ok {
		return nil, false
	}
	budgets := []struct {
		listLimit   int
		stringLimit int
	}{
		{50, 400},
		{30, 260},
		{20, 180},
		{12, 120},
		{8, 80},
	}
	for _, budget := range budgets {
		result := map[string]any{}
		for key, value := range root {
			if key == "resource" || key == "related_pods" || key == "events" {
				continue
			}
			result[key] = value
		}
		result["resource"] = compactDiagnosisValue(root["resource"], budget.listLimit, budget.stringLimit)
		if pods, ok := root["related_pods"].([]any); ok {
			result["related_pods"] = compactDiagnosisCollection(pods, budget.listLimit, budget.stringLimit)
			result["related_pods_count"] = len(pods)
		}
		if events, ok := root["events"].([]any); ok {
			result["events"] = compactDiagnosisCollection(events, budget.listLimit, budget.stringLimit)
			result["events_count"] = len(events)
		}
		result["hint"] = "以上已列出对象关键字段、全部相关 Pod 与事件标识，其余无需重复查询。"
		encoded, err := json.Marshal(result)
		if err == nil && len(encoded) <= diagnosisReadResultBytes {
			return result, true
		}
	}
	return nil, false
}

func compactDiagnosisCollection(items []any, listLimit, stringLimit int) []any {
	result := make([]any, 0, len(items))
	for _, item := range items {
		result = append(result, compactDiagnosisValue(item, listLimit, stringLimit))
	}
	return result
}

func compactDiagnosisValue(value any, listLimit, stringLimit int) any {
	switch current := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(current))
		for key, item := range current {
			if key == "managedFields" {
				continue
			}
			if key == "annotations" {
				if annotations, ok := item.(map[string]any); ok {
					compacted := make(map[string]any, len(annotations))
					for annotationKey, annotationValue := range annotations {
						if annotationKey == "kubectl.kubernetes.io/last-applied-configuration" {
							if text, ok := annotationValue.(string); ok {
								result["last_applied_configuration_omitted_bytes"] = len(text)
							}
							continue
						}
						compacted[annotationKey] = clipRunesValue(annotationValue, stringLimit)
					}
					result[key] = compacted
					continue
				}
			}
			if list, ok := item.([]any); ok {
				total := len(list)
				if len(list) > listLimit {
					list = list[:listLimit]
				}
				result[key] = compactDiagnosisCollection(list, listLimit, stringLimit)
				if total > len(list) {
					result[key+"_total"] = total
					result[key+"_returned"] = len(list)
				}
				continue
			}
			result[key] = compactDiagnosisValue(item, listLimit, stringLimit)
		}
		return result
	case []any:
		if len(current) > listLimit {
			current = current[:listLimit]
		}
		return compactDiagnosisCollection(current, listLimit, stringLimit)
	case string:
		return clipRunes(current, stringLimit)
	default:
		return value
	}
}

func compactDiagnosisListResult(root map[string]any) map[string]any {
	result := map[string]any{}
	for _, key := range []string{"kind", "namespace", "total", "warning"} {
		if value, ok := root[key]; ok {
			result[key] = value
		}
	}
	items, _ := root["items"].([]any)
	names := make([]string, 0, len(items))
	statusCounts := map[string]int{}
	reasonCounts := map[string]int{}
	objectCounts := map[string]int{}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if name := firstString(item, "name"); name != "" {
			names = append(names, name)
		}
		if status := firstString(item, "status", "phase"); status != "" && status != "-" {
			statusCounts[status]++
		}
		if reason := firstString(item, "reason"); reason != "" {
			reasonCounts[reason]++
		}
		if object := firstString(item, "object"); object != "" {
			objectCounts[object]++
		}
	}
	result["returned"] = len(items)
	result["names"] = names
	if len(statusCounts) > 0 {
		result["status_counts"] = statusCounts
	}
	if len(reasonCounts) > 0 {
		result["reason_counts"] = reasonCounts
	}
	if len(objectCounts) > 0 {
		result["object_counts"] = objectCounts
	}
	result["hint"] = "以上已列出全部资源的名称与状态分布，其余已全部列在此处，不要重复查询。"
	if encoded, err := json.Marshal(result); err == nil && len(encoded) <= diagnosisReadResultBytes {
		return result
	}
	delete(result, "object_counts")
	if encoded, err := json.Marshal(result); err == nil && len(encoded) <= diagnosisReadResultBytes {
		return result
	}
	delete(result, "reason_counts")
	result["names_text"] = strings.Join(names, "\n")
	delete(result, "names")
	return result
}

func compactDiagnosisIncidentResult(root map[string]any) (map[string]any, bool) {
	budgets := []struct {
		listLimit   int
		stringLimit int
	}{
		{50, 400},
		{30, 260},
		{20, 180},
		{12, 120},
		{8, 80},
	}
	for _, budget := range budgets {
		result := make(map[string]any, len(root))
		for key, value := range root {
			if list, ok := value.([]any); ok {
				result[key] = compactDiagnosisCollection(list, budget.listLimit, budget.stringLimit)
				result[key+"_count"] = len(list)
				continue
			}
			result[key] = compactDiagnosisValue(value, budget.listLimit, budget.stringLimit)
		}
		result["hint"] = "已列出故障全部核心字段与关联对象摘要，不要重复查询。"
		encoded, err := json.Marshal(result)
		if err == nil && len(encoded) <= diagnosisReadResultBytes {
			return result, true
		}
	}
	return nil, false
}

func compactDiagnosisKnowledgeResult(root map[string]any) (map[string]any, bool) {
	items, ok := root["items"].([]any)
	if !ok || len(items) == 0 {
		return nil, false
	}
	first, ok := items[0].(map[string]any)
	if !ok {
		return nil, false
	}
	if _, ok := first["entry_id"]; !ok {
		return nil, false
	}
	budgets := []struct {
		title, heading, snippet, highlight, chunk int
	}{
		{0, 0, 0, 0, 0},
		{240, 180, 320, 120, 160},
		{180, 120, 240, 96, 120},
		{120, 96, 180, 72, 96},
		{80, 64, 120, 48, 80},
		{60, 48, 80, 32, 64},
	}
	for _, budget := range budgets {
		compact, bodyOmitted := compactKnowledgeItems(root, items, budget.title, budget.heading, budget.snippet, budget.highlight, budget.chunk)
		encoded, err := json.Marshal(compact)
		if err == nil && len(encoded) <= diagnosisReadResultBytes {
			if bodyOmitted > 0 {
				compact["body_omitted_count"] = bodyOmitted
			}
			return compact, true
		}
	}
	return nil, false
}

func compactKnowledgeItems(
	root map[string]any,
	items []any,
	titleLimit, headingLimit, snippetLimit, highlightLimit, chunkLimit int,
) (map[string]any, int) {
	compactItems := make([]any, 0, len(items))
	bodyOmitted := 0
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			compactItems = append(compactItems, raw)
			continue
		}
		compact := make(map[string]any, len(item))
		for key, value := range item {
			switch key {
			case "body":
				if body, ok := value.(string); ok {
					if body != "" {
						bodyOmitted++
						compact["body_omitted"] = true
						compact["body_bytes"] = len(body)
					}
					continue
				}
				compact[key] = value
			case "display":
				continue
			case "title":
				compact[key] = clipRunesValue(value, titleLimit)
			case "heading":
				compact[key] = clipRunesValue(value, headingLimit)
			case "snippet":
				compact[key] = clipRunesValue(value, snippetLimit)
			case "chunk_id":
				compact[key] = clipRunesValue(value, chunkLimit)
			case "highlights":
				compact[key] = compactStringValues(value, highlightLimit, 8)
			default:
				compact[key] = value
			}
		}
		display := "[" + firstString(item, "entry_id") + "]"
		if title := firstString(item, "title"); title != "" {
			display += " " + clipRunes(title, titleLimit)
		}
		if heading := firstString(item, "heading"); heading != "" {
			display += " / " + clipRunes(heading, headingLimit)
		}
		compact["display"] = display
		compactItems = append(compactItems, compact)
	}
	result := make(map[string]any, len(root)+1)
	for key, value := range root {
		if key != "items" {
			result[key] = value
		}
	}
	result["items"] = compactItems
	result["returned"] = len(compactItems)
	return result, bodyOmitted
}

func compactStringValues(value any, limit, maxItems int) any {
	items, ok := value.([]any)
	if !ok {
		return clipRunesValue(value, limit)
	}
	if maxItems > 0 && len(items) > maxItems {
		items = items[:maxItems]
	}
	result := make([]any, 0, len(items))
	for _, item := range items {
		result = append(result, clipRunesValue(item, limit))
	}
	return result
}

func clipRunesValue(value any, limit int) any {
	text, ok := value.(string)
	if !ok {
		return value
	}
	return clipRunes(text, limit)
}

func clipRunes(value string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}

func firstString(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := record[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func displayName(record map[string]any) string {
	name := firstString(record, "name")
	if metadata, ok := record["metadata"].(map[string]any); ok && name == "" {
		name = firstString(metadata, "name")
	}
	if name == "" {
		return ""
	}
	namespace := firstString(record, "namespace")
	if metadata, ok := record["metadata"].(map[string]any); ok && namespace == "" {
		namespace = firstString(metadata, "namespace")
	}
	kind := firstString(record, "kind")
	prefix := strings.Trim(strings.Join([]string{namespace, kind}, "/"), "/")
	if prefix == "" {
		return name
	}
	return prefix + "/" + name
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
