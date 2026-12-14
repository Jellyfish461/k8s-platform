package eventmanager

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"k8s-platform/internal/kube"
	"k8s-platform/internal/store"
)

type Manager struct {
	targets store.TargetRepository
	watcher *kube.EventWatcher
	logger  *slog.Logger

	mu     sync.Mutex
	active map[string]*watcherRun
}

type watcherRun struct {
	kubeconfigPath string
	kubeContext    string
	cancel         context.CancelFunc
}

func NewManager(targets store.TargetRepository, watcher *kube.EventWatcher, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		targets: targets,
		watcher: watcher,
		logger:  logger,
		active:  map[string]*watcherRun{},
	}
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

	if err := m.watcher.Run(ctx, target); err != nil && ctx.Err() == nil {
		m.logger.Warn("event watcher stopped", "target", target.Name, "error", err)
		_ = m.targets.UpdateTargetStatus(ctx, target.ID, "unreachable", err.Error(), latencyMS, time.Now().UTC())
	}
}

func errorString(err error, fallback string) string {
	if err != nil {
		return fallback
	}
	return ""
}
