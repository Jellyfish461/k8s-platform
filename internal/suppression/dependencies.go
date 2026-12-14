package suppression

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s-platform/internal/store"
)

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

	decisions := make([]Decision, 0, len(active))
	for _, edge := range cluster.Profile.DependencyEdges {
		if !edgeMatchesIncident(edge, detail.Incident) {
			continue
		}
		suppressedBy, reason, unhealthy, err := s.upstreamUnhealthy(ctx, cluster, detail.Incident, edge)
		if err != nil {
			return nil, err
		}
		if !unhealthy {
			continue
		}
		for _, signal := range active {
			decisions = append(decisions, Decision{
				SignalID:         signal.ID,
				SuppressedBy:     suppressedBy,
				RuleID:           "dependency:" + edge.UpstreamKind + ":" + edge.Upstream,
				RuleName:         "依赖上游不健康",
				Reason:           reason,
				ExternalUpstream: true,
			})
		}
	}
	return decisions, nil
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
) (string, string, bool, error) {
	switch edge.UpstreamKind {
	case "middleware":
		target, found, err := s.findMiddlewareTarget(ctx, cluster.ID, edge.Upstream)
		if err != nil || !found {
			return "", "", false, err
		}
		if !unhealthyTargetStatus(target.Status) {
			return "", "", false, nil
		}
		reason := strings.TrimSpace(edge.Reason)
		if reason == "" {
			reason = fmt.Sprintf(
				"上游中间件 %s 状态为 %s，抑制下游工作负载 %s/%s 的相关信号",
				target.Name, target.Status, incident.Namespace, incident.Workload,
			)
		}
		return target.ID, reason, true, nil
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
			return "", "", false, err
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
			return upstream.ID, reason, true, nil
		}
		return "", "", false, nil
	default:
		return "", "", false, nil
	}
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
