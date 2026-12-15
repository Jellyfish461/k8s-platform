package inspection

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/store"
)

type clusterClients struct {
	client kubernetes.Interface
}

func (clients clusterClients) Client(string, ...string) (kubernetes.Interface, error) {
	return clients.client, nil
}

func TestClusterInspectorBuildsHealthChecks(t *testing.T) {
	now := time.Now().UTC()
	certificate := testCertificatePEM(t, now.Add(3*24*time.Hour))
	client := fake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-ready"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{
			Type: corev1.NodeReady, Status: corev1.ConditionTrue,
		}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-notready"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{
			Type: corev1.NodeReady, Status: corev1.ConditionFalse,
		}}}},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "checkout-pending", Namespace: "business", Labels: map[string]string{"app": "checkout-api"}},
			Status:     corev1.PodStatus{Phase: corev1.PodPending},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "payments-pending", Namespace: "payments", Labels: map[string]string{"app": "payments-api"}},
			Status:     corev1.PodStatus{Phase: corev1.PodPending},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "order-crash", Namespace: "business", Labels: map[string]string{"app": "order-api"}},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "api", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
				}},
			},
		},
		&corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "business"},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "checkout-tls", Namespace: "business"},
			Type:       corev1.SecretTypeTLS,
			Data:       map[string][]byte{"tls.crt": certificate},
		},
	)
	promQL := make(chan string, 1)
	prometheus := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		promQL <- request.URL.Query().Get("query")
		_, _ = writer.Write([]byte(`{"status":"success","data":{"result":[{"metric":{"namespace":"business","persistentvolumeclaim":"data"},"value":[1,"85.5"]}]}}`))
	}))
	defer prometheus.Close()

	inspector := NewClusterInspector(clusterClients{client: client})
	checks, _, err := inspector.Inspect(context.Background(), store.Target{
		ID: "tgt-cluster", Name: "business", Kind: "cluster", PrometheusURL: prometheus.URL,
	}, DefaultConfig().Threshold)
	if err != nil {
		t.Fatalf("inspect cluster: %v", err)
	}
	if len(checks) != 5 {
		t.Fatalf("checks = %+v", checks)
	}
	byKey := map[string]store.InspectionCheck{}
	for _, check := range checks {
		byKey[check.Key] = check
	}
	if status := byKey["cluster.nodes_not_ready"].Status; status != "warn" {
		t.Fatalf("node status = %q", status)
	}
	if status := byKey["cluster.pending_workloads"].Status; status != "warn" {
		t.Fatalf("pending status = %q", status)
	}
	if !strings.Contains(byKey["cluster.pending_workloads"].Summary, "payments/payments-api") {
		t.Fatalf("pending summary missed non-business namespace: %q", byKey["cluster.pending_workloads"].Summary)
	}
	if status := byKey["cluster.crashloop_workloads"].Status; status != "warn" {
		t.Fatalf("crashloop status = %q", status)
	}
	crashloop := byKey["cluster.crashloop_workloads"]
	if crashloop.Details["namespace"] != "business" || crashloop.Details["workload"] != "order-api" {
		t.Fatalf("crashloop object identity = %+v", crashloop.Details)
	}
	if status := byKey["cluster.pvc_used_percent"].Status; status != "warn" {
		t.Fatalf("pvc status = %q", status)
	}
	pvc := byKey["cluster.pvc_used_percent"]
	if !strings.Contains(pvc.Summary, "business/data") ||
		pvc.Details["namespace"] != "business" || pvc.Details["object_key"] != "business/data" {
		t.Fatalf("pvc object identity = summary %q details %+v", pvc.Summary, pvc.Details)
	}
	if query := <-promQL; !strings.Contains(query, "by (namespace, persistentvolumeclaim)") {
		t.Fatalf("pvc query lost object labels: %s", query)
	}
	if status := byKey["cluster.certificate_expiry_days"].Status; status != "crit" {
		t.Fatalf("certificate status = %q", status)
	}
}

func TestClusterInspectorNodeReadyAndEmptyCluster(t *testing.T) {
	client := fake.NewSimpleClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-ready"},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{
			Type: corev1.NodeReady, Status: corev1.ConditionTrue,
		}}},
	})
	inspector := NewClusterInspector(clusterClients{client: client})
	checks, _, err := inspector.Inspect(context.Background(), store.Target{
		ID: "tgt-cluster", Name: "business", Kind: "cluster",
	}, DefaultConfig().Threshold)
	if err != nil {
		t.Fatalf("inspect cluster: %v", err)
	}
	for _, check := range checks {
		switch check.Key {
		case "cluster.nodes_not_ready", "cluster.pending_workloads", "cluster.crashloop_workloads":
			if check.Status != "ok" {
				t.Fatalf("%s status = %q, want ok", check.Key, check.Status)
			}
		}
	}
}

func testCertificatePEM(t *testing.T, notAfter time.Time) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
