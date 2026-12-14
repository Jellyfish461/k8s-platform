package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"k8s.io/client-go/kubernetes"

	"k8s-platform/internal/operations"
)

func init() {
	operations.AttachToolExecutor("scale_workload", func(ctx context.Context, runtime any, kubeconfig, kubeContext string, params json.RawMessage) (operations.ExecutionOutcome, error) {
		executor, decoded, err := executorFor(runtime, kubeconfig, kubeContext, params)
		if err != nil {
			return operations.ExecutionOutcome{}, err
		}
		result, err := executor.scale(ctx, decoded.client, decoded.params)
		return outcome(result), err
	})
	operations.AttachToolExecutor("restart_workload", func(ctx context.Context, runtime any, kubeconfig, kubeContext string, params json.RawMessage) (operations.ExecutionOutcome, error) {
		executor, decoded, err := executorFor(runtime, kubeconfig, kubeContext, params)
		if err != nil {
			return operations.ExecutionOutcome{}, err
		}
		result, err := executor.restart(ctx, decoded.client, decoded.params)
		return outcome(result), err
	})
	operations.AttachToolExecutor("delete_pod", func(ctx context.Context, runtime any, kubeconfig, kubeContext string, params json.RawMessage) (operations.ExecutionOutcome, error) {
		executor, decoded, err := executorFor(runtime, kubeconfig, kubeContext, params)
		if err != nil {
			return operations.ExecutionOutcome{}, err
		}
		result, err := executor.deletePod(ctx, decoded.client, decoded.params)
		return outcome(result), err
	})
	operations.AttachToolExecutor("rollback_workload", func(ctx context.Context, runtime any, kubeconfig, kubeContext string, params json.RawMessage) (operations.ExecutionOutcome, error) {
		executor, decoded, err := executorFor(runtime, kubeconfig, kubeContext, params)
		if err != nil {
			return operations.ExecutionOutcome{}, err
		}
		result, err := executor.rollback(ctx, decoded.client, decoded.params)
		return outcome(result), err
	})
	operations.AttachToolExecutor("exec_in_pod", func(ctx context.Context, runtime any, kubeconfig, kubeContext string, params json.RawMessage) (operations.ExecutionOutcome, error) {
		executor, decoded, err := executorFor(runtime, kubeconfig, kubeContext, params)
		if err != nil {
			return operations.ExecutionOutcome{}, err
		}
		result, err := executor.exec(ctx, decoded.client, kubeconfig, kubeContext, decoded.params)
		return outcome(result), err
	})
}

type executorContext struct {
	client kubernetes.Interface
	params executionParams
}

func executorFor(runtime any, kubeconfig string, contextName string, raw json.RawMessage) (*KubernetesOperationExecutor, executorContext, error) {
	executor, ok := runtime.(*KubernetesOperationExecutor)
	if !ok {
		return nil, executorContext{}, fmt.Errorf("kubernetes 执行器类型不正确")
	}
	client, err := executor.clientForKubeconfig(kubeconfig, contextName)
	if err != nil {
		return nil, executorContext{}, err
	}
	params, err := executionParamsFrom(raw)
	if err != nil {
		return nil, executorContext{}, err
	}
	return executor, executorContext{client: client, params: params}, nil
}

func (e *KubernetesOperationExecutor) clientForKubeconfig(kubeconfig, contextName string) (kubernetes.Interface, error) {
	if e.client != nil {
		return e.client, nil
	}
	return e.clients.Client(kubeconfig, contextName)
}

func executionParamsFrom(raw json.RawMessage) (executionParams, error) {
	var params executionParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return executionParams{}, fmt.Errorf("解析操作参数: %w", err)
	}
	params.Kind = strings.TrimSpace(params.Kind)
	params.Container = strings.TrimSpace(params.Container)
	return params, nil
}

func outcome(result ExecutionResult) operations.ExecutionOutcome {
	return operations.ExecutionOutcome{Summary: result.Summary, Detail: result.Detail}
}
