package main

import (
	"context"
	"errors"
	"flag"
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

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/api"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/bootstrap"
	"k8s-platform/internal/buildinfo"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/eventmanager"
	"k8s-platform/internal/inspection"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/middleware"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/operationexecutor"
	"k8s-platform/internal/rules"
	"k8s-platform/internal/situational"
	"k8s-platform/internal/store"
	"k8s-platform/internal/suppression"
	"k8s-platform/internal/targets"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	seedRulesOnly := flag.Bool("seed-rules", false, "seed diagnosis rules from YAML and exit")
	migrateOnly := flag.Bool("migrate", false, "apply database migrations and exit")
	flag.Parse()
	if *migrateOnly {
		if err := runMigrations(); err != nil {
			slog.Error("migration stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if *seedRulesOnly {
		if err := runSeedRules(); err != nil {
			slog.Error("seed rules stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("platform stopped", "error", err)
		os.Exit(1)
	}
}

func runMigrations() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dsn, err := requiredEnv("PLATFORM_DATABASE_URL")
	if err != nil {
		return err
	}
	if err := store.Migrate(ctx, dsn); err != nil {
		return err
	}
	version, err := store.LatestSchemaVersion()
	if err != nil {
		return err
	}
	slog.Info("database migrations applied", "schema_version", version)
	return nil
}

func runSeedRules() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dsn, err := requiredEnv("PLATFORM_DATABASE_URL")
	if err != nil {
		return err
	}
	repository, err := store.OpenVerified(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = repository.Close() }()

	ruleService := rules.NewService(repository, repository, repository)
	suppressionService := suppression.NewService(repository, repository, repository)
	diagnosisCount, suppressionCount, err := bootstrap.SeedRulesWithServices(ctx, ruleService, suppressionService, "", "")
	if err != nil {
		return err
	}
	slog.Info("diagnosis rules seeded", "count", diagnosisCount, "mode", "seed-only")
	slog.Info("suppression rules seeded", "count", suppressionCount, "mode", "seed-only")
	return nil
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
	adminEmail := env("PLATFORM_ADMIN_EMAIL", "")
	adminPassword := env("PLATFORM_ADMIN_PASSWORD", "")
	adminName := env("PLATFORM_ADMIN_NAME", "平台管理员")
	allowRegistration, err := strconv.ParseBool(env("PLATFORM_ALLOW_REGISTRATION", "false"))
	if err != nil {
		return fmt.Errorf("parse PLATFORM_ALLOW_REGISTRATION: %w", err)
	}
	researchEnabled, err := strconv.ParseBool(env("PLATFORM_RESEARCH_ENABLED", "false"))
	if err != nil {
		return fmt.Errorf("parse PLATFORM_RESEARCH_ENABLED: %w", err)
	}
	registrationRole := auth.Role(env("PLATFORM_REGISTRATION_DEFAULT_ROLE", string(auth.RoleViewer)))
	if !registrationRole.Valid() || registrationRole == auth.RoleAdmin {
		return fmt.Errorf("PLATFORM_REGISTRATION_DEFAULT_ROLE must be approver or viewer")
	}

	tokenTTL, err := time.ParseDuration(env("PLATFORM_TOKEN_TTL", "8h"))
	if err != nil {
		return fmt.Errorf("parse PLATFORM_TOKEN_TTL: %w", err)
	}
	signer, err := auth.NewSigner(jwtSecret, env("PLATFORM_JWT_ISSUER", "k8s-platform"), tokenTTL)
	if err != nil {
		return err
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
	sessionSigner, err := auth.NewSessionSigner(sessionSecret, env("PLATFORM_JWT_ISSUER", "k8s-platform"), sessionTTL)
	if err != nil {
		return err
	}
	agentInternalToken, err := requiredEnv("AGENT_INTERNAL_TOKEN")
	if err != nil {
		return err
	}
	agentURL, err := requiredEnv("PLATFORM_AGENT_URL")
	if err != nil {
		return err
	}
	mcpURL := env("PLATFORM_MCP_URL", "http://127.0.0.1:8081")
	convergenceConfig, err := convergence.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	inspectionConfig, err := inspection.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	redisURL, err := requiredEnv("PLATFORM_REDIS_URL")
	if err != nil {
		return err
	}
	redisOptions, err := redis.ParseURL(redisURL)
	if err != nil {
		return fmt.Errorf("parse PLATFORM_REDIS_URL: %w", err)
	}
	redisClient := redis.NewClient(redisOptions)
	defer func() { _ = redisClient.Close() }()
	pingCtx, cancelPing := context.WithTimeout(ctx, 3*time.Second)
	if err := redisClient.Ping(pingCtx).Err(); err != nil {
		slog.Warn("redis unavailable; convergence will fall back to PostgreSQL", "error", err)
	}
	cancelPing()

	repository, err := store.OpenVerified(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = repository.Close() }()

	var embedder knowledge.Embedder
	if embeddingBaseURL := env("EMBEDDING_BASE_URL", ""); embeddingBaseURL != "" &&
		env("EMBEDDING_MODEL", "") != "" {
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
	knowledgeService.WithDrafter(agentclient.NewHTTPClient(agentURL, agentInternalToken))
	knowledgeService.WithIncidentReader(repository)

	if adminEmail != "" && adminPassword != "" {
		passwordHash, err := auth.HashPassword(adminPassword)
		if err != nil {
			return fmt.Errorf("hash admin password: %w", err)
		}
		if _, err := repository.EnsureAdmin(ctx, adminEmail, adminName, passwordHash); err != nil {
			return err
		}
		slog.Info("administrator seed ensured", "email", adminEmail)
	} else {
		slog.Info("administrator seed skipped; the first registration creates the administrator")
	}

	clientFactory := kube.NewClientFactory()
	middlewareSecretCacheTTL, err := time.ParseDuration(env("MIDDLEWARE_SECRET_CACHE_TTL", "30s"))
	if err != nil {
		return fmt.Errorf("parse MIDDLEWARE_SECRET_CACHE_TTL: %w", err)
	}
	if middlewareSecretCacheTTL <= 0 {
		return fmt.Errorf("MIDDLEWARE_SECRET_CACHE_TTL must be positive")
	}
	middlewareManager := middleware.NewManager(
		middleware.NewSecretCredentialProvider(clientFactory, repository, middlewareSecretCacheTTL),
		middleware.NewRedisCollector(),
		middleware.NewKafkaCollector(),
		middleware.NewMySQLCollector(),
		middleware.NewNginxCollector(kube.NewNginxConfigTestService(clientFactory), repository),
	)
	targetService := targets.NewService(repository, clientFactory, slog.Default(), targets.WithMiddleware(middlewareManager))
	if bootstrapTargetID := strings.TrimSpace(env("PLATFORM_BOOTSTRAP_CLUSTER_ID", "")); bootstrapTargetID != "" {
		kubeconfigPath := env("PLATFORM_BOOTSTRAP_CLUSTER_KUBECONFIG", "")
		if kubeconfigPath == "" {
			return errors.New("PLATFORM_BOOTSTRAP_CLUSTER_KUBECONFIG is required when PLATFORM_BOOTSTRAP_CLUSTER_ID is set")
		}
		if err := targetService.EnsureClusterTarget(ctx, store.BootstrapClusterTarget{
			ID:             bootstrapTargetID,
			Name:           env("PLATFORM_BOOTSTRAP_CLUSTER_NAME", bootstrapTargetID),
			KubeconfigPath: kubeconfigPath,
			KubeContext:    env("PLATFORM_BOOTSTRAP_CLUSTER_CONTEXT", ""),
			PrometheusURL:  env("PLATFORM_PROMETHEUS_URL", ""),
			LokiURL:        env("PLATFORM_LOKI_URL", ""),
		}); err != nil {
			return err
		}
	}

	observability := obs.NewService(repository, repository)
	notificationSecret := env("PLATFORM_NOTIFICATION_TOKEN_SECRET", internalToken)
	notificationSigner, err := notify.NewTokenSigner(notificationSecret)
	if err != nil {
		return fmt.Errorf("configure notification token signer: %w", err)
	}
	notifierService := notify.NewService(
		repository,
		notificationSigner,
		env("PLATFORM_PUBLIC_BASE_URL", "http://127.0.0.1:8080"),
		slog.Default(),
	)
	convergenceAssembly, err := bootstrap.NewConvergence(bootstrap.ConvergenceOptions{
		Repository:    repository,
		Redis:         redisClient,
		KubeClients:   clientFactory,
		Config:        convergenceConfig,
		Notifier:      notifierService,
		CorpusIndexer: knowledgeService,
	})
	if err != nil {
		return fmt.Errorf("assemble convergence: %w", err)
	}
	ruleService := convergenceAssembly.Rules
	suppressionService := convergenceAssembly.Suppression
	seededDiagnosisRules, seededSuppressionRules, err := bootstrap.SeedRulesWithServices(
		ctx,
		ruleService,
		suppressionService,
		env("PLATFORM_RULES_DIR", ""),
		env("PLATFORM_SUPPRESSION_RULES_DIR", ""),
	)
	if err != nil {
		return err
	}
	slog.Info("diagnosis rules seeded", "count", seededDiagnosisRules)
	slog.Info("suppression rules seeded", "count", seededSuppressionRules)
	backfilledDiagnoses, err := ruleService.Backfill(ctx, repository, 500)
	if err != nil {
		return fmt.Errorf("backfill diagnoses: %w", err)
	}
	slog.Info("diagnosis backfill complete", "count", backfilledDiagnoses)
	converger := convergenceAssembly.Service
	inspectionScheduler, err := inspection.NewScheduler(
		repository,
		middlewareManager,
		converger,
		inspectionConfig,
		redisClient,
		slog.Default(),
		inspection.WithClusterInspector(inspection.NewClusterInspector(clientFactory)),
	)
	if err != nil {
		return fmt.Errorf("create inspection scheduler: %w", err)
	}
	defer inspectionScheduler.Stop()

	eventLookback, err := time.ParseDuration(env("PLATFORM_EVENT_LOOKBACK", "15m"))
	if err != nil {
		return fmt.Errorf("parse PLATFORM_EVENT_LOOKBACK: %w", err)
	}
	if eventLookback <= 0 {
		return fmt.Errorf("PLATFORM_EVENT_LOOKBACK must be positive")
	}
	eventWatcher := kube.NewEventWatcher(
		clientFactory,
		convergenceAssembly.PodResolver,
		converger,
		slog.Default(),
		kube.WithEventLookback(eventLookback),
		kube.WithChangeRecorder(repository),
	)
	changeWatcher := kube.NewChangeWatcher(clientFactory, repository, slog.Default())
	eventManager := eventmanager.NewManager(
		repository,
		eventWatcher,
		slog.Default(),
		eventmanager.WithChangeWatcher(changeWatcher),
	)
	if _, err := bootstrap.ExecuteStartup(ctx, bootstrap.StartupDependencies{
		Convergence:  converger,
		EventManager: eventManager,
		Scheduler:    inspectionScheduler,
	}, bootstrap.StartupPolicies{SealIdleIncidents: true, ReplayEvents: true, RunInspections: true}); err != nil {
		return fmt.Errorf("execute startup policies: %w", err)
	}

	version := env("PLATFORM_VERSION", buildinfo.Version)
	commit := env("PLATFORM_COMMIT", buildinfo.Commit)
	router := api.NewServer(repository, signer, api.Options{
		Version:                 version,
		Commit:                  commit,
		CORSOrigins:             splitCSV(env("PLATFORM_CORS_ORIGINS", "http://localhost:5173,http://127.0.0.1:5173")),
		InternalToken:           internalToken,
		SessionSigner:           sessionSigner,
		AgentClient:             agentclient.NewHTTPClient(agentURL, agentInternalToken),
		Converger:               converger,
		Targets:                 targetService,
		Observability:           observability,
		Inspections:             repository,
		Knowledge:               knowledgeService,
		Situational:             situational.NewService(repository, repository, repository, situational.WithTTL(15*time.Second)),
		InspectionRun:           inspectionScheduler,
		Executor:                operationexecutor.NewClient(mcpURL, internalToken),
		OperationEvents:         repository.OperationEvents,
		OperationToolCards:      repository.ListOperationToolCards,
		AllowRegistration:       allowRegistration,
		RegistrationDefaultRole: registrationRole,
		NotificationTokens:      notificationSigner,
		Notifier:                notifierService,
		WorkerContext:           ctx,
		DisableResearch:         !researchEnabled,
	})
	server := &http.Server{
		Addr:              env("PLATFORM_HTTP_ADDR", ":8080"),
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		slog.Info("platform listening", "addr", server.Addr, "version", version, "commit", commit)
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
