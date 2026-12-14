package mcp

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"k8s-platform/internal/obs"
)

const (
	logPatternSampleLimit = 3
	maxLogPatterns        = 20
)

type logPatternResult struct {
	Query        string       `json:"query"`
	From         time.Time    `json:"from"`
	To           time.Time    `json:"to"`
	TotalEntries int          `json:"total_entries"`
	PatternCount int          `json:"pattern_count"`
	Truncated    bool         `json:"truncated"`
	Patterns     []logPattern `json:"patterns"`
}

type logPattern struct {
	Pattern   string      `json:"pattern"`
	Count     int         `json:"count"`
	FirstSeen time.Time   `json:"first_seen"`
	LastSeen  time.Time   `json:"last_seen"`
	Samples   []logSample `json:"samples"`
}

type logSample struct {
	Timestamp string `json:"timestamp"`
	Pod       string `json:"pod,omitempty"`
	Container string `json:"container,omitempty"`
	Line      string `json:"line"`
}

var (
	logUUIDPattern     = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	logIPPattern       = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	logHexPattern      = regexp.MustCompile(`\b0x[0-9a-fA-F]+\b`)
	logDurationPattern = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h)\b`)
	logNumberPattern   = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
	logSpacesPattern   = regexp.MustCompile(`\s+`)
)

func aggregateLogPatterns(result obs.LogsResult, pattern string) logPatternResult {
	pattern = strings.TrimSpace(pattern)
	groups := make(map[string]*logPattern)
	matched := 0
	for _, entry := range result.Entries {
		normalized := normalizeLogLine(entry.Line)
		if pattern != "" && normalized != pattern {
			continue
		}
		matched++
		group, found := groups[normalized]
		if !found {
			group = &logPattern{
				Pattern:   normalized,
				FirstSeen: entry.Timestamp.UTC(),
				LastSeen:  entry.Timestamp.UTC(),
				Samples:   make([]logSample, 0, logPatternSampleLimit),
			}
			groups[normalized] = group
		}
		group.Count++
		if entry.Timestamp.Before(group.FirstSeen) {
			group.FirstSeen = entry.Timestamp.UTC()
		}
		if entry.Timestamp.After(group.LastSeen) {
			group.LastSeen = entry.Timestamp.UTC()
		}
		if len(group.Samples) < logPatternSampleLimit {
			group.Samples = append(group.Samples, logSample{
				Timestamp: entry.Timestamp.UTC().Format(time.RFC3339),
				Pod:       entry.Pod,
				Container: entry.Container,
				Line:      truncateLogLine(entry.Line, 500),
			})
		}
	}
	patterns := make([]logPattern, 0, len(groups))
	for _, group := range groups {
		patterns = append(patterns, *group)
	}
	sort.SliceStable(patterns, func(i, j int) bool {
		if patterns[i].Count != patterns[j].Count {
			return patterns[i].Count > patterns[j].Count
		}
		return patterns[i].Pattern < patterns[j].Pattern
	})
	totalPatterns := len(patterns)
	truncated := totalPatterns > maxLogPatterns || result.Truncated
	if totalPatterns > maxLogPatterns {
		patterns = patterns[:maxLogPatterns]
	}
	return logPatternResult{
		Query:        result.Query,
		From:         result.From,
		To:           result.To,
		TotalEntries: matched,
		PatternCount: totalPatterns,
		Truncated:    truncated,
		Patterns:     patterns,
	}
}

func normalizeLogLine(line string) string {
	normalized := strings.ToLower(strings.TrimSpace(line))
	normalized = logUUIDPattern.ReplaceAllString(normalized, "<id>")
	normalized = logIPPattern.ReplaceAllString(normalized, "<ip>")
	normalized = logHexPattern.ReplaceAllString(normalized, "<hex>")
	normalized = logDurationPattern.ReplaceAllString(normalized, "<dur>")
	normalized = logNumberPattern.ReplaceAllString(normalized, "<n>")
	normalized = logSpacesPattern.ReplaceAllString(normalized, " ")
	return truncateLogLine(normalized, 220)
}

func truncateLogLine(line string, limit int) string {
	runes := []rune(strings.TrimSpace(line))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…[截断]"
}
