package kube

import (
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestDeploymentChangeSummary(t *testing.T) {
	replicasOne := int32(1)
	replicasThree := int32(3)
	oldValue := &appsv1.Deployment{
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicasOne,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "api", Image: "registry/api:v1",
			}}}},
		},
	}
	newValue := oldValue.DeepCopy()
	newValue.Spec.Replicas = &replicasThree
	newValue.Spec.Template.Spec.Containers[0].Image = "registry/api:v2"
	newValue.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "MODE", Value: "canary"}}
	newValue.Spec.Template.Annotations = map[string]string{"kubectl.kubernetes.io/restartedAt": "2026-12-14T00:00:00Z"}

	summary := deploymentSummary(oldValue, newValue)
	for _, marker := range []string{"Pod 模板注解变更", "副本 1 -> 3", "镜像 api: registry/api:v1 -> registry/api:v2", "环境变量 api 变更"} {
		if !strings.Contains(summary, marker) {
			t.Fatalf("summary %q missing %q", summary, marker)
		}
	}
	if summary := deploymentSummary(newValue, newValue.DeepCopy()); summary != "" {
		t.Fatalf("status-only change produced summary %q", summary)
	}
}

func TestConfigMapAndHPAChangeSummaries(t *testing.T) {
	oldConfig := &corev1.ConfigMap{Data: map[string]string{"mode": "v1", "old": "x"}}
	newConfig := &corev1.ConfigMap{Data: map[string]string{"mode": "v2", "new": "y"}}
	summary := configMapSummary(oldConfig, newConfig)
	for _, marker := range []string{"新增键 new", "删除键 old", "修改键 mode"} {
		if !strings.Contains(summary, marker) {
			t.Fatalf("config summary %q missing %q", summary, marker)
		}
	}

	minOne := int32(1)
	minTwo := int32(2)
	oldHPA := &autoscalingv2.HorizontalPodAutoscaler{Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
		MinReplicas: &minOne, MaxReplicas: 10,
	}}
	newHPA := oldHPA.DeepCopy()
	newHPA.Spec.MinReplicas = &minTwo
	newHPA.Spec.MaxReplicas = 20
	newHPA.Spec.ScaleTargetRef.Name = "checkout-api"
	summary = hpaSummary(oldHPA, newHPA)
	if !strings.Contains(summary, "副本范围 1-10 -> 2-20") {
		t.Fatalf("hpa summary = %q", summary)
	}
	if labels := hpaLabels(newHPA); labels["workload"] != "checkout-api" {
		t.Fatalf("hpa labels = %+v", labels)
	}
}

func TestNodeReadyChangeAndChangeClue(t *testing.T) {
	oldNode := &corev1.Node{Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{
		Type: corev1.NodeReady, Status: corev1.ConditionTrue,
	}}}}
	newNode := oldNode.DeepCopy()
	newNode.Status.Conditions[0].Status = corev1.ConditionFalse
	if summary := nodeSummary(oldNode, newNode); !strings.Contains(summary, "Ready True -> False") {
		t.Fatalf("node summary = %q", summary)
	}
	event := &corev1.Event{
		Type: corev1.EventTypeNormal, Reason: "ScalingReplicaSet",
		InvolvedObject: corev1.ObjectReference{Kind: "Deployment", Namespace: "business", Name: "api"},
		LastTimestamp:  metav1.NewTime(time.Now().UTC()),
	}
	if !isWatchedEventChange(event) {
		t.Fatal("scaling event was not treated as a change clue")
	}
	event.Namespace = "monitoring"
	event.InvolvedObject.Namespace = "monitoring"
	if !isWatchedEventChange(event) {
		t.Fatal("change clues should not be restricted to business/middleware")
	}
	event.Namespace = ""
	event.InvolvedObject.Namespace = ""
	if isWatchedEventChange(event) {
		t.Fatal("namespace-less workload event was treated as a change clue")
	}
}

func TestObjectActorAndConfigMapWorkloadReference(t *testing.T) {
	older := metav1.NewTime(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC))
	newer := metav1.NewTime(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC))
	latest := metav1.NewTime(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	config := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name:      "checkout-config",
		Namespace: "business",
		ManagedFields: []metav1.ManagedFieldsEntry{
			{Manager: "kubectl-create", Time: &older, Operation: metav1.ManagedFieldsOperationUpdate},
			{Manager: "kube-controller-manager", Subresource: "status", Time: &newer, Operation: metav1.ManagedFieldsOperationUpdate},
			{Manager: "kubectl-client-side-apply", Time: &newer, Operation: metav1.ManagedFieldsOperationUpdate},
			{Manager: "hpa-controller", Subresource: "scale", Time: &latest, Operation: metav1.ManagedFieldsOperationUpdate},
		},
	}}
	if actor := objectActor(config); actor != "hpa-controller" {
		t.Fatalf("object actor = %q", actor)
	}

	template := corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
		Name: "api",
		EnvFrom: []corev1.EnvFromSource{{
			ConfigMapRef: &corev1.ConfigMapEnvSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: "checkout-config"},
			},
		}},
	}}}}
	if !podTemplateReferencesConfigMap(template, "checkout-config") {
		t.Fatal("ConfigMap envFrom reference was not detected")
	}
	if podTemplateReferencesConfigMap(template, "other-config") {
		t.Fatal("unrelated ConfigMap was treated as referenced")
	}
}
