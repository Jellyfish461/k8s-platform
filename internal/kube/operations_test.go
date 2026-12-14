package kube

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestKubernetesExecutorScaleAndDelete(t *testing.T) {
	client := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "business", Generation: 1},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ref(1)},
			Status:     appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 2, AvailableReplicas: 2, Replicas: 2},
		},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "api-x", Namespace: "business"}},
	)
	addDeploymentScaleReactor(client)
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		create := action.(k8stesting.CreateAction)
		if create.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		eviction := create.GetObject().(*policyv1.Eviction)
		err := client.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), eviction.Namespace, eviction.Name)
		return true, nil, err
	})
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client)
	scale, err := executor.Execute(context.Background(), ExecutionRequest{
		Tool: "scale_workload", Kubeconfig: "/tmp/kubeconfig",
		Params: []byte(`{"namespace":"business","kind":"Deployment","workload":"api","replicas":2}`),
	})
	if err != nil {
		t.Fatalf("scale: %v", err)
	}
	if scale.Summary == "" || scale.Detail["replicas"] != int32(2) {
		t.Fatalf("scale result = %+v", scale)
	}
	deployment, err := client.AppsV1().Deployments("business").Get(context.Background(), "api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get scale: %v", err)
	}
	if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 2 {
		t.Fatalf("replicas = %d, want 2", deployment.Spec.Replicas)
	}

	deleted, err := executor.Execute(context.Background(), ExecutionRequest{
		Tool: "delete_pod", Kubeconfig: "/tmp/kubeconfig",
		Params: []byte(`{"namespace":"business","pod":"api-x"}`),
	})
	if err != nil {
		t.Fatalf("delete pod: %v", err)
	}
	if deleted.Detail["pod"] != "api-x" {
		t.Fatalf("delete result = %+v", deleted)
	}
	if _, err := client.CoreV1().Pods("business").Get(context.Background(), "api-x", metav1.GetOptions{}); err == nil {
		t.Fatal("pod still exists")
	}
}

func TestKubernetesExecutorRestartPatchesTemplate(t *testing.T) {
	client := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "business", Generation: 1},
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ref(1)},
		Status:     appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 1, AvailableReplicas: 1, Replicas: 1},
	})
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client)
	result, err := executor.Execute(context.Background(), ExecutionRequest{
		Tool: "restart_workload", Kubeconfig: "/tmp/kubeconfig",
		Params: []byte(`{"namespace":"business","kind":"Deployment","workload":"api"}`),
	})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if result.Detail["workload"] != "api" {
		t.Fatalf("restart result = %+v", result)
	}
	deployment, err := client.AppsV1().Deployments("business").Get(context.Background(), "api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	if deployment.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] == "" {
		t.Fatal("restart annotation not applied")
	}
}

func TestKubernetesExecutorRollbackUsesOwnedRevision(t *testing.T) {
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name: "api", Namespace: "business", UID: types.UID("deployment-uid"),
		Generation: 1,
	},
		Spec:   appsv1.DeploymentSpec{Replicas: int32Ref(1)},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 1, AvailableReplicas: 1, Replicas: 1},
	}
	previous := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "api-old", Namespace: "business",
			Annotations:       map[string]string{"deployment.kubernetes.io/revision": "1"},
			CreationTimestamp: metav1.NewTime(metav1.Now().Add(-time.Hour)),
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "Deployment", Name: deployment.Name, UID: deployment.UID, Controller: boolRef(true),
			}},
		},
		Spec: appsv1.ReplicaSetSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"version": "old"}},
		}},
	}
	current := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "api-new", Namespace: "business",
			Annotations: map[string]string{"deployment.kubernetes.io/revision": "2"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "Deployment", Name: deployment.Name, UID: deployment.UID, Controller: boolRef(true),
			}},
		},
	}
	client := fake.NewSimpleClientset(deployment, previous, current)
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client)
	result, err := executor.Execute(context.Background(), ExecutionRequest{
		Tool: "rollback_workload", Kubeconfig: "/tmp/kubeconfig",
		Params: []byte(`{"namespace":"business","kind":"Deployment","workload":"api","revision":1}`),
	})
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if result.Detail["revision"] != int64(1) {
		t.Fatalf("rollback result = %+v", result)
	}
	updated, err := client.AppsV1().Deployments("business").Get(context.Background(), "api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get rolled back deployment: %v", err)
	}
	if updated.Spec.Template.Labels["version"] != "old" {
		t.Fatalf("template labels = %+v", updated.Spec.Template.Labels)
	}
}

