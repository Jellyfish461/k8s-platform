package targetresolve

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s-platform/internal/store"
)

type Provider interface {
	GetTarget(ctx context.Context, id string) (store.Target, error)
	ListTargets(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error)
}

func Cluster(ctx context.Context, provider Provider, targetID string) (store.Target, error) {
	if provider == nil {
		return store.Target{}, errors.New("目标服务未配置")
	}
	targetID = strings.TrimSpace(targetID)
	if strings.TrimSpace(targetID) != "" {
		target, err := provider.GetTarget(ctx, targetID)
		if errors.Is(err, store.ErrNotFound) {
			return store.Target{}, fmt.Errorf("目标不存在")
		}
		if err != nil {
			return store.Target{}, fmt.Errorf("读取目标失败")
		}
		if target.Kind != "cluster" {
			return store.Target{}, fmt.Errorf("目标 %s 不是 cluster 类型", targetID)
		}
		return target, nil
	}
	page, err := provider.ListTargets(ctx, store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 2})
	if err != nil {
		return store.Target{}, errors.New("读取 cluster 目标失败")
	}
	switch {
	case len(page.Items) == 0:
		return store.Target{}, errors.New("未配置 cluster 目标")
	case page.Total != 1 || len(page.Items) != 1:
		return store.Target{}, errors.New("cluster 数量不唯一，必须指定 target_id")
	default:
		return page.Items[0], nil
	}
}
