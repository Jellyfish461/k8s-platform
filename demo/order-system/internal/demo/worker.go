package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
)

var ErrMalformedEvent = errors.New("malformed order event")

type MessageReader interface {
	FetchMessage(ctx context.Context) (kafka.Message, error)
	CommitMessages(ctx context.Context, messages ...kafka.Message) error
	Lag() int64
	Close() error
}

type WorkerMetrics struct {
	MessagesProcessed  *prometheus.CounterVec
	ConsumerErrors     prometheus.Counter
	DBErrorsTotal      prometheus.Counter
	ConsumerLag        prometheus.Gauge
	ConsumerLagSeconds prometheus.Gauge
}

func NewWorkerMetrics(registerer prometheus.Registerer) *WorkerMetrics {
	metrics := &WorkerMetrics{
		MessagesProcessed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "order_worker_messages_processed_total",
			Help: "Order events processed by result.",
		}, []string{"result"}),
		ConsumerErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "order_worker_consumer_errors_total",
			Help: "Kafka consumer errors.",
		}),
		DBErrorsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "order_db_errors_total",
			Help: "MySQL errors in order-worker.",
		}),
		ConsumerLag: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "order_worker_consumer_lag_messages",
			Help: "Messages remaining in the consumer partition after the last fetch.",
		}),
		ConsumerLagSeconds: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "order_worker_consumer_lag_seconds",
			Help: "Event age when the order event was consumed.",
		}),
	}
	if registerer != nil {
		registerer.MustRegister(
			metrics.MessagesProcessed,
			metrics.ConsumerErrors,
			metrics.DBErrorsTotal,
			metrics.ConsumerLag,
			metrics.ConsumerLagSeconds,
		)
	}
	return metrics
}

type OrderWorker struct {
	reader  MessageReader
	sink    OrderSink
	metrics *WorkerMetrics
	logger  *slog.Logger
}

func NewOrderWorker(
	reader MessageReader,
	sink OrderSink,
	metrics *WorkerMetrics,
	logger *slog.Logger,
) *OrderWorker {
	if logger == nil {
		logger = slog.Default()
	}
	return &OrderWorker{reader: reader, sink: sink, metrics: metrics, logger: logger}
}

func (worker *OrderWorker) Run(ctx context.Context) error {
	for {
		message, err := worker.reader.FetchMessage(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			worker.metrics.ConsumerErrors.Inc()
			worker.logger.Error("fetch kafka message", "error", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}

		worker.metrics.ConsumerLag.Set(float64(worker.reader.Lag()))
		err = worker.handle(ctx, message.Value)
		if errors.Is(err, ErrMalformedEvent) {
			worker.logger.Error("malformed kafka message", "error", err)
			err = worker.reader.CommitMessages(ctx, message)
			if err != nil {
				worker.metrics.ConsumerErrors.Inc()
				return fmt.Errorf("commit malformed message: %w", err)
			}
			continue
		}
		if err != nil {
			worker.logger.Error("process kafka message", "error", err)
			continue
		}

		if err := worker.reader.CommitMessages(ctx, message); err != nil {
			worker.metrics.ConsumerErrors.Inc()
			return fmt.Errorf("commit kafka message: %w", err)
		}
	}
}

func (worker *OrderWorker) handle(ctx context.Context, value []byte) error {
	var event OrderCreatedEvent
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&event); err != nil || event.ID == "" || event.ProductID == "" ||
		event.Quantity <= 0 || event.UnitPriceCents <= 0 {
		return ErrMalformedEvent
	}

	worker.metrics.ConsumerLagSeconds.Set(max(0, time.Since(event.CreatedAt).Seconds()))
	inserted, err := worker.sink.Insert(ctx, event)
	if err != nil {
		worker.metrics.DBErrorsTotal.Inc()
		return err
	}
	result := "inserted"
	if !inserted {
		result = "duplicate"
	}
	worker.metrics.MessagesProcessed.WithLabelValues(result).Inc()
	return nil
}

func (worker *OrderWorker) Close() error {
	return worker.reader.Close()
}
