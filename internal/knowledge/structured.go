package knowledge

import (
	"regexp"
	"sort"
	"strings"

	"k8s-platform/internal/store"
)

var (
	signalLinePattern = regexp.MustCompile(`(?m)^\s*适用信号\s*[：:]\s*(.+)$`)
	termSplitPattern  = regexp.MustCompile(`[\s,，、;；:：()（）\[\]【】/\\|]+`)
)

var queryStopTerms = map[string]struct{}{
	"alert": {}, "event": {}, "finding": {}, "namespace": {}, "namespaces": {},
	"pod": {}, "pods": {}, "node": {}, "nodes": {}, "business": {}, "middleware": {},
	"instance": {}, "target": {}, "target_type": {}, "label": {}, "labels": {},
	"true": {}, "false": {}, "count": {}, "failed": {}, "failure": {},
	"with": {}, "from": {}, "that": {}, "this": {}, "the": {}, "and": {}, "for": {},
	"业务": {}, "应用": {}, "服务": {}, "报错": {}, "提示": {}, "出现": {}, "大量": {},
	"一直": {}, "持续": {}, "经常": {}, "无法": {}, "异常": {}, "问题": {}, "原因": {},
}

// DeriveStructuredKeys fills alert names and root-cause tags when callers do not
// provide them explicitly. SOP bodies keep their signal vocabulary in a
// "适用信号" line, which is stable enough to use as the first structured key.
func DeriveStructuredKeys(input *store.KnowledgeInput) {
	input.AlertNames = normalizeTerms(input.AlertNames)
	input.RootCauseTags = normalizeTerms(input.RootCauseTags)
	if len(input.AlertNames) == 0 {
		input.AlertNames = signalsFromBody(input.Body)
	}
	if len(input.RootCauseTags) == 0 {
		input.RootCauseTags = normalizeTerms(input.Tags)
	}
}

func signalsFromBody(body string) []string {
	match := signalLinePattern.FindStringSubmatch(body)
	if len(match) < 2 {
		return []string{}
	}
	line := strings.TrimSpace(match[1])
	line = strings.TrimSuffix(line, "。")
	line = strings.TrimSuffix(line, ".")
	result := make([]string, 0, 6)
	for _, part := range strings.FieldsFunc(line, func(r rune) bool {
		return r == '、' || r == '，' || r == ',' || r == ';' || r == '；'
	}) {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return normalizeTerms(result)
}

// QueryFromSignals builds the three structured query paths from an incident's
// signals: alert names, error keywords and root-cause tags. It deliberately
// returns plain terms so the storage layer can match them against structured
// keys and full-text chunks without a Chinese tokenizer.
func QueryFromSignals(signals []store.Signal) (alerts, keywords, rootCauseTags []string, middlewareType string) {
	alertSet := make(map[string]struct{})
	keywordSet := make(map[string]struct{})
	tagSet := make(map[string]struct{})
	for _, signal := range signals {
		addTerm(alertSet, signal.Name)
		for _, term := range splitQueryTerms(signal.Name + " " + signal.Message + " " + signal.Workload + " " + signal.Pod) {
			addTerm(keywordSet, term)
		}
		for key, value := range signal.Labels {
			for _, term := range splitQueryTerms(key + " " + value) {
				addTerm(keywordSet, term)
			}
			if strings.EqualFold(key, "middleware_type") || strings.EqualFold(key, "type") {
				middlewareType = inferMiddlewareType(value)
			}
		}
		if middlewareType == "" {
			middlewareType = inferMiddlewareType(signal.Name + " " + signal.Message)
		}
		for _, term := range splitQueryTerms(signal.Name) {
			addTerm(tagSet, term)
		}
	}
	alerts = sortedTerms(alertSet)
	keywords = limitTerms(sortedTerms(keywordSet), 24)
	rootCauseTags = limitTerms(sortedTerms(tagSet), 12)
	return alerts, keywords, rootCauseTags, middlewareType
}

func splitQueryTerms(text string) []string {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" {
		return nil
	}
	parts := termSplitPattern.Split(text, -1)
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(strings.Trim(part, ".\"'`"))
		if len([]rune(part)) < 2 {
			continue
		}
		if _, stop := queryStopTerms[part]; stop {
			continue
		}
		result = append(result, part)
	}
	return result
}

func inferMiddlewareType(text string) string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "redis"):
		return "redis"
	case strings.Contains(lower, "kafka"):
		return "kafka"
	case strings.Contains(lower, "mysql"):
		return "mysql"
	case strings.Contains(lower, "nginx"):
		return "nginx"
	default:
		return ""
	}
}

func normalizeTerms(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			set[value] = struct{}{}
		}
	}
	return sortedTerms(set)
}

func addTerm(set map[string]struct{}, term string) {
	term = strings.TrimSpace(strings.ToLower(term))
	if term != "" {
		set[term] = struct{}{}
	}
}

func sortedTerms(set map[string]struct{}) []string {
	result := make([]string, 0, len(set))
	for term := range set {
		result = append(result, term)
	}
	sort.Strings(result)
	return result
}

func limitTerms(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}
