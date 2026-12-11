package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"k8s-platform/internal/rules"
	"k8s-platform/internal/store"
	"k8s-platform/internal/suppression"
	"k8s-platform/internal/teststore"
)

func TestSeedRulesWithServicesLoadsBuiltinsAndExternalDirs(t *testing.T) {
	ctx := context.Background()
	repository := teststore.Repository(t)
	ruleService := rules.NewService(repository, repository, repository)
	suppressionService := suppression.NewService(repository, repository, repository)

	diagnosisDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(diagnosisDir, "external.yaml"), []byte(`id: bootstrap-external-diagnosis
name: External diagnosis
match:
  alertname: BootstrapExternal
cause: external
confidence: 0.5
summary: external diagnosis
steps: []
remediation: []
`), 0600); err != nil {
		t.Fatalf("write diagnosis rule: %v", err)
	}
	suppressionDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(suppressionDir, "external.yaml"), []byte(`id: bootstrap-external-suppression
name: External suppression
trigger:
  alertname: [BootstrapUpstream]
target:
  all:
    - kind: [alert]
    - alertname_prefix: [BootstrapDownstream]
scope: node
reason: external suppression
`), 0600); err != nil {
		t.Fatalf("write suppression rule: %v", err)
	}

	diagnosisCount, suppressionCount, err := SeedRulesWithServices(
		ctx,
		ruleService,
		suppressionService,
		diagnosisDir,
		suppressionDir,
	)
	if err != nil {
		t.Fatalf("seed rules: %v", err)
	}
	if diagnosisCount == 0 || suppressionCount != 3 {
		t.Fatalf("seeded rules = diagnosis %d, suppression %d", diagnosisCount, suppressionCount)
	}
	rules, err := repository.ListRules(ctx)
	if err != nil {
		t.Fatalf("list diagnosis rules: %v", err)
	}
	suppressionRules, err := repository.ListSuppressionRules(ctx)
	if err != nil {
		t.Fatalf("list suppression rules: %v", err)
	}
	if !containsRuleID(rules, "bootstrap-external-diagnosis") || !containsSuppressionRuleID(suppressionRules, "bootstrap-external-suppression") {
		t.Fatalf("external rules missing: diagnosis=%+v suppression=%+v", rules, suppressionRules)
	}
}

func containsRuleID(rules []store.RuleRecord, id string) bool {
	for _, rule := range rules {
		if rule.ID == id {
			return true
		}
	}
	return false
}

func containsSuppressionRuleID(rules []store.SuppressionRuleRecord, id string) bool {
	for _, rule := range rules {
		if rule.ID == id {
			return true
		}
	}
	return false
}
