package main

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/segmentio/kafka-go"
	"net/http"

	"github.com/jellyfish461/k8s-platform/demo/order-system/internal/demo"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("order-worker exited", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	password, err := demo.RequiredEnv("ORDER_MYSQL_PASSWORD")
	if err != nil {
		return err
	}
	kafkaBroker, err := demo.RequiredEnv("ORDER_KAFKA_BROKER")
	if err != nil {
		return err
	}
	metricsAddress := demo.StringEnv("ORDER_METRICS_ADDR", ":9090")

	mysqlConfig := mysql.NewConfig()
	mysqlConfig.User = demo.StringEnv("ORDER_MYSQL_USER", "platform")
	mysqlConfig.Passwd = password
	mysqlConfig.Net = "tcp"
	mysqlConfig.Addr = demo.StringEnv("ORDER_MYSQL_ADDR", "mysql.middleware.svc.cluster.local:3306")
	mysqlConfig.DBName = demo.StringEnv("ORDER_MYSQL_DATABASE", "orders")
	mysqlConfig.Timeout = 3 * time.Second
	mysqlConfig.ReadTimeout = 5 * time.Second
	mysqlConfig.WriteTimeout = 5 * time.Second
	mysqlConfig.AllowNativePasswords = true
	database, err := sql.Open("mysql", mysqlConfig.FormatDSN())
	if err != nil {
		return err
	}
	defer database.Close()

	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:     []string{kafkaBroker},
		Topic:       demo.StringEnv("ORDER_KAFKA_TOPIC", "order-created"),
		GroupID:     demo.StringEnv("ORDER_KAFKA_GROUP", "order-worker"),
		MinBytes:    1,
		MaxBytes:    1 << 20,
		MaxWait:     100 * time.Millisecond,
		StartOffset: kafka.LastOffset,
	})
	worker := demo.NewOrderWorker(
		reader,
		demo.NewMySQLStore(database),
		demo.NewWorkerMetrics(prometheus.DefaultRegisterer),
		logger,
	)
	defer worker.Close()

	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.Handler())
	metricsServer := &http.Server{
		Addr:              metricsAddress,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	metricsErrors := make(chan error, 1)
	go func() {
		if err := metricsServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			metricsErrors <- err
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	runErr := worker.Run(ctx)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := metricsServer.Shutdown(shutdownCtx); err != nil && runErr == nil {
		runErr = err
	}
	return runErr
}
