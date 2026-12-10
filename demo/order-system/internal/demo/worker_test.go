package demo

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
)

type fakeSink struct {
	events  []OrderCreatedEvent
	failOne bool
}

func (sink *fakeSink) Insert(_ context.Context, event OrderCreatedEvent) (bool, error) {
	if sink.failOne {
		sink.failOne = false
		return false, errors.New("insert failed")
	}
	sink.events = append(sink.events, event)
	return true, nil
}

func (sink *fakeSink) Ping(context.Context) error {
	return nil
}

type fakeReader struct {
	messages []kafka.Message
}

func (reader *fakeReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	if len(reader.messages) == 0 {
		<-ctx.Done()
		return kafka.Message{}, ctx.Err()
	}
	message := reader.messages[0]
	reader.messages = reader.messages[1:]
	return message, nil
}

func (reader *fakeReader) CommitMessages(context.Context, ...kafka.Message) error {
	return nil
}

func (reader *fakeReader) Lag() int64 {
	return int64(len(reader.messages))
}

func (reader *fakeReader) Close() error {
	return nil
}

func TestWorkerHandlesValidEvent(t *testing.T) {
	event := OrderCreatedEvent{
		ID:             "order-1",
		CustomerID:     "customer-1",
		ProductID:      "sku-book",
		Quantity:       1,
		UnitPriceCents: 1990,
		TotalCents:     1990,
		CreatedAt:      time.Now().Add(-2 * time.Second),
	}
	value, _ := json.Marshal(event)
	worker := NewOrderWorker(
		&fakeReader{},
		&fakeSink{},
		NewWorkerMetrics(prometheus.NewRegistry()),
		slog.New(slog.DiscardHandler),
	)
	if err := worker.handle(context.Background(), value); err != nil {
		t.Fatalf("handle() error = %v", err)
	}
}

func TestWorkerRejectsMalformedEvent(t *testing.T) {
	worker := NewOrderWorker(
		&fakeReader{},
		&fakeSink{},
		NewWorkerMetrics(prometheus.NewRegistry()),
		slog.New(slog.DiscardHandler),
	)
	if err := worker.handle(context.Background(), []byte(`{}`)); !errors.Is(err, ErrMalformedEvent) {
		t.Fatalf("handle() error = %v, want ErrMalformedEvent", err)
	}
}

func TestWorkerRunProcessesAndCommits(t *testing.T) {
	event := OrderCreatedEvent{
		ID:             "order-2",
		CustomerID:     "customer-2",
		ProductID:      "sku-pen",
		Quantity:       3,
		UnitPriceCents: 100,
		TotalCents:     300,
		CreatedAt:      time.Now().Add(-time.Second),
	}
	value, _ := json.Marshal(event)
	reader := &fakeReader{messages: []kafka.Message{{Value: value}}}
	sink := &fakeSink{}
	worker := NewOrderWorker(
		reader,
		sink,
		NewWorkerMetrics(prometheus.NewRegistry()),
		slog.New(slog.DiscardHandler),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := worker.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() error = %v", err)
	}
	if len(sink.events) != 1 || sink.events[0].ID != "order-2" {
		t.Fatalf("unexpected events: %#v", sink.events)
	}
}
