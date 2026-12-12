package store

import (
	"context"
	"testing"
	"time"
)

func TestOperationNotificationsAreNotDroppedWhileConsumerIsAbsent(t *testing.T) {
	ctx := context.Background()
	repository, _ := newPostgres(t)

	const notifications = 200
	for index := 0; index < notifications; index++ {
		if _, err := repository.db.ExecContext(ctx, `SELECT pg_notify('operations_updates', $1)`,
			"notification-under-backpressure"); err != nil {
			t.Fatalf("notify %d: %v", index, err)
		}
	}

	received := make(chan string, notifications)
	go func() {
		for id := range repository.OperationEvents() {
			received <- id
		}
		close(received)
	}()

	deadline := time.After(5 * time.Second)
	for count := 0; count < notifications; count++ {
		select {
		case <-deadline:
			t.Fatalf("received %d/%d operation notifications", count, notifications)
		case id := <-received:
			if id != "notification-under-backpressure" {
				t.Fatalf("notification payload = %q", id)
			}
		}
	}
}
