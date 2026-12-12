package store

import (
	"fmt"

	"k8s-platform/internal/incidents"
)

const (
	SignalAlert    = "alert"
	SignalEvent    = "event"
	SignalFinding  = "finding"
	SignalActive   = "active"
	SignalResolved = "resolved"
)

func validateSignalKind(kind, wanted string) error {
	if kind != wanted {
		return fmt.Errorf("%w: got signal kind %q, want %q", ErrConflict, kind, wanted)
	}
	return nil
}

func validateSubmittedSignalKind(kind string) error {
	switch kind {
	case SignalAlert, SignalEvent, SignalFinding:
		return nil
	default:
		return fmt.Errorf("%w: unknown signal kind %q", ErrConflict, kind)
	}
}

func incidentOpenPredicate(alias string) string {
	if alias != "" {
		alias += "."
	}
	return alias + `status IN ('` + incidents.StatusOpen + `', '` + incidents.StatusDiagnosed + `')
		AND ` + alias + `sealed_at IS NULL
		AND ` + alias + `closed_at IS NULL`
}
