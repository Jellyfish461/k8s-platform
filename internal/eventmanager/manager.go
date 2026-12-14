package eventmanager

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/store"
)

type Manager struct {
	targets       store.TargetRepository
	watcher       *kube.EventWatcher
	changeWatcher targetWatcher
	logger        *slog.Logger

	mu     sync.Mutex
	active map[string]*watcherRun
}

type watcherRun struct {
	kubeconfigPath string
	kubeContext    string
	cancel         context.CancelFunc
}

type targetWatcher interface {
	Run(ctx context.Context, target store.Target) error
}

type Option func(*Manager)

func WithChangeWatcher(watcher targetWatcher) Option {
	return func(manager *Manager) {
		manager.changeWatcher = watcher
	}
}

func NewManager(targets store.TargetRepository, watcher *kube.EventWatcher, logger *slog.Logger, options ...Option) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	manager := &Manager{
		targets: targets,
		watcher: watcher,
		logger:  logger,
		active:  map[string]*watcherRun{},
	}
	for _, option := range options {
		option(manager)
	}
	return manager
}

func (m *Manager) Run(ctx context.Context) {
	m.reconcile(ctx)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.reconcile(ctx)
		}
	}
}

func (m *Manager) reconcile(ctx context.Context) {
	page, err := m.targets.ListTargets(ctx, store.TargetFilter{
		Kind:     "cluster",
		Page:     1,
		PageSize: 100,
	})
	if err != nil {
		m.logger.Warn("list event targets failed", "error", err)
		return
	}

	desired := make(map[string]store.Target, len(page.Items))
	for _, target := range page.Items {
		if strings.TrimSpace(target.KubeconfigPath) != "" {
			desired[target.ID] = target
		}
	}

	m.mu.Lock()
	for id, run := range m.active {
		target, ok := desired[id]
		if !ok || strings.TrimSpace(target.KubeconfigPath) != run.kubeconfigPath || strings.TrimSpace(target.KubeContext) != run.kubeContext {
			run.cancel()
			delete(m.active, id)
		}
	}
	m.mu.Unlock()

	for id, target := range desired {
		m.mu.Lock()
		_, running := m.active[id]
		if !running {
			targetCtx, cancel := context.WithCancel(ctx)
			run := &watcherRun{
				kubeconfigPath: strings.TrimSpace(target.KubeconfigPath),
				kubeContext:    strings.TrimSpace(target.KubeContext),
				cancel:         cancel,
			}
			m.active[id] = run
			go m.runTarget(targetCtx, target, run)
		}
		m.mu.Unlock()
	}
}

func (m *Manager) runTarget(ctx context.Context, target store.Target, run *watcherRun) {
	defer func() {
		m.mu.Lock()
		if current, ok := m.active[target.ID]; ok && current == run {
			delete(m.active, target.ID)
		}
		m.mu.Unlock()
	}()

	status, latencyMS, message, err := kube.CheckCluster(ctx, m.watcher.Clients(), target.KubeconfigPath, target.KubeContext)
	if updateErr := m.targets.UpdateTargetStatus(ctx, target.ID, status, errorString(err, message), latencyMS, time.Now().UTC()); updateErr != nil {
		m.logger.Warn("update target status failed", "target", target.ID, "error", updateErr)
	}
	if err != nil {
		m.logger.Warn("event target unreachable", "target", target.Name, "error", err)
		return
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		err := m.watcher.Run(runCtx, target)
		if runCtx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("watcher stopped unexpectedly")
		}
		m.logger.Warn("event watcher stopped", "target", target.Name, "error", err)
		_ = m.targets.UpdateTargetStatus(ctx, target.ID, "unreachable", err.Error(), latencyMS, time.Now().UTC())
		cancel()
	}()
	if m.changeWatcher != nil {
		wg.Add(1)
		go func(runCtx context.Context) {
			defer wg.Done()
			backoff := time.Second
			for {
				err := m.changeWatcher.Run(runCtx, target)
				if runCtx.Err() != nil {
					return
				}
				if err == nil {
					err = errors.New("watcher stopped unexpectedly")
				}
				m.logger.Warn("change watcher stopped; retrying",
					"target", target.Name,
					"error", err,
					"retry_in", backoff,
				)
				timer := time.NewTimer(backoff)
				select {
				case <-runCtx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				if backoff < time.Minute {
					backoff *= 2
					if backoff > time.Minute {
						backoff = time.Minute
					}
				}
			}
		}(runCtx)
	}
	wg.Wait()
}

func errorString(err error, fallback string) string {
	if err != nil {
		return fallback
	}
	return ""
}
