package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/buildinfo"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/mcp"
	"k8s-platform/internal/middleware"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if err := run(); err != nil {
		slog.Error("mcp-server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dsn := env("MCP_DATABASE_URL", env("PLATFORM_DATABASE_URL", ""))
	if strings.TrimSpace(dsn) == "" {
		return errors.New("MCP_DATABASE_URL or PLATFORM_DATABASE_URL is required")
	}
	internalToken, err := requiredEnv("MCP_INTERNAL_TOKEN")
	if err != nil {
		return err
	}
	sessionSecret, err := requiredEnv("MCP_SESSION_JWT_SECRET")
	if err != nil {
		return err
	}
	sessionTTL, err := time.ParseDuration(env("MCP_SESSION_TOKEN_TTL", "30m"))
	if err != nil {
		return fmt.Errorf("parse MCP_SESSION_TOKEN_TTL: %w", err)
	}
	sessionSigner, err := auth.NewSessionSigner(
		sessionSecret,
		env("MCP_SESSION_JWT_ISSUER", env("PLATFORM_JWT_ISSUER", "k8s-platform")),
		sessionTTL,
	)
	if err != nil {
		return err
	}

	repository, err := store.OpenVerified(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = repository.Close() }()

	redisURL := env("PLATFORM_REDIS_URL", "")
	if redisURL == "" {
		return errors.New("PLATFORM_REDIS_URL is required")
	}
	redisOptions, redisURLErr := redis.ParseURL(redisURL)
	if redisURLErr != nil {
		return fmt.Errorf("parse PLATFORM_REDIS_URL: %w", redisURLErr)
	}
	redisClient := redis.NewClient(redisOptions)
	defer func() { _ = redisClient.Close() }()
	redisCtx, redisCancel := context.WithTimeout(ctx, 5*time.Second)
	if err := redisClient.Ping(redisCtx).Err(); err != nil {
		redisCancel()
		return fmt.Errorf("ping redis: %w", err)
	}
	redisCancel()

	observability := obs.NewService(repository, repository)
	kubeClients := kube.NewClientFactory()
	secretCacheTTL, err := time.ParseDuration(env("MIDDLEWARE_SECRET_CACHE_TTL", "30s"))
	if err != nil {
		return fmt.Errorf("parse MIDDLEWARE_SECRET_CACHE_TTL: %w", err)
	}
	if secretCacheTTL <= 0 {
		return fmt.Errorf("MIDDLEWARE_SECRET_CACHE_TTL must be positive")
	}
	middlewareManager := middleware.NewManager(
		middleware.NewSecretCredentialProvider(kubeClients, repository, secretCacheTTL),
		middleware.NewRedisCollector(),
		middleware.NewKafkaCollector(),
		middleware.NewMySQLCollector(),
		middleware.NewNginxCollector(kube.NewNginxConfigTestService(kubeClients), repository),
	)
	targetService := targets.NewService(repository, kubeClients, slog.Default(), targets.WithMiddleware(middlewareManager))
	var embedder knowledge.Embedder
	if embeddingBaseURL := env("EMBEDDING_BASE_URL", ""); embeddingBaseURL != "" && env("EMBEDDING_MODEL", "") != "" {
		embedder = knowledge.NewOpenAIEmbedder(embeddingBaseURL, env("EMBEDDING_API_KEY", ""), env("EMBEDDING_MODEL", ""))
	}
	var reranker knowledge.Reranker
	rerankBaseURL := env("RERANK_BASE_URL", env("EMBEDDING_BASE_URL", ""))
	rerankModel := env("RERANK_MODEL", "BAAI/bge-reranker-v2-m3")
	if rerankBaseURL != "" && rerankModel != "" {
		reranker = knowledge.NewOpenAIReranker(
			rerankBaseURL,
			env("RERANK_API_KEY", env("EMBEDDING_API_KEY", "")),
			rerankModel,
		)
	}
	knowledgeService := knowledge.NewService(repository, embedder, 5*time.Second)
	if reranker != nil {
		knowledgeService.WithReranker(reranker)
	}

	addr := env("MCP_HTTP_ADDR", ":8081")
	version := env("MCP_VERSION", buildinfo.Version)
	commit := env("MCP_COMMIT", buildinfo.Commit)
	rateLimitRPM, rateErr := strconv.Atoi(env("MCP_RATE_LIMIT_RPM", "60"))
	if rateErr != nil || rateLimitRPM < 1 {
		return errors.New("MCP_RATE_LIMIT_RPM must be a positive integer")
	}
	convergenceTimeout, err := time.ParseDuration(env("MCP_CONVERGENCE_TIMEOUT", "2m"))
	if err != nil || convergenceTimeout <= 0 {
		return errors.New("MCP_CONVERGENCE_TIMEOUT must be a positive duration")
	}
	convergencePoll, err := time.ParseDuration(env("MCP_CONVERGENCE_POLL", "2s"))
	if err != nil || convergencePoll <= 0 {
		return errors.New("MCP_CONVERGENCE_POLL must be a positive duration")
	}
	kubeExecutor := kube.NewKubernetesOperationExecutor(kubeClients).
		WithConvergence(nil, convergenceTimeout, convergencePoll)
	notificationSigner, err := notify.NewTokenSigner(env("MCP_NOTIFICATION_TOKEN_SECRET", internalToken))
	if err != nil {
		return fmt.Errorf("configure notification token signer: %w", err)
	}
	notifierService := notify.NewService(
		repository,
		notificationSigner,
		env("PLATFORM_PUBLIC_BASE_URL", "http://127.0.0.1:8080"),
		slog.Default(),
	)

	handler := mcp.NewServer(repository, mcp.Options{
		Version:       version,
		Commit:        commit,
		InternalToken: internalToken,
		SessionSigner: sessionSigner,
		Observability: observability,
		Targets:       repository,
		TargetStatus:  targetService,
		Resources:     kube.NewResourceService(kubeClients),
		Knowledge:     knowledgeService,
		RateLimiter:   mcp.NewRedisRateLimiter(redisClient),
		RateLimitRPM:  rateLimitRPM,
		Executor:      kubeExecutor,
		Notifier:      notifierService,
		Logger:        slog.Default(),
	})

	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		slog.Info("mcp-server listening", "addr", addr, "version", version, "commit", commit)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown mcp-server: %w", err)
		}
		return nil
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func requiredEnv(key string) (string, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	return value, nil
}
