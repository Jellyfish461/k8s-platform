package inspection

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"k8s-platform/internal/store"
)

type Config struct {
	Schedule   string
	Retention  time.Duration
	Thresholds map[string]store.InspectionThreshold
}

func DefaultConfig() Config {
	return Config{
		Schedule:  "*/5 * * * *",
		Retention: 90 * 24 * time.Hour,
		Thresholds: map[string]store.InspectionThreshold{
			"redis.memory_used_ratio":           {Warn: 80, Crit: 90},
			"redis.connected_clients":           {Warn: 200, Crit: 500},
			"kafka.consumer_group_lag":          {Warn: 1000, Crit: 10000},
			"kafka.under_replicated_partitions": {Warn: 1, Crit: 3},
			"mysql.slow_query_count":            {Warn: 10, Crit: 50},
			"mysql.connected_threads":           {Warn: 150, Crit: 300},
			"nginx.config":                      {Warn: 0, Crit: 0},
			"cluster.nodes_not_ready":           {Warn: 1, Crit: 2},
			"cluster.pending_workloads":         {Warn: 1, Crit: 3},
			"cluster.crashloop_workloads":       {Warn: 1, Crit: 3},
			"cluster.pvc_used_percent":          {Warn: 80, Crit: 90},
			"cluster.certificate_expiry_days":   {Warn: 30, Crit: 7},
		},
	}
}

func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := DefaultConfig()
	if schedule := strings.TrimSpace(getenv("PLATFORM_INSPECTION_SCHEDULE")); schedule != "" {
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
		if _, err := parser.Parse(schedule); err != nil {
			return Config{}, fmt.Errorf("parse PLATFORM_INSPECTION_SCHEDULE: %w", err)
		}
		cfg.Schedule = schedule
	}

	if retention := strings.TrimSpace(getenv("PLATFORM_INSPECTION_RETENTION")); retention != "" {
		value, err := time.ParseDuration(retention)
		if err != nil {
			return Config{}, fmt.Errorf("parse PLATFORM_INSPECTION_RETENTION: %w", err)
		}
		if value < 24*time.Hour {
			return Config{}, fmt.Errorf("PLATFORM_INSPECTION_RETENTION must be at least 24h")
		}
		cfg.Retention = value
	}

	if raw := strings.TrimSpace(getenv("PLATFORM_INSPECTION_THRESHOLDS")); raw != "" {
		var overrides map[string]store.InspectionThreshold
		if err := json.Unmarshal([]byte(raw), &overrides); err != nil {
			return Config{}, fmt.Errorf("decode PLATFORM_INSPECTION_THRESHOLDS: %w", err)
		}
		for key, threshold := range overrides {
			if strings.TrimSpace(key) == "" {
				return Config{}, fmt.Errorf("PLATFORM_INSPECTION_THRESHOLDS contains an empty check key")
			}
			if threshold.Crit < threshold.Warn && !lowerIsWorse(key) {
				return Config{}, fmt.Errorf("threshold crit must be >= warn for %s", key)
			}
			cfg.Thresholds[key] = threshold
		}
	}
	return cfg, nil
}

func (c Config) Threshold(key string) store.InspectionThreshold {
	return c.Thresholds[key]
}

func lowerIsWorse(key string) bool {
	return strings.HasSuffix(strings.TrimSpace(key), "_expiry_days")
}
