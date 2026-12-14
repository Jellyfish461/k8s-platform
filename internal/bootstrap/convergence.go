package bootstrap

import (
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/rules"
	"k8s-platform/internal/store"
	"k8s-platform/internal/suppression"
)

type ConvergenceOptions struct {
	Repository     *store.Postgres
	Redis          redis.UniversalClient
	KubeClients    kube.ClientProvider
	Config         convergence.Config
	Clock          func() time.Time
	Logger         *slog.Logger
	SecretCacheTTL time.Duration
	Notifier       notify.Notifier
	CorpusIndexer  convergence.CorpusIndexer
}

type Convergence struct {
	Service     *convergence.Service
	Rules       *rules.Service
	Suppression *suppression.Service
	PodResolver *kube.PodResolver
}

func NewConvergence(options ConvergenceOptions) (*Convergence, error) {
	if options.Repository == nil || options.Redis == nil || options.KubeClients == nil {
		return nil, convergenceAssemblyError("repository, redis, and kube clients are required")
	}
	if err := options.Config.Validate(); err != nil {
		return nil, err
	}
	if options.Clock == nil {
		options.Clock = func() time.Time { return time.Now().UTC() }
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.SecretCacheTTL == 0 {
		options.SecretCacheTTL = 30 * time.Second
	}

	podResolver := kube.NewPodResolver(options.KubeClients)
	assembled := &Convergence{
		Rules: rules.NewService(
			options.Repository,
			options.Repository,
			options.Repository,
			rules.WithTargets(options.Repository),
		),
		Suppression: suppression.NewService(
			options.Repository,
			options.Repository,
			options.Repository,
			suppression.WithMaxSeverity(options.Config.MaxSeverity),
			suppression.WithDependencies(options.Repository),
		),
		PodResolver: podResolver,
	}
	assembled.Service = convergence.NewService(
		options.Repository,
		convergence.NewRedisWindowStore(options.Redis),
		options.Config,
		convergence.WithClock(options.Clock),
		convergence.WithDiagnoser(assembled.Rules),
		convergence.WithSuppressor(assembled.Suppression),
		convergence.WithPodResolver(podLocationResolver{
			targets: options.Repository,
			pods:    podResolver,
		}),
		convergence.WithNotifier(options.Notifier),
		convergence.WithCorpusIndexer(options.CorpusIndexer),
	)
	return assembled, nil
}

type convergenceAssemblyError string

func (e convergenceAssemblyError) Error() string {
	return string(e)
}
