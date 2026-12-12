package convergence

import (
	"testing"

	"k8s-platform/internal/store"
)

func TestSubmittedSignalTypesCarryOneKind(t *testing.T) {
	alert := NewAlertSignal(store.AlertInput{Kind: "ignored"})
	event := NewEventSignal(store.AlertInput{Kind: "ignored", Source: "ignored"})
	finding := NewFindingSignal(store.AlertInput{Kind: "ignored", Source: "ignored"})

	for _, signal := range []SubmittedSignal{alert, event, finding} {
		input := signal.AlertInput()
		switch signal.Kind() {
		case SignalAlert:
			if input.Kind != "alert" || input.Source != "alertmanager" {
				t.Fatalf("alert envelope = %+v", input)
			}
		case SignalEvent:
			if input.Kind != "event" || input.Source != "kubernetes" {
				t.Fatalf("event envelope = %+v", input)
			}
		case SignalFinding:
			if input.Kind != "finding" || input.Source != "inspection" {
				t.Fatalf("finding envelope = %+v", input)
			}
		default:
			t.Fatalf("unexpected signal kind %q", signal.Kind())
		}
	}
}
