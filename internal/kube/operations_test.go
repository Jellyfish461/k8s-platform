package kube

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

func TestKubernetesExecutorScaleAndDelete(t *testing.T) {
	client := fake.NewSimpleClientset(
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "business"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "api-x", Namespace: "business"}},
	)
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
	client := fake.NewSimpleClientset(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "business"}})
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
	}}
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
