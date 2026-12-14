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

	summary := deploymentSummary(oldValue, newValue)
	for _, marker := range []string{"副本 1 -> 3", "镜像 api: registry/api:v1 -> registry/api:v2", "环境变量 api 变更"} {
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
	summary = hpaSummary(oldHPA, newHPA)
	if !strings.Contains(summary, "副本范围 1-10 -> 2-20") {
		t.Fatalf("hpa summary = %q", summary)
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
	if isWatchedEventChange(event) {
		t.Fatal("event outside business/middleware was treated as a change clue")
	}
}
