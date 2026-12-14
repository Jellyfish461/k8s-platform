package suppression

import (
	"sort"
	"strings"

	"k8s-platform/internal/store"
)

type Decision struct {
	SignalID         string
	SuppressedBy     string
	RuleID           string
	RuleName         string
	Reason           string
	ExternalUpstream bool
}

func Evaluate(detail store.IncidentDetail, definitions []Rule) []Decision {
	rules := make([]Rule, 0, len(definitions))
	for _, rule := range definitions {
		if rule.EnabledValue() {
			rules = append(rules, rule)
		}
	}
	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].Priority != rules[j].Priority {
			return rules[i].Priority > rules[j].Priority
		}
		return rules[i].ID < rules[j].ID
	})

	active := make([]store.Signal, 0, len(detail.Signals))
	for _, signal := range detail.Signals {
		if signal.Status == "active" && !signal.Suppressed {
			active = append(active, signal)
		}
	}

	decisions := make([]Decision, 0)
	for _, target := range detail.Signals {
		if target.Status != "active" || target.Suppressed {
			continue
		}
		matched := false
		for _, rule := range rules {
			for _, upstream := range active {
				if upstream.ID == target.ID {
					continue
				}
				if !rule.Trigger.Matches(upstream) || !rule.Target.Matches(target) {
					continue
				}
				if !scopeMatches(rule.Scope, upstream, target) {
					continue
				}
				decisions = append(decisions, Decision{
					SignalID:     target.ID,
					SuppressedBy: upstream.ID,
					RuleID:       rule.ID,
					RuleName:     rule.Name,
					Reason:       rule.Reason,
				})
				matched = true
				break
			}
			if matched {
				break
			}
		}
	}
	return decisions
}

func scopeMatches(scope string, upstream, target store.Signal) bool {
	switch scope {
	case "node":
		upstreamNode := signalNode(upstream)
		targetNode := signalNode(target)
		return upstreamNode != "" && targetNode != "" && upstreamNode == targetNode
	default:
		return false
	}
}

func signalNode(signal store.Signal) string {
	if node := strings.TrimSpace(signal.Node); node != "" {
		return node
	}
	for _, key := range []string{"node", "kubernetes_node"} {
		if node := strings.TrimSpace(signal.Labels[key]); node != "" {
			return node
		}
	}
	return ""
}
