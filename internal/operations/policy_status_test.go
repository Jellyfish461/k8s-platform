package operations

import "testing"

func TestInitialStatusByEntry(t *testing.T) {
	tests := []struct {
		name    string
		entry   EntryKind
		auto    bool
		want    string
		wantErr bool
	}{
		{name: "read only executes", entry: EntryReadOnlyTool, want: StatusExecuting},
		{name: "approval waits", entry: EntryApproval, want: StatusPendingApproval},
		{name: "auto approval starts approved", entry: EntryAutoApproval, auto: true, want: StatusApproved},
		{name: "auto entry requires match", entry: EntryAutoApproval, wantErr: true},
		{name: "diagnose mode fails closed", entry: EntryDiagnoseMode, want: StatusFailed},
		{name: "unknown entry rejected", entry: EntryKind("webhook"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, err := InitialStatus(tt.entry, tt.auto)
			if (err != nil) != tt.wantErr {
				t.Fatalf("InitialStatus() error = %v, wantErr %v", err, tt.wantErr)
			}
			if status != tt.want {
				t.Fatalf("InitialStatus() = %q, want %q", status, tt.want)
			}
		})
	}
}

func TestEveryTransitionRowIsReachable(t *testing.T) {
	rows := [][2]string{
		{StatusPendingApproval, StatusApproved},
		{StatusPendingApproval, StatusRejected},
		{StatusApproved, StatusExecuting},
		{StatusExecuting, StatusSucceeded},
		{StatusExecuting, StatusFailed},
	}
	for _, row := range rows {
		if !CanTransition(row[0], row[1]) {
			t.Fatalf("transition %s -> %s is unreachable", row[0], row[1])
		}
	}
	for from := range transitions {
		for to := range transitions[from] {
			if !CanTransition(from, to) {
				t.Fatalf("transition table row %s -> %s is not reachable", from, to)
			}
		}
	}
}
