package e2e

import (
	"context"

	"k8s-platform/internal/store"
)

type strictInspector struct {
	checks func() ([]store.InspectionCheck, error)
}

func (inspector strictInspector) Inspect(
	context.Context,
	store.Target,
	func(string) store.InspectionThreshold,
) ([]store.InspectionCheck, map[string]any, error) {
	checks, err := inspector.checks()
	if err != nil {
		return nil, nil, err
	}
	return checks, map[string]any{}, nil
}