func TestKubernetesExecutorExecResolvesPodBeforeTransport(t *testing.T) {
	client := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api-x", Namespace: "business"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
	})
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client)
	_, err := executor.Execute(context.Background(), ExecutionRequest{
		Tool: "exec_in_pod", Kubeconfig: "/tmp/not-found-kubeconfig",
		Params: []byte(`{"namespace":"business","pod":"api-x","command":["sh","-c","true"]}`),
	})
	if err == nil || !strings.Contains(err.Error(), "加载业务集群配置") {
		t.Fatalf("exec error = %v", err)
	}
}

func boolRef(value bool) *bool {
	return &value
}

func int32Ref(value int32) *int32 {
	return &value
}

func addDeploymentScaleReactor(client *fake.Clientset) {
	client.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		get := action.(k8stesting.GetAction)
		if get.GetSubresource() != "scale" {
			return false, nil, nil
		}
		object, err := client.Tracker().Get(appsv1.SchemeGroupVersion.WithResource("deployments"), get.GetNamespace(), get.GetName())
		if err != nil {
			return true, nil, err
		}
		deployment := object.(*appsv1.Deployment)
		replicas := int32(1)
		if deployment.Spec.Replicas != nil {
			replicas = *deployment.Spec.Replicas
		}
		return true, &autoscalingv1.Scale{
			ObjectMeta: metav1.ObjectMeta{Name: deployment.Name, Namespace: deployment.Namespace},
			Spec:       autoscalingv1.ScaleSpec{Replicas: replicas},
		}, nil
	})
	client.PrependReactor("update", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		update := action.(k8stesting.UpdateAction)
		if update.GetSubresource() != "scale" {
			return false, nil, nil
		}
		scale := update.GetObject().(*autoscalingv1.Scale)
		object, err := client.Tracker().Get(appsv1.SchemeGroupVersion.WithResource("deployments"), update.GetNamespace(), scale.Name)
		if err != nil {
			return true, nil, err
		}
		deployment := object.(*appsv1.Deployment)
		deployment.Spec.Replicas = int32Ref(scale.Spec.Replicas)
		if err := client.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), deployment, update.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, scale, nil
	})
}

type manualClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []chan time.Time
	started chan struct{}
}

func newManualClock() *manualClock {
	return &manualClock{
		now:     time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
		started: make(chan struct{}, 1),
	}
}

func (clock *manualClock) Now() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.now
}

func (clock *manualClock) After(time.Duration) <-chan time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	waiter := make(chan time.Time, 1)
	clock.waiters = append(clock.waiters, waiter)
	select {
	case clock.started <- struct{}{}:
	default:
	}
	return waiter
}

func (clock *manualClock) Step(delta time.Duration) bool {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	clock.now = clock.now.Add(delta)
	if len(clock.waiters) == 0 {
		return false
	}
	waiter := clock.waiters[0]
	clock.waiters = clock.waiters[1:]
	waiter <- clock.now
	return true
}

func TestKubernetesExecutorRestartWaitsForConvergence(t *testing.T) {
	client := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: "api", Namespace: "business", Generation: 1,
			Labels: map[string]string{"app": "api"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ref(1),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
		},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1},
	})
	clock := newManualClock()
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client).
		WithConvergence(clock, 10*time.Second, time.Second)
	result := make(chan error, 1)
	go func() {
		_, err := executor.Execute(context.Background(), ExecutionRequest{
			Tool: "restart_workload", Kubeconfig: "/tmp/kubeconfig",
			Params: []byte(`{"namespace":"business","kind":"Deployment","workload":"api"}`),
		})
		result <- err
	}()
	<-clock.started
	deployment, err := client.AppsV1().Deployments("business").Get(context.Background(), "api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	deployment.Status = appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 1, AvailableReplicas: 1, Replicas: 1}
	if _, err := client.AppsV1().Deployments("business").UpdateStatus(context.Background(), deployment, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update status: %v", err)
	}
	if !clock.Step(time.Second) {
		t.Fatal("expected waiter")
	}
	if err := <-result; err != nil {
		t.Fatalf("restart convergence: %v", err)
	}
}

