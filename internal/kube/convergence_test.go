package kube

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func TestRolloutStateUsesAvailableReplicas(t *testing.T) {
	tests := []struct {
		name          string
		kind          string
		nameForObject string
		object        runtime.Object
		wantConverged bool
		wantAvailable int32
	}{
		{
			name:          "statefulset ready replicas are not available",
			kind:          "StatefulSet",
			nameForObject: "db",
			object: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "business", Generation: 1},
				Spec:       appsv1.StatefulSetSpec{Replicas: int32Ref(2)},
				Status: appsv1.StatefulSetStatus{
					ObservedGeneration: 1,
					UpdatedReplicas:    2,
					ReadyReplicas:      2,
					AvailableReplicas:  1,
					CurrentRevision:    "rev-1",
					UpdateRevision:     "rev-1",
				},
			},
			wantConverged: false,
			wantAvailable: 1,
		},
		{
			name:          "statefulset available replicas converge",
			kind:          "StatefulSet",
			nameForObject: "db",
			object: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "business", Generation: 1},
				Spec:       appsv1.StatefulSetSpec{Replicas: int32Ref(2)},
				Status: appsv1.StatefulSetStatus{
					ObservedGeneration: 1,
					UpdatedReplicas:    2,
					ReadyReplicas:      2,
					AvailableReplicas:  2,
					CurrentRevision:    "rev-1",
					UpdateRevision:     "rev-1",
				},
			},
			wantConverged: true,
			wantAvailable: 2,
		},
		{
			name:          "deployment available replicas converge",
			kind:          "Deployment",
			nameForObject: "api",
			object: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "business", Generation: 1},
				Spec:       appsv1.DeploymentSpec{Replicas: int32Ref(2)},
				Status: appsv1.DeploymentStatus{
					ObservedGeneration: 1,
					UpdatedReplicas:    2,
					AvailableReplicas:  2,
				},
			},
			wantConverged: true,
			wantAvailable: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(tt.object)
			state, converged, err := rolloutState(
				context.Background(),
				client,
				tt.kind,
				"business",
				tt.nameForObject,
				func(context.Context, kubernetes.Interface, string, string, *metav1.LabelSelector) []map[string]string {
					return nil
				},
			)
			if err != nil {
				t.Fatalf("rolloutState() error = %v", err)
			}
			if converged != tt.wantConverged {
				t.Fatalf("converged = %v, want %v", converged, tt.wantConverged)
			}
			if state.available != tt.wantAvailable {
				t.Fatalf("available = %d, want %d", state.available, tt.wantAvailable)
			}
		})
	}
}
