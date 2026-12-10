package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/segmentio/kafka-go"

	"github.com/jellyfish461/k8s-platform/demo/order-system/internal/demo"
)

var seedProducts = []demo.Product{
	{ID: "sku-book", Name: "Cloud Native Book", PriceCents: 1990},
	{ID: "sku-pen", Name: "Precision Pen", PriceCents: 250},
	{ID: "sku-cup", Name: "Operator Mug", PriceCents: 1200},
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("init exited", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	password, err := demo.RequiredEnv("ORDER_MYSQL_PASSWORD")
	if err != nil {
		return err
	}
	broker, err := demo.RequiredEnv("ORDER_KAFKA_BROKER")
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := initializeMySQL(ctx, logger, password); err != nil {
		return err
	}
	return initializeTopic(ctx, logger, broker)
}

func mysqlConfig(password string) *mysql.Config {
	config := mysql.NewConfig()
	config.User = demo.StringEnv("ORDER_MYSQL_USER", "platform")
	config.Passwd = password
	config.Net = "tcp"
	config.Addr = demo.StringEnv("ORDER_MYSQL_ADDR", "mysql.middleware.svc.cluster.local:3306")
	config.DBName = demo.StringEnv("ORDER_MYSQL_DATABASE", "platform")
	config.Timeout = 5 * time.Second
	config.ReadTimeout = 10 * time.Second
	config.WriteTimeout = 10 * time.Second
	config.AllowNativePasswords = true
	return config
}

func initializeMySQL(ctx context.Context, logger *slog.Logger, password string) error {
	database, err := sql.Open("mysql", mysqlConfig(password).FormatDSN())
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.PingContext(ctx); err != nil {
		return fmt.Errorf("connect mysql: %w", err)
	}

	statements := []string{
		`CREATE TABLE IF NOT EXISTS products (
    id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(128) NOT NULL,
    price_cents BIGINT NOT NULL
) ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS orders (
    id CHAR(36) PRIMARY KEY,
    customer_id VARCHAR(128) NOT NULL,
    product_id VARCHAR(64) NOT NULL,
    quantity INT NOT NULL,
    unit_price_cents BIGINT NOT NULL,
    total_cents BIGINT NOT NULL,
    status VARCHAR(32) NOT NULL,
    created_at DATETIME(3) NOT NULL,
    processed_at DATETIME(3) NULL,
    INDEX idx_orders_created_at (created_at),
    INDEX idx_orders_product_id (product_id)
) ENGINE=InnoDB`,
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("initialize schema: %w", err)
		}
	}

	for _, product := range seedProducts {
		_, err := database.ExecContext(
			ctx,
			`INSERT INTO products (id, name, price_cents) VALUES (?, ?, ?)
             ON DUPLICATE KEY UPDATE name = VALUES(name), price_cents = VALUES(price_cents)`,
			product.ID,
			product.Name,
			product.PriceCents,
		)
		if err != nil {
			return fmt.Errorf("seed product %s: %w", product.ID, err)
		}
	}
	logger.Info("mysql schema ready")
	return nil
}

func initializeTopic(ctx context.Context, logger *slog.Logger, broker string) error {
	topic := demo.StringEnv("ORDER_KAFKA_TOPIC", "order-created")
	retention, err := demo.DurationEnv("ORDER_KAFKA_RETENTION", 24*time.Hour)
	if err != nil {
		return err
	}
	connection, err := kafka.DialContext(ctx, "tcp", broker)
	if err != nil {
		return fmt.Errorf("connect kafka: %w", err)
	}
	defer connection.Close()
	err = connection.CreateTopics(kafka.TopicConfig{
		Topic:             topic,
		NumPartitions:     3,
		ReplicationFactor: 1,
		ConfigEntries: []kafka.ConfigEntry{{
			ConfigName:  "retention.ms",
			ConfigValue: fmt.Sprintf("%d", retention.Milliseconds()),
		}},
	})
	if err != nil {
		return fmt.Errorf("create kafka topic: %w", err)
	}
	logger.Info("kafka topic ready", "topic", topic)
	return nil
}