func TestKubernetesExecutorRolloutTimeoutIncludesStuckPod(t *testing.T) {
	client := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name: "api", Namespace: "business", Generation: 2,
				Labels: map[string]string{"app": "api"},
			},
			Spec: appsv1.DeploymentSpec{
				Replicas: int32Ref(2),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
			},
			Status: appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 1, AvailableReplicas: 1, Replicas: 2},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "api-stuck", Namespace: "business", Labels: map[string]string{"app": "api"}},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type: corev1.PodReady, Status: corev1.ConditionFalse,
				}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "api",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason: "CrashLoopBackOff", Message: "back-off restarting failed container",
					}},
				}},
			},
		},
	)
	clock := newManualClock()
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client).
		WithConvergence(clock, 2*time.Second, time.Second)
	result := make(chan error, 1)
	go func() {
		_, err := executor.Execute(context.Background(), ExecutionRequest{
			Tool: "restart_workload", Kubeconfig: "/tmp/kubeconfig",
			Params: []byte(`{"namespace":"business","kind":"Deployment","workload":"api"}`),
		})
		result <- err
	}()
	<-clock.started
	for clock.Step(time.Second) {
	}
	err := <-result
	if err == nil {
		t.Fatal("expected convergence timeout")
	}
	convergence, ok := err.(*ConvergenceError)
	if !ok {
		t.Fatalf("error type = %T: %v", err, err)
	}
	if convergence.Desired != 2 || convergence.Updated != 1 || convergence.Available != 1 {
		t.Fatalf("convergence counts = %+v", convergence)
	}
	if len(convergence.StuckPods) != 1 || !strings.Contains(convergence.StuckPods[0]["reason"], "CrashLoopBackOff") {
		t.Fatalf("stuck pods = %+v", convergence.StuckPods)
	}
	if !strings.Contains(err.Error(), "卡在 Pod api-stuck") {
		t.Fatalf("error message = %s", err.Error())
	}
}

func TestKubernetesExecutorScaleRejectsHPA(t *testing.T) {
	client := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "business", Generation: 1},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ref(1)},
		},
		&autoscalingv2.HorizontalPodAutoscaler{
			ObjectMeta: metav1.ObjectMeta{Name: "api-hpa", Namespace: "business"},
			Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
				ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: "Deployment", Name: "api"},
			},
		},
	)
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client)
	_, err := executor.Execute(context.Background(), ExecutionRequest{
		Tool: "scale_workload", Kubeconfig: "/tmp/kubeconfig",
		Params: []byte(`{"namespace":"business","kind":"Deployment","workload":"api","replicas":3}`),
	})
	if err == nil || !strings.Contains(err.Error(), "受 HPA api-hpa 管理") {
		t.Fatalf("scale error = %v", err)
	}
}

func TestKubernetesExecutorDeletePodReportsPDBRejection(t *testing.T) {
	client := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "api-x", Namespace: "business"}},
	)
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.CreateAction).GetSubresource() != "eviction" {
			return false, nil, nil
		}
		return true, nil, kerrors.NewTooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.", 1)
	})
	executor := NewKubernetesOperationExecutorWithClient(&ClientFactory{}, client)
	_, err := executor.Execute(context.Background(), ExecutionRequest{
		Tool: "delete_pod", Kubeconfig: "/tmp/kubeconfig",
		Params: []byte(`{"namespace":"business","pod":"api-x"}`),
	})
	if err == nil || !strings.Contains(err.Error(), "PodDisruptionBudget") {
		t.Fatalf("delete error = %v", err)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("%s/%s", "business", "api-x")) {
		t.Fatalf("delete error missing pod: %v", err)
	}
}
