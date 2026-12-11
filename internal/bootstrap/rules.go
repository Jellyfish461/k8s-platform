package bootstrap

import (
	"context"
	"fmt"
	"os"

	"k8s-platform/internal/rules"
	"k8s-platform/internal/store"
	"k8s-platform/internal/suppression"
)

func SeedRules(
	ctx context.Context,
	repository *store.Postgres,
	diagnosisDir, suppressionDir string,
) (int, int, error) {
	ruleService := rules.NewService(repository, repository, repository)
	suppressionService := suppression.NewService(repository, repository, repository)
	return SeedRulesWithServices(ctx, ruleService, suppressionService, diagnosisDir, suppressionDir)
}

func SeedRulesWithServices(
	ctx context.Context,
	ruleService *rules.Service,
	suppressionService *suppression.Service,
	diagnosisDir, suppressionDir string,
) (int, int, error) {
	diagnosisCount, err := ruleService.Seed(ctx, rules.BuiltinDiagnosisFS())
	if err != nil {
		return 0, 0, fmt.Errorf("seed built-in diagnosis rules: %w", err)
	}
	if diagnosisDir != "" {
		externalRules, err := ruleService.Seed(ctx, os.DirFS(diagnosisDir))
		if err != nil {
			return 0, 0, fmt.Errorf("seed diagnosis rules from %s: %w", diagnosisDir, err)
		}
		diagnosisCount += externalRules
	}

	suppressionCount, err := suppressionService.Seed(ctx, suppression.BuiltinRulesFS())
	if err != nil {
		return 0, 0, fmt.Errorf("seed built-in suppression rules: %w", err)
	}
	if suppressionDir != "" {
		externalRules, err := suppressionService.Seed(ctx, os.DirFS(suppressionDir))
		if err != nil {
			return 0, 0, fmt.Errorf("seed suppression rules from %s: %w", suppressionDir, err)
		}
		suppressionCount += externalRules
	}
	return diagnosisCount, suppressionCount, nil
}
