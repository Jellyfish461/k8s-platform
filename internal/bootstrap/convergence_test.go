package bootstrap

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

type fixedBootstrapClients struct {
	client kubernetes.Interface
}

func (p fixedBootstrapClients) Client(string, ...string) (kubernetes.Interface, error) {
	return p.client, nil
}

func TestConvergenceAssemblyAndBuiltInSuppression(t *testing.T) {
	ctx := context.Background()
	repository := teststore.Repository(t)
	redisServer, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start redis: %v", err)
	}
	defer redisServer.Close()
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	defer func() { _ = redisClient.Close() }()

	kubeClient := fake.NewSimpleClientset()
	kubeClient.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.33.0"}
	assembled, err := NewConvergence(ConvergenceOptions{
		Repository:  repository,
		Redis:       redisClient,
		KubeClients: fixedBootstrapClients{client: kubeClient},
		Config:      convergence.DefaultConfig(),
	})
	if err != nil {
		t.Fatalf("assemble convergence: %v", err)
	}
	diagnosisCount, suppressionCount, err := SeedRulesWithServices(ctx, assembled.Rules, assembled.Suppression, "", "")
	if err != nil {
		t.Fatalf("seed startup rules: %v", err)
	}
	if diagnosisCount == 0 || suppressionCount != 2 {
		t.Fatalf("seeded rules = diagnosis %d, suppression %d", diagnosisCount, suppressionCount)
	}
	if err := repository.EnsureClusterTarget(ctx, store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/fake-kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}

	start := time.Now().UTC()
	nodeResult, err := assembled.Service.SubmitSignal(ctx, convergence.NewAlertSignal(store.AlertInput{
		Fingerprint: "bootstrap-node-notready",
		Kind:        "alert",
		Source:      "alertmanager",
		Name:        "KubeNodeNotReady",
		Summary:     "node is not ready",
		Severity:    "critical",
		Status:      "firing",
		GroupKey:    "cluster/worker1",
		Namespace:   "",
		Node:        "worker1",
		TargetID:    "tgt-business",
		Labels:      map[string]string{"alertname": "KubeNodeNotReady"},
		StartsAt:    start,
		LastSeen:    start,
	}))
	if err != nil {
		t.Fatalf("ingest node alert: %v", err)
	}
	podObservedAt := start.Add(time.Second)
	podResult, err := assembled.Service.SubmitSignal(ctx, convergence.NewAlertSignal(store.AlertInput{
		Fingerprint: "bootstrap-pod-crashloop",
		Kind:        "alert",
		Source:      "alertmanager",
		Name:        "KubePodCrashLooping",
		Summary:     "pod is crash looping",
		Severity:    "critical",
		Status:      "firing",
		GroupKey:    "cluster/worker1",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-1",
		Node:        "worker1",
		TargetID:    "tgt-business",
		Labels:      map[string]string{"alertname": "KubePodCrashLooping"},
		StartsAt:    podObservedAt,
		LastSeen:    podObservedAt,
	}))
	if err != nil {
		t.Fatalf("ingest pod alert: %v", err)
	}
	if nodeResult.Incident == nil || podResult.Incident == nil || nodeResult.Incident.ID != podResult.Incident.ID {
		t.Fatalf("alerts did not group: node=%+v pod=%+v", nodeResult.Incident, podResult.Incident)
	}

	detail, err := repository.GetIncident(ctx, nodeResult.Incident.ID)
	if err != nil {
		t.Fatalf("get grouped incident: %v", err)
	}
	var podSignal *store.Signal
	for index := range detail.Signals {
		if detail.Signals[index].Name == "KubePodCrashLooping" {
			podSignal = &detail.Signals[index]
		}
	}
	if podSignal == nil || podSignal.SuppressedBy == nil || *podSignal.SuppressedBy == "" || podSignal.SuppressionReason == "" {
		t.Fatalf("assembled suppression did not run: %+v", podSignal)
	}
}
