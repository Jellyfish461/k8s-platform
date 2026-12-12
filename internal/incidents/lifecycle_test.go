package incidents

import "testing"

func TestIncidentLifecycleOwner(t *testing.T) {
	rows := []struct {
		from       string
		to         string
		want       bool
		signalOpen bool
	}{
		{from: StatusOpen, to: StatusDiagnosed, want: true, signalOpen: true},
		{from: StatusOpen, to: StatusClosed, want: true, signalOpen: true},
		{from: StatusDiagnosed, to: StatusClosed, want: true, signalOpen: true},
		{from: StatusDiagnosed, to: StatusDiagnosed, signalOpen: true},
		{from: StatusClosed, to: StatusDiagnosed, signalOpen: false},
		{from: StatusClosed, to: StatusClosed, signalOpen: false},
	}
	for _, row := range rows {
		if CanTransition(row.from, row.to) != row.want {
			t.Fatalf("CanTransition(%s, %s) mismatch", row.from, row.to)
		}
		if CanReceiveSignal(row.from) != row.signalOpen {
			t.Fatalf("CanReceiveSignal(%s) mismatch", row.from)
		}
	}
}
