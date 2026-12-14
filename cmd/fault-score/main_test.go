package main

import "testing"

func TestAppendError(t *testing.T) {
	if got := appendError("", "trigger inspections: 500"); got != "trigger inspections: 500" {
		t.Fatalf("appendError empty = %q", got)
	}
	if got := appendError("trigger inspections: 500", "agent run: timeout"); got != "trigger inspections: 500; agent run: timeout" {
		t.Fatalf("appendError = %q", got)
	}
}
