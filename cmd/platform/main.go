package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"k8s-platform/internal/api"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if err := run(); err != nil {
		slog.Error("platform stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dsn, err := requiredEnv("PLATFORM_DATABASE_URL")
	if err != nil {
		return err
	}
	jwtSecret, err := requiredEnv("PLATFORM_JWT_SECRET")
	if err != nil {
		return err
	}
	adminEmail, err := requiredEnv("PLATFORM_ADMIN_EMAIL")
	if err != nil {
		return err
	}
	adminPassword, err := requiredEnv("PLATFORM_ADMIN_PASSWORD")
	if err != nil {
		return err
	}
	adminName := env("PLATFORM_ADMIN_NAME", "平台管理员")

	tokenTTL, err := time.ParseDuration(env("PLATFORM_TOKEN_TTL", "8h"))
	if err != nil {
		return fmt.Errorf("parse PLATFORM_TOKEN_TTL: %w", err)
	}
	signer, err := auth.NewSigner(jwtSecret, env("PLATFORM_JWT_ISSUER", "k8s-platform"), tokenTTL)
	if err != nil {
		return err
	}

	repository, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer repository.Close()

	passwordHash, err := auth.HashPassword(adminPassword)
	if err != nil {
		return fmt.Errorf("hash admin password: %w", err)
	}
	if _, err := repository.UpsertAdmin(ctx, adminEmail, adminName, passwordHash); err != nil {
		return err
	}

	version := env("PLATFORM_VERSION", "dev")
	router := api.NewServer(repository, signer, api.Options{
		Version:     version,
		CORSOrigins: splitCSV(env("PLATFORM_CORS_ORIGINS", "http://localhost:5173,http://127.0.0.1:5173")),
	})
	server := &http.Server{
		Addr:              env("PLATFORM_HTTP_ADDR", ":8080"),
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		slog.Info("platform listening", "addr", server.Addr, "version", version)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown platform: %w", err)
		}
		return nil
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func requiredEnv(key string) (string, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	return value, nil
}

func env(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
