package incidentcontext

import (
	"context"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

type ChangeLister interface {
	ListChanges(ctx context.Context, filter store.ChangeFilter) (store.ChangePage, error)
}

func Changes(
	ctx context.Context,
	lister ChangeLister,
	detail store.IncidentDetail,
	targetID string,
	now time.Time,
) []store.ChangeEvent {
	targetID = strings.TrimSpace(targetID)
	namespace := strings.TrimSpace(detail.Incident.Namespace)
	workload := strings.TrimSpace(detail.Incident.Workload)
	node := strings.TrimSpace(detail.Incident.Node)
	recent := make([]store.ChangeEvent, 0)
	if targetID != "" && (namespace != "" || workload != "" || node != "") {
		filter := store.ChangeFilter{
			TargetID: targetID,
			From:     now.UTC().Add(-time.Hour),
			To:       now.UTC(),
			Limit:    50,
		}
		if workload != "" {
			filter.Namespace = namespace
			filter.Workload = workload
		} else if node != "" {
			filter.Limit = 500
		} else {
			filter.Namespace = namespace
		}
		if page, err := lister.ListChanges(ctx, filter); err == nil {
			for _, change := range page.Items {
				if workload == "" && node != "" &&
					(!strings.EqualFold(strings.TrimSpace(change.ObjectKind), "node") ||
						strings.TrimSpace(change.Name) != node) {
					continue
				}
				recent = append(recent, change)
				if len(recent) == 50 {
					break
				}
			}
		}
	}
	changes := make([]store.ChangeEvent, 0, len(recent)+len(detail.Changes))
	seen := make(map[string]struct{}, len(recent)+len(detail.Changes))
	for _, group := range [][]store.ChangeEvent{recent, detail.Changes} {
		for _, change := range group {
			if _, exists := seen[change.ID]; exists {
				continue
			}
			seen[change.ID] = struct{}{}
			changes = append(changes, change)
		}
	}
	return changes
}
