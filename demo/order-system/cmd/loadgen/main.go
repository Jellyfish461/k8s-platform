package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type loadGenerator struct {
	apiURL string
	client *http.Client
	random *rand.Rand
	sent   prometheus.Counter
	errors prometheus.Counter
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("load-gen exited", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	qps, err := parseEnvFloat("LOADGEN_QPS", 5)
	if err != nil {
		return err
	}
	if qps <= 0 || qps > 1000 {
		return fmt.Errorf("LOADGEN_QPS must be between 0 and 1000")
	}
	duration, err := parseEnvDuration("LOADGEN_DURATION", 0)
	if err != nil {
		return err
	}
	apiURL := envOr("LOADGEN_API_URL", "http://order-nginx.business.svc.cluster.local/")
	registry := prometheus.NewRegistry()
	registry.MustRegister(prometheus.NewGoCollector())
	generator := &loadGenerator{
		apiURL: apiURL,
		client: &http.Client{Timeout: 5 * time.Second},
		random: rand.New(rand.NewSource(time.Now().UnixNano())),
		sent: promauto.With(registry).NewCounter(prometheus.CounterOpts{
			Name: "loadgen_requests_total",
		}),
		errors: promauto.With(registry).NewCounter(prometheus.CounterOpts{
			Name: "loadgen_request_errors_total",
		}),
	}

	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	metricsServer := &http.Server{
		Addr:              envOr("LOADGEN_METRICS_ADDR", ":9090"),
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := metricsServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("metrics server failed", "error", err)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if duration > 0 {
		ctx, cancel = context.WithTimeout(ctx, duration)
	}
	defer cancel()
	generator.run(ctx, logger, qps)

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	return metricsServer.Shutdown(shutdownCtx)
}

func (generator *loadGenerator) run(ctx context.Context, logger *slog.Logger, qps float64) {
	interval := time.Duration(float64(time.Second) / qps)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var sequence atomic.Int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sequence.Add(1)
			if err := generator.request(sequence.Load()); err != nil {
				generator.errors.Inc()
				logger.Error("load request failed", "error", err)
			} else {
				generator.sent.Inc()
			}
		}
	}
}

func (generator *loadGenerator) request(sequence int64) error {
	productIDs := []string{"sku-book", "sku-pen", "sku-cup"}
	request := map[string]any{
		"customer_id": fmt.Sprintf("load-customer-%d", sequence%50+1),
		"product_id":  productIDs[generator.random.Intn(len(productIDs))],
		"quantity":    generator.random.Intn(3) + 1,
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, generator.apiURL+"api/orders", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := generator.client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("api status %d", response.StatusCode)
	}
	return nil
}

func parseEnvFloat(name string, fallback float64) (float64, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return parsed, nil
}

func parseEnvDuration(name string, fallback time.Duration) (time.Duration, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return parsed, nil
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
