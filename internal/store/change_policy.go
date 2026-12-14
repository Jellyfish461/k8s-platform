package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"k8s-platform/internal/policy"
)

func (p *Postgres) GetChangePolicy(ctx context.Context) (policy.ChangePolicy, error) {
	row := p.db.QueryRowContext(ctx, `
		SELECT namespace_concurrency, freeze_windows, updated_at
		FROM change_policy
		WHERE id = 1
	`)
	var result policy.ChangePolicy
	var windows []byte
	if err := row.Scan(&result.NamespaceConcurrency, &windows, &result.UpdatedAt); err != nil {
		return policy.ChangePolicy{}, fmt.Errorf("get change policy: %w", err)
	}
	if len(windows) > 0 {
		if err := json.Unmarshal(windows, &result.FreezeWindows); err != nil {
			return policy.ChangePolicy{}, fmt.Errorf("decode freeze windows: %w", err)
		}
	}
	if result.FreezeWindows == nil {
		result.FreezeWindows = []policy.FreezeWindow{}
	}
	result.UpdatedAt = result.UpdatedAt.UTC()
	return result, nil
}

func (p *Postgres) SaveChangePolicy(ctx context.Context, value policy.ChangePolicy, updatedBy string) (policy.ChangePolicy, error) {
	windows, err := json.Marshal(value.FreezeWindows)
	if err != nil {
		return policy.ChangePolicy{}, fmt.Errorf("encode freeze windows: %w", err)
	}
	var updatedByID any
	if updatedBy != "" {
		updatedByID = updatedBy
	}
	if _, err := p.db.ExecContext(ctx, `
		UPDATE change_policy
		SET namespace_concurrency = $1, freeze_windows = $2, updated_by = $3, updated_at = now()
		WHERE id = 1
	`, value.NamespaceConcurrency, windows, updatedByID); err != nil {
		return policy.ChangePolicy{}, fmt.Errorf("save change policy: %w", err)
	}
	return p.GetChangePolicy(ctx)
}

func NormalizeFreezeWindows(windows []policy.FreezeWindow, now time.Time) ([]policy.FreezeWindow, error) {
	result := make([]policy.FreezeWindow, 0, len(windows))
	for index, window := range windows {
		if window.TargetID == "" && window.Namespace == "" {
			return nil, fmt.Errorf("第 %d 个冻结窗口必须指定目标或命名空间", index+1)
		}
		if window.StartsAt.IsZero() || window.EndsAt.IsZero() || !window.StartsAt.Before(window.EndsAt) {
			return nil, fmt.Errorf("第 %d 个冻结窗口时间无效", index+1)
		}
		if window.EndsAt.Before(now) {
			continue
		}
		if window.ID == "" {
			window.ID = fmt.Sprintf("freeze-%d", now.UnixNano()+int64(index))
		}
		window.StartsAt = window.StartsAt.UTC()
		window.EndsAt = window.EndsAt.UTC()
		result = append(result, window)
	}
	return result, nil
}
