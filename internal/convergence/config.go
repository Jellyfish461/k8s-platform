package convergence

import (
	"fmt"
	"strings"
	"time"
)

const (
	DefaultDedupWindow = 5 * time.Minute
	DefaultGroupWindow = 3 * time.Minute
	DefaultSealWindow  = 10 * time.Minute
)

var canonicalSeverities = []string{"info", "warning", "critical"}

type Config struct {
	DedupWindow     time.Duration
	GroupWindow     time.Duration
	SealWindow      time.Duration
	SeverityMap     map[string]string
	SeverityOrder   []string
	DefaultSeverity string
}

func DefaultConfig() Config {
	return Config{
		DedupWindow: DefaultDedupWindow,
		GroupWindow: DefaultGroupWindow,
		SealWindow:  DefaultSealWindow,
		SeverityMap: map[string]string{
			"critical":    "critical",
			"crit":        "critical",
			"page":        "critical",
			"warning":     "warning",
			"warn":        "warning",
			"info":        "info",
			"information": "info",
		},
		SeverityOrder:   []string{"critical", "warning", "info"},
		DefaultSeverity: "warning",
	}
}

func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := DefaultConfig()

	var err error
	if cfg.DedupWindow, err = durationEnv(getenv, "PLATFORM_CONVERGENCE_DEDUP_WINDOW", cfg.DedupWindow); err != nil {
		return Config{}, err
	}
	if cfg.GroupWindow, err = durationEnv(getenv, "PLATFORM_CONVERGENCE_GROUP_WINDOW", cfg.GroupWindow); err != nil {
		return Config{}, err
	}
	if cfg.SealWindow, err = durationEnv(getenv, "PLATFORM_CONVERGENCE_SEAL_WINDOW", cfg.SealWindow); err != nil {
		return Config{}, err
	}
	if raw := strings.TrimSpace(getenv("PLATFORM_CONVERGENCE_SEVERITY_MAP")); raw != "" {
		if cfg.SeverityMap, err = parseSeverityMap(raw); err != nil {
			return Config{}, err
		}
	}
	if raw := strings.TrimSpace(getenv("PLATFORM_CONVERGENCE_SEVERITY_ORDER")); raw != "" {
		if cfg.SeverityOrder, err = parseSeverityOrder(raw); err != nil {
			return Config{}, err
		}
	}
	if raw := strings.TrimSpace(getenv("PLATFORM_CONVERGENCE_DEFAULT_SEVERITY")); raw != "" {
		cfg.DefaultSeverity = strings.ToLower(raw)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	switch {
	case c.DedupWindow <= 0:
		return fmt.Errorf("convergence dedup window must be positive")
	case c.GroupWindow <= 0:
		return fmt.Errorf("convergence group window must be positive")
	case c.SealWindow <= 0:
		return fmt.Errorf("convergence seal window must be positive")
	}
	if len(c.SeverityOrder) != len(canonicalSeverities) {
		return fmt.Errorf("convergence severity order must contain %d levels", len(canonicalSeverities))
	}
	seen := map[string]bool{}
	for _, severity := range c.SeverityOrder {
		if !isCanonicalSeverity(severity) {
			return fmt.Errorf("unknown severity %q in convergence severity order", severity)
		}
		if seen[severity] {
			return fmt.Errorf("duplicate severity %q in convergence severity order", severity)
		}
		seen[severity] = true
	}
	if !isCanonicalSeverity(c.DefaultSeverity) {
		return fmt.Errorf("invalid convergence default severity %q", c.DefaultSeverity)
	}
	for alias, severity := range c.SeverityMap {
		if strings.TrimSpace(alias) == "" {
			return fmt.Errorf("convergence severity map contains an empty alias")
		}
		if !isCanonicalSeverity(severity) {
			return fmt.Errorf("unknown severity %q for alias %q", severity, alias)
		}
	}
	return nil
}

func (c Config) NormalizeSeverity(raw string) string {
	severity := strings.ToLower(strings.TrimSpace(raw))
	if isCanonicalSeverity(severity) {
		return severity
	}
	if mapped, ok := c.SeverityMap[severity]; ok {
		return mapped
	}
	return c.DefaultSeverity
}

func (c Config) MaxSeverity(values ...string) string {
	rank := c.severityRanks()
	best := ""
	bestRank := len(c.SeverityOrder)
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		severity := c.NormalizeSeverity(value)
		if rank[severity] < bestRank {
			best = severity
			bestRank = rank[severity]
		}
	}
	if best == "" {
		return c.DefaultSeverity
	}
	return best
}

func (c Config) DedupActive(windowStart, now time.Time) bool {
	return !windowStart.IsZero() && now.Before(windowStart.Add(c.DedupWindow))
}

func (c Config) GroupActive(lastSignalAt, now time.Time) bool {
	return !lastSignalAt.IsZero() && now.Before(lastSignalAt.Add(c.GroupWindow))
}

func (c Config) severityRanks() map[string]int {
	rank := make(map[string]int, len(c.SeverityOrder))
	for index, severity := range c.SeverityOrder {
		rank[severity] = index
	}
	return rank
}

func GroupKey(targetID, namespace, workload, node, fallback string) string {
	targetID = strings.TrimSpace(targetID)
	namespace = strings.TrimSpace(namespace)
	workload = strings.TrimSpace(workload)
	node = strings.TrimSpace(node)
	fallback = strings.TrimSpace(fallback)

	scope := unscopedGroupKey(namespace, workload, node, fallback)
	if targetID == "" {
		return "unscoped|" + scope
	}
	return targetID + "|" + scope
}

func unscopedGroupKey(namespace, workload, node, fallback string) string {
	switch {
	case namespace != "" && workload != "":
		return namespace + "/" + workload
	case namespace != "" && node != "":
		return namespace + "/node:" + node
	case namespace != "":
		return namespace
	case workload != "":
		return "workload:" + workload
	case node != "":
		return "node:" + node
	case fallback != "":
		return fallback
	default:
		return "scope"
	}
}

func ScopedFingerprint(targetID, fingerprint string) string {
	fingerprint = strings.TrimSpace(fingerprint)
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return fingerprint
	}
	return targetID + ":" + fingerprint
}

func isCanonicalSeverity(value string) bool {
	for _, severity := range canonicalSeverities {
		if value == severity {
			return true
		}
	}
	return false
}

func durationEnv(getenv func(string) string, key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return value, nil
}

func parseSeverityMap(raw string) (map[string]string, error) {
	result := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid severity mapping %q, want alias=level", pair)
		}
		alias := strings.ToLower(strings.TrimSpace(parts[0]))
		severity := strings.ToLower(strings.TrimSpace(parts[1]))
		if alias == "" || !isCanonicalSeverity(severity) {
			return nil, fmt.Errorf("invalid severity mapping %q", pair)
		}
		result[alias] = severity
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("severity mapping must not be empty")
	}
	return result, nil
}

func parseSeverityOrder(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	order := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		severity := strings.ToLower(strings.TrimSpace(part))
		if severity == "" {
			continue
		}
		if !isCanonicalSeverity(severity) {
			return nil, fmt.Errorf("invalid severity %q in severity order", severity)
		}
		if seen[severity] {
			return nil, fmt.Errorf("duplicate severity %q in severity order", severity)
		}
		seen[severity] = true
		order = append(order, severity)
	}
	if len(order) != len(canonicalSeverities) {
		return nil, fmt.Errorf("severity order must contain %v", canonicalSeverities)
	}
	return order, nil
}
