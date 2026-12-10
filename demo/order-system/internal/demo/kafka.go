package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/segmentio/kafka-go"
)

type EventProducer interface {
	Produce(ctx context.Context, event OrderCreatedEvent) error
	Ping(ctx context.Context) error
}

type KafkaProducer struct {
	writer  *kafka.Writer
	brokers []string
	topic   string
}

func NewKafkaProducer(brokers []string, topic string) *KafkaProducer {
	return &KafkaProducer{
		writer: &kafka.Writer{
			Addr:         kafka.TCP(brokers...),
			Topic:        topic,
			Balancer:     &kafka.Hash{},
			RequiredAcks: kafka.RequireOne,
			BatchTimeout: 10 * time.Millisecond,
		},
		brokers: brokers,
		topic:   topic,
	}
}

func (producer *KafkaProducer) Produce(ctx context.Context, event OrderCreatedEvent) error {
	value, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode order event: %w", err)
	}
	err = producer.writer.WriteMessages(ctx, kafka.Message{
		Key:   []byte(event.ID),
		Value: value,
	})
	if err != nil {
		return fmt.Errorf("publish order event: %w", err)
	}
	return nil
}

func (producer *KafkaProducer) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	connection, err := kafka.DialContext(ctx, "tcp", producer.brokers[0])
	if err != nil {
		return fmt.Errorf("connect kafka: %w", err)
	}
	defer connection.Close()
	return nil
}

func (producer *KafkaProducer) Close() error {
	return producer.writer.Close()
}
