package middleware

import (
	"fmt"

	"k8s-platform/internal/store"
)

func inspectionCheck(
	key, name, metric, status, summary, detail string,
	observed float64,
	threshold float64,
	unit string,
	details map[string]any,
) store.InspectionCheck {
	return store.InspectionCheck{
		Key:       key,
		Name:      name,
		Status:    status,
		Summary:   summary,
		Detail:    detail,
		Metric:    metric,
		Observed:  &observed,
		Threshold: &threshold,
		Unit:      unit,
		Details:   details,
	}
}

func thresholdDecision(observed float64, threshold store.InspectionThreshold, unit, label string) (string, string) {
	value := formatObserved(observed, unit)
	switch {
	case observed >= threshold.Crit && threshold.Crit > 0:
		return "crit", fmt.Sprintf("%s %s，达到 crit 阈值 %.0f", label, value, threshold.Crit)
	case observed >= threshold.Warn && threshold.Warn > 0:
		return "warn", fmt.Sprintf("%s %s，超过 warn 阈值 %.0f", label, value, threshold.Warn)
	default:
		return "ok", fmt.Sprintf("%s %s", label, value)
	}
}

func formatObserved(value float64, unit string) string {
	if unit == "%" {
		return fmt.Sprintf("%.1f%%", value)
	}
	return fmt.Sprintf("%.0f%s", value, unit)
}
