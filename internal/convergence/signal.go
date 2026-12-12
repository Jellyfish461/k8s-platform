package convergence

import (
	"context"
	"fmt"

	"k8s-platform/internal/store"
)

type SignalKind string

const (
	SignalAlert   SignalKind = "alert"
	SignalEvent   SignalKind = "event"
	SignalFinding SignalKind = "finding"
)

type SubmittedSignal interface {
	Kind() SignalKind
	AlertInput() store.AlertInput
}

type AlertSignal struct{ alert store.AlertInput }
type EventSignal struct{ alert store.AlertInput }
type FindingSignal struct{ alert store.AlertInput }

func (signal AlertSignal) Kind() SignalKind   { return SignalAlert }
func (signal EventSignal) Kind() SignalKind   { return SignalEvent }
func (signal FindingSignal) Kind() SignalKind { return SignalFinding }

func (signal AlertSignal) AlertInput() store.AlertInput {
	input := signal.alert
	input.Kind = string(SignalAlert)
	if input.Source == "" {
		input.Source = "alertmanager"
	}
	return input
}

func (signal EventSignal) AlertInput() store.AlertInput {
	input := signal.alert
	input.Kind = string(SignalEvent)
	input.Source = "kubernetes"
	return input
}

func (signal FindingSignal) AlertInput() store.AlertInput {
	input := signal.alert
	input.Kind = string(SignalFinding)
	input.Source = "inspection"
	return input
}

func NewAlertSignal(input store.AlertInput) AlertSignal {
	return AlertSignal{alert: input}
}

func NewEventSignal(input store.AlertInput) EventSignal {
	return EventSignal{alert: input}
}

func NewFindingSignal(input store.AlertInput) FindingSignal {
	return FindingSignal{alert: input}
}

func (s *Service) SubmitFinding(ctx context.Context, signal FindingSignal) (store.AlertIngest, error) {
	return s.SubmitSignal(ctx, signal)
}

func (s *Service) SubmitEvent(ctx context.Context, signal EventSignal) (store.AlertIngest, error) {
	return s.SubmitSignal(ctx, signal)
}

func (s *Service) SubmitSignal(ctx context.Context, signal SubmittedSignal) (store.AlertIngest, error) {
	switch typed := signal.(type) {
	case AlertSignal:
		return s.submitAlert(ctx, typed.AlertInput())
	case EventSignal:
		return s.submitEvent(ctx, typed.AlertInput())
	case FindingSignal:
		input := typed.AlertInput()
		input.Severity = s.cfg.NormalizeSeverity(input.Severity)
		return s.submitAlert(ctx, input)
	default:
		return store.AlertIngest{}, fmt.Errorf("unsupported submitted signal kind %q", signal.Kind())
	}
}
