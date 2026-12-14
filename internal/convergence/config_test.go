package convergence

import (
	"testing"
	"time"
)

func TestConfigDecisions(t *testing.T) {
	cfg := DefaultConfig()
	start := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		windowStart time.Time
		now         time.Time
		decision    func() bool
		want        bool
	}{
		{"dedup inside window", start, start.Add(4 * time.Minute), func() bool { return cfg.DedupActive(start, start.Add(4*time.Minute)) }, true},
		{"dedup at boundary", start, start.Add(5 * time.Minute), func() bool { return cfg.DedupActive(start, start.Add(5*time.Minute)) }, false},
		{"group inside window", start, start.Add(2 * time.Minute), func() bool { return cfg.GroupActive(start, start.Add(2*time.Minute)) }, true},
		{"group at boundary", start, start.Add(3 * time.Minute), func() bool { return cfg.GroupActive(start, start.Add(3*time.Minute)) }, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.decision(); got != test.want {
				t.Fatalf("decision = %v, want %v", got, test.want)
			}
		})
	}
}

func TestSeverityMapping(t *testing.T) {
	cfg := DefaultConfig()

	tests := []struct {
		raw  string
		want string
	}{
		{"critical", "critical"},
		{"crit", "critical"},
		{"PAGE", "critical"},
		{"warn", "warning"},
		{"information", "info"},
		{"unknown", "warning"},
		{"", "warning"},
	}
	for _, test := range tests {
		t.Run(test.raw, func(t *testing.T) {
			if got := cfg.NormalizeSeverity(test.raw); got != test.want {
				t.Fatalf("NormalizeSeverity(%q) = %q, want %q", test.raw, got, test.want)
			}
		})
	}

	if got := cfg.MaxSeverity("info", "warning", "critical"); got != "critical" {
		t.Fatalf("MaxSeverity = %q, want critical", got)
	}
	if got := cfg.MaxSeverity("info", "warning"); got != "warning" {
		t.Fatalf("MaxSeverity = %q, want warning", got)
	}

	custom := DefaultConfig()
	custom.SeverityOrder = []string{"warning", "critical", "info"}
	if got := custom.MaxSeverity("info", "critical"); got != "critical" {
		t.Fatalf("custom MaxSeverity = %q, want critical", got)
	}
}

func TestGroupKey(t *testing.T) {
	tests := []struct {
		name      string
		target    string
		namespace string
		workload  string
		node      string
		fallback  string
		want      string
	}{
		{"namespace and workload", "tgt-a", "business", "checkout-api", "worker1", "PodCrashLoop", "tgt-a|business/checkout-api"},
		{"namespace and node", "tgt-a", "business", "", "worker1", "PodCrashLoop", "tgt-a|business/node:worker1"},
		{"namespace only", "tgt-a", "business", "", "", "PodCrashLoop", "tgt-a|business"},
		{"workload only", "tgt-a", "", "checkout-api", "", "PodCrashLoop", "tgt-a|workload:checkout-api"},
		{"node only", "tgt-a", "", "", "worker1", "PodCrashLoop", "tgt-a|node:worker1"},
		{"fallback", "tgt-a", "", "", "", "PodCrashLoop", "tgt-a|PodCrashLoop"},
		{"unscoped", "", "", "", "", "", "unscoped|scope"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := GroupKey(test.target, test.namespace, test.workload, test.node, test.fallback); got != test.want {
				t.Fatalf("GroupKey = %q, want %q", got, test.want)
			}
		})
	}
}

func TestGroupKeySeparatesClusters(t *testing.T) {
	left := GroupKey("tgt-a", "business", "checkout-api", "worker1", "PodCrashLoop")
	right := GroupKey("tgt-b", "business", "checkout-api", "worker1", "PodCrashLoop")
	if left == right {
		t.Fatalf("group keys collide across clusters: %q", left)
	}
	if ScopedFingerprint("tgt-a", "fp-1") == ScopedFingerprint("tgt-b", "fp-1") {
		t.Fatal("fingerprints collide across clusters")
	}
}

func TestLoadConfig(t *testing.T) {
	env := map[string]string{
		"PLATFORM_CONVERGENCE_DEDUP_WINDOW":     "10s",
		"PLATFORM_CONVERGENCE_GROUP_WINDOW":     "20s",
		"PLATFORM_CONVERGENCE_SEAL_WINDOW":      "30s",
		"PLATFORM_CONVERGENCE_SEVERITY_MAP":     "fatal=critical,notice=info",
		"PLATFORM_CONVERGENCE_SEVERITY_ORDER":   "warning,critical,info",
		"PLATFORM_CONVERGENCE_DEFAULT_SEVERITY": "info",
	}
	cfg, err := LoadConfig(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.DedupWindow != 10*time.Second || cfg.GroupWindow != 20*time.Second || cfg.SealWindow != 30*time.Second {
		t.Fatalf("unexpected windows: %+v", cfg)
	}
	if got := cfg.NormalizeSeverity("fatal"); got != "critical" {
		t.Fatalf("fatal severity = %q, want critical", got)
	}
	if got := cfg.NormalizeSeverity("unknown"); got != "info" {
		t.Fatalf("default severity = %q, want info", got)
	}
	if got := cfg.MaxSeverity("info", "warning"); got != "warning" {
		t.Fatalf("custom order MaxSeverity = %q, want warning", got)
	}
}
