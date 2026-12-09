package store

import "testing"

func TestNextEventCount(t *testing.T) {
	tests := []struct {
		name             string
		existingCount    int
		existingRawCount int
		existingRawRef   string
		rawRef           string
		rawCount         int
		wantCount        int
		wantRawCount     int
	}{
		{
			name:             "same event object catches up to cumulative count",
			existingCount:    1,
			existingRawCount: 1,
			existingRawRef:   "event-a",
			rawRef:           "event-a",
			rawCount:         3,
			wantCount:        3,
			wantRawCount:     3,
		},
		{
			name:             "same event object only adds new occurrences",
			existingCount:    3,
			existingRawCount: 3,
			existingRawRef:   "event-a",
			rawRef:           "event-a",
			rawCount:         5,
			wantCount:        5,
			wantRawCount:     5,
		},
		{
			name:             "replacement event object starts a new count",
			existingCount:    4,
			existingRawCount: 4,
			existingRawRef:   "event-a",
			rawRef:           "event-b",
			rawCount:         1,
			wantCount:        5,
			wantRawCount:     1,
		},
		{
			name:             "replacement object continues counting from its own baseline",
			existingCount:    5,
			existingRawCount: 1,
			existingRawRef:   "event-b",
			rawRef:           "event-b",
			rawCount:         2,
			wantCount:        6,
			wantRawCount:     2,
		},
		{
			name:             "missing raw ref keeps the larger count",
			existingCount:    4,
			existingRawCount: 4,
			existingRawRef:   "event-a",
			rawRef:           "",
			rawCount:         2,
			wantCount:        4,
			wantRawCount:     4,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			count, rawCount := nextEventCount(
				test.existingCount,
				test.existingRawCount,
				test.existingRawRef,
				test.rawRef,
				test.rawCount,
			)
			if count != test.wantCount || rawCount != test.wantRawCount {
				t.Fatalf("nextEventCount() = (%d, %d), want (%d, %d)", count, rawCount, test.wantCount, test.wantRawCount)
			}
		})
	}
}
