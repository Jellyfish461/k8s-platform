package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/jellyfish461/k8s-platform/demo/order-system/internal/demo"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("web-api exited", "error", err)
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
	cacheTTL, err := demo.DurationEnv("ORDER_CACHE_TTL", 5*time.Minute)
	if err != nil {
		return err
	}
	address := demo.StringEnv("ORDER_API_ADDR", ":8080")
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

	cache := demo.NewRedisCache(
		demo.StringEnv("ORDER_REDIS_ADDR", "redis.middleware.svc.cluster.local:6379"),
		passwordFromEnvOrEmpty("ORDER_REDIS_PASSWORD"),
		0,
	)
	producer := demo.NewKafkaProducer([]string{kafkaBroker}, demo.StringEnv("ORDER_KAFKA_TOPIC", "order-created"))
	defer producer.Close()
	service := demo.NewAPIService(
		cache,
		demo.NewMySQLStore(database),
		demo.NewMySQLStore(database),
		producer,
		demo.NewAPIMetrics(prometheus.DefaultRegisterer),
		cacheTTL,
	)
	server := &http.Server{
		Addr:              address,
		Handler:           service.Router(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	metricsServer := &http.Server{
		Addr:              metricsAddress,
		Handler:           promhttp.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	metricsErrors := make(chan error, 1)
	go func() {
		if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			metricsErrors <- err
		}
	}()
	serverErrors := make(chan error, 1)
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-serverErrors:
		return err
	case err := <-metricsErrors:
		return err
	case <-stop:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return err
	}
	return metricsServer.Shutdown(shutdownCtx)
}

func passwordFromEnvOrEmpty(name string) string {
	return os.Getenv(name)
}
