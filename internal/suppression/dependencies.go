package suppression

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s-platform/internal/store"
)

type DependencyMatch struct {
	SuppressedBy     string
	UpstreamIncident string
	RuleID           string
	Reason           string
}

func mergeDecisions(primary, additional []Decision) []Decision {
	if len(additional) == 0 {
		return primary
	}
	seen := make(map[string]struct{}, len(primary))
	for _, decision := range primary {
		seen[decision.SignalID] = struct{}{}
	}
	merged := primary
	for _, decision := range additional {
		if _, exists := seen[decision.SignalID]; exists {
			continue
		}
		seen[decision.SignalID] = struct{}{}
		merged = append(merged, decision)
	}
	return merged
}

// dependencyDecisions suppresses downstream workload signals when a declared
// upstream middleware target or workload is unhealthy. It never changes the
// incident grouping key.
func (s *Service) dependencyDecisions(ctx context.Context, detail store.IncidentDetail) ([]Decision, error) {
	if s.dependencies == nil || strings.TrimSpace(detail.Incident.TargetID) == "" ||
		strings.TrimSpace(detail.Incident.Workload) == "" {
		return nil, nil
	}
	cluster, err := s.dependencies.GetTarget(ctx, detail.Incident.TargetID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if cluster.Profile == nil || len(cluster.Profile.DependencyEdges) == 0 {
		return nil, nil
	}
	active := make([]store.Signal, 0, len(detail.Signals))
	for _, signal := range detail.Signals {
		if signal.Status == "active" && !signal.Suppressed {
			active = append(active, signal)
		}
	}
	if len(active) == 0 {
		return nil, nil
	}
	match, matched, err := s.resolveDeclaredDependency(ctx, cluster, detail.Incident)
	if err != nil || !matched {
		return nil, err
	}
	decisions := make([]Decision, 0, len(active))
	for _, signal := range active {
		decisions = append(decisions, Decision{
			SignalID:         signal.ID,
			SuppressedBy:     match.SuppressedBy,
			RuleID:           match.RuleID,
			RuleName:         "依赖上游不健康",
			Reason:           match.Reason,
			ExternalUpstream: true,
		})
	}
	return decisions, nil
}

// ResolveDependency finds a declared upstream dependency for a downstream
// workload and reports whether it is currently unhealthy. When an upstream
// incident already exists, UpstreamIncident is its incident ID so convergence
// can attach the downstream signal to that incident instead of opening another.
func (s *Service) ResolveDependency(
	ctx context.Context,
	targetID, namespace, workload string,
) (DependencyMatch, bool, error) {
	if s.dependencies == nil || strings.TrimSpace(targetID) == "" || strings.TrimSpace(workload) == "" {
		return DependencyMatch{}, false, nil
	}
	cluster, err := s.dependencies.GetTarget(ctx, targetID)
	if errors.Is(err, store.ErrNotFound) {
		return DependencyMatch{}, false, nil
	}
	if err != nil {
		return DependencyMatch{}, false, err
	}
	incident := store.Incident{
		TargetID:  cluster.ID,
		Namespace: namespace,
		Workload:  workload,
	}
	return s.resolveDeclaredDependency(ctx, cluster, incident)
}

func (s *Service) resolveDeclaredDependency(
	ctx context.Context,
	cluster store.Target,
	incident store.Incident,
) (DependencyMatch, bool, error) {
	if cluster.Profile == nil || len(cluster.Profile.DependencyEdges) == 0 {
		return DependencyMatch{}, false, nil
	}
	var fallback DependencyMatch
	hasFallback := false
	for _, edge := range cluster.Profile.DependencyEdges {
		if !edgeMatchesIncident(edge, incident) {
			continue
		}
		match, unhealthy, err := s.upstreamUnhealthy(ctx, cluster, incident, edge)
		if err != nil {
			return DependencyMatch{}, false, err
		}
		if !unhealthy {
			continue
		}
		if match.UpstreamIncident != "" {
			return match, true, nil
		}
		if !hasFallback {
			fallback = match
			hasFallback = true
		}
	}
	if hasFallback {
		return fallback, true, nil
	}
	return DependencyMatch{}, false, nil
}

func edgeMatchesIncident(edge store.DependencyEdge, incident store.Incident) bool {
	if strings.TrimSpace(edge.Workload) != strings.TrimSpace(incident.Workload) {
		return false
	}
	if namespace := strings.TrimSpace(edge.Namespace); namespace != "" &&
		namespace != strings.TrimSpace(incident.Namespace) {
		return false
	}
	return true
}

func (s *Service) upstreamUnhealthy(
	ctx context.Context,
	cluster store.Target,
	incident store.Incident,
	edge store.DependencyEdge,
) (DependencyMatch, bool, error) {
	ruleID := "dependency:" + edge.UpstreamKind + ":" + edge.Upstream
	switch edge.UpstreamKind {
	case "middleware":
		target, found, err := s.findMiddlewareTarget(ctx, cluster.ID, edge.Upstream)
		if err != nil || !found {
			return DependencyMatch{}, false, err
		}
		upstreamIncident, err := s.activeMiddlewareIncident(ctx, cluster.ID, target)
		if err != nil {
			return DependencyMatch{}, false, err
		}
		if upstreamIncident == nil && !unhealthyTargetStatus(target.Status) {
			return DependencyMatch{}, false, nil
		}
		reason := strings.TrimSpace(edge.Reason)
		if reason == "" {
			if upstreamIncident != nil {
				reason = fmt.Sprintf(
					"上游中间件 %s 存在活跃故障 %s，抑制并挂接下游工作负载 %s/%s 的相关信号",
					target.Name, upstreamIncident.ID, incident.Namespace, incident.Workload,
				)
			} else {
				reason = fmt.Sprintf(
					"上游中间件 %s 状态为 %s，抑制下游工作负载 %s/%s 的相关信号",
					target.Name, target.Status, incident.Namespace, incident.Workload,
				)
			}
		}
		match := DependencyMatch{
			SuppressedBy: target.ID,
			RuleID:       ruleID,
			Reason:       reason,
		}
		upstreamID := ""
		if upstreamIncident != nil {
			upstreamID = upstreamIncident.ID
		}
		match.UpstreamIncident = upstreamID
		return match, true, nil
	case "workload":
		namespace := strings.TrimSpace(edge.UpstreamNamespace)
		if namespace == "" {
			namespace = strings.TrimSpace(edge.Namespace)
		}
		page, err := s.dependencies.ListIncidents(ctx, store.IncidentFilter{
			Page:       1,
			PageSize:   10,
			TargetID:   cluster.ID,
			Statuses:   []string{"open", "diagnosed"},
			Namespaces: nonEmptyList(namespace),
			Workloads:  []string{edge.Upstream},
		})
		if err != nil {
			return DependencyMatch{}, false, err
		}
		for _, upstream := range page.Items {
			if upstream.ID == incident.ID {
				continue
			}
			reason := strings.TrimSpace(edge.Reason)
			if reason == "" {
				reason = fmt.Sprintf(
					"上游工作负载 %s/%s 存在活跃故障 %s，抑制下游工作负载 %s/%s 的相关信号",
					namespace, edge.Upstream, upstream.ID, incident.Namespace, incident.Workload,
				)
			}
			return DependencyMatch{
				SuppressedBy:     upstream.ID,
				UpstreamIncident: upstream.ID,
				RuleID:           ruleID,
				Reason:           reason,
			}, true, nil
		}
		return DependencyMatch{}, false, nil
	default:
		return DependencyMatch{}, false, nil
	}
}

func (s *Service) activeMiddlewareIncident(
	ctx context.Context,
	clusterID string,
	target store.Target,
) (*store.Incident, error) {
	if strings.TrimSpace(target.ID) != "" {
		page, err := s.dependencies.ListIncidents(ctx, store.IncidentFilter{
			Page:     1,
			PageSize: 100,
			TargetID: target.ID,
			Statuses: []string{"open", "diagnosed"},
		})
		if err != nil {
			return nil, err
		}
		for _, candidate := range page.Items {
			detail, detailErr := s.incidents.GetIncident(ctx, candidate.ID)
			if errors.Is(detailErr, store.ErrNotFound) {
				continue
			}
			if detailErr != nil {
				return nil, detailErr
			}
			if hasActiveUnsuppressedSignal(detail) {
				return &detail.Incident, nil
			}
		}
	}
	if strings.TrimSpace(clusterID) == "" || clusterID == target.ID {
		return nil, nil
	}
	page, err := s.dependencies.ListIncidents(ctx, store.IncidentFilter{
		Page:     1,
		PageSize: 100,
		TargetID: clusterID,
		Statuses: []string{"open", "diagnosed"},
	})
	if err != nil {
		return nil, err
	}
	namespace := middlewareNamespace(target)
	for index := range page.Items {
		candidate := page.Items[index]
		detail, detailErr := s.incidents.GetIncident(ctx, candidate.ID)
		if errors.Is(detailErr, store.ErrNotFound) {
			continue
		}
		if detailErr != nil {
			return nil, detailErr
		}
		if hasActiveUnsuppressedSignal(detail) && middlewareIncidentMatches(detail, target, namespace) {
			return &detail.Incident, nil
		}
	}
	return nil, nil
}

func hasActiveUnsuppressedSignal(detail store.IncidentDetail) bool {
	for _, signal := range detail.Signals {
		if signal.Status == "active" && !signal.Suppressed {
			return true
		}
	}
	return false
}

func middlewareIncidentMatches(detail store.IncidentDetail, target store.Target, namespace string) bool {
	targetType := strings.ToLower(strings.TrimSpace(target.Type))
	targetName := strings.ToLower(strings.TrimSpace(target.Name))
	workload := strings.ToLower(strings.TrimSpace(detail.Incident.Workload))
	if namespace != "" && detail.Incident.Namespace != "" && detail.Incident.Namespace != namespace {
		return false
	}
	if targetType != "" && (workload == targetType || workload == targetName) {
		return true
	}
	for _, signal := range detail.Signals {
		if targetType != "" && strings.EqualFold(strings.TrimSpace(signal.Labels["target_type"]), targetType) {
			return true
		}
	}
	return false
}

func middlewareNamespace(target store.Target) string {
	if target.SecretRef != nil && strings.TrimSpace(target.SecretRef.Namespace) != "" {
		return strings.TrimSpace(target.SecretRef.Namespace)
	}
	return "middleware"
}

func (s *Service) findMiddlewareTarget(
	ctx context.Context,
	clusterID string,
	reference string,
) (store.Target, bool, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return store.Target{}, false, nil
	}
	target, err := s.dependencies.GetTarget(ctx, reference)
	if err == nil {
		if clusterID != "" && target.ClusterID != clusterID {
			return store.Target{}, false, nil
		}
		return target, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return store.Target{}, false, err
	}
	page, err := s.dependencies.ListTargets(ctx, store.TargetFilter{
		Kind:     "middleware",
		Page:     1,
		PageSize: 100,
	})
	if err != nil {
		return store.Target{}, false, err
	}
	for _, target := range page.Items {
		if target.Name != reference {
			continue
		}
		if clusterID != "" && target.ClusterID != "" && target.ClusterID != clusterID {
			continue
		}
		return target, true, nil
	}
	return store.Target{}, false, nil
}

func unhealthyTargetStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "degraded", "unreachable", "down", "critical", "failing", "error":
		return true
	default:
		return false
	}
}

func nonEmptyList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return []string{value}
}
