package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/api"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/bootstrap"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/inspection"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/mcp"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
	"k8s-platform/internal/teststore"
	"k8s-platform/internal/testsupport"
)

type contextClients struct {
	clients  map[string]kubernetes.Interface
	dynamics map[string]dynamic.Interface
}

func (c contextClients) Client(path string, contextName ...string) (kubernetes.Interface, error) {
	contextValue := ""
	if len(contextName) > 0 {
		contextValue = strings.TrimSpace(contextName[0])
	}
	client, ok := c.clients[strings.TrimSpace(path)+"|"+contextValue]
	if !ok {
		return nil, fmt.Errorf("no fake client for %s context %s", path, contextValue)
	}
	return client, nil
}

func (c contextClients) DynamicClient(path string, contextName ...string) (dynamic.Interface, error) {
	contextValue := ""
	if len(contextName) > 0 {
		contextValue = strings.TrimSpace(contextName[0])
	}
	client, ok := c.dynamics[strings.TrimSpace(path)+"|"+contextValue]
	if !ok {
		return nil, fmt.Errorf("no fake dynamic client for %s context %s", path, contextValue)
	}
	return client, nil
}

func dynamicPodClient(name string) dynamic.Interface {
	pod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      name,
			"namespace": "business",
		},
	}}
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			{Group: "", Version: "v1", Resource: "pods"}:   "PodList",
			{Group: "", Version: "v1", Resource: "events"}: "EventList",
		},
		pod,
	)
}

func newMultiClusterRepository(t *testing.T) (*store.Postgres, *convergence.Service) {
	t.Helper()
	repository := teststore.Repository(t)
	redisClient := testsupport.Redis(t)
	assembled, err := bootstrap.NewConvergence(bootstrap.ConvergenceOptions{
		Repository:  repository,
		Redis:       redisClient,
		KubeClients: kube.NewClientFactoryWithClient(fake.NewSimpleClientset()),
		Config:      convergence.DefaultConfig(),
	})
	if err != nil {
		t.Fatalf("assemble convergence: %v", err)
	}
	for _, target := range []store.BootstrapClusterTarget{
		{ID: "tgt-cluster-a", Name: "cluster-a", KubeconfigPath: "/tmp/cluster-a", KubeContext: "ctx-a"},
		{ID: "tgt-cluster-b", Name: "cluster-b", KubeconfigPath: "/tmp/cluster-b", KubeContext: "ctx-b"},
	} {
		if err := repository.EnsureClusterTarget(context.Background(), target); err != nil {
			t.Fatalf("ensure cluster target %s: %v", target.ID, err)
		}
	}
	return repository, assembled.Service
}

func TestMultiClusterSignalsAndIngressStaySeparate(t *testing.T) {
	repository, converger := newMultiClusterRepository(t)
	targetService := targets.NewService(repository, kube.NewClientFactoryWithClient(fake.NewSimpleClientset()), nil)
	signer, err := auth.NewSigner(strings.Repeat("s", 32), "multicluster-e2e", time.Hour)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	handler := api.NewServer(repository, signer, api.Options{
		Version: "multicluster-e2e", Converger: converger, Targets: targetService,
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	tokens := map[string]string{}
	for _, id := range []string{"tgt-cluster-a", "tgt-cluster-b"} {
		token, _, err := targetService.RotateAlertIngress(context.Background(), id)
		if err != nil {
			t.Fatalf("rotate ingress for %s: %v", id, err)
		}
		tokens[id] = token
	}

	payload := `{"status":"firing","alerts":[{"status":"firing","labels":{"alertname":"SameWorkload","namespace":"business","workload":"checkout-api","node":"node-1","severity":"warning"},"annotations":{"summary":"same shape"},"startsAt":"2026-12-14T02:00:00Z","fingerprint":"shared-fingerprint"}]}`
	incidents := map[string]string{}
	for _, id := range []string{"tgt-cluster-a", "tgt-cluster-b"} {
		request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/webhooks/alertmanager/"+id, strings.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+tokens[id])
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("post alert to %s: %v", id, err)
		}
		var body struct {
			Incidents []string `json:"incidents"`
		}
		_ = json.NewDecoder(response.Body).Decode(&body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK || len(body.Incidents) != 1 {
			t.Fatalf("ingress %s status=%d body=%+v", id, response.StatusCode, body)
		}
		incidents[id] = body.Incidents[0]
	}
	if incidents["tgt-cluster-a"] == incidents["tgt-cluster-b"] {
		t.Fatalf("same workload in two clusters was merged: %+v", incidents)
	}
	for id, incidentID := range incidents {
		detail, err := repository.GetIncident(context.Background(), incidentID)
		if err != nil {
			t.Fatalf("load incident %s: %v", incidentID, err)
		}
		if detail.Incident.TargetID != id || !strings.HasPrefix(detail.Incident.GroupKey, id+"|") {
			t.Fatalf("incident %s not scoped to %s: %+v", incidentID, id, detail.Incident)
		}
		wantName := "cluster-a"
		if id == "tgt-cluster-b" {
			wantName = "cluster-b"
		}
		if detail.Incident.TargetName != wantName {
			t.Fatalf("incident %s target name = %q, want %q", incidentID, detail.Incident.TargetName, wantName)
		}
		if len(detail.Signals) != 1 || detail.Signals[0].TargetID != id || !strings.HasPrefix(detail.Signals[0].Fingerprint, id+":") {
			t.Fatalf("signal %s not scoped to %s: %+v", incidentID, id, detail.Signals)
		}
	}
}

type multiClusterInspector struct{}

func (multiClusterInspector) Inspect(context.Context, store.Target, func(string) store.InspectionThreshold) ([]store.InspectionCheck, map[string]any, error) {
	return []store.InspectionCheck{{
		Key: "same_check", Name: "Same check", Status: "crit", Summary: "same finding",
		Detail: "identical check under two clusters",
	}}, nil, nil
}

type recordingEventSink struct {
	inner   kube.EventSink
	mu      sync.Mutex
	targets []string
}

func (s *recordingEventSink) SubmitEvent(ctx context.Context, signal convergence.EventSignal) (store.AlertIngest, error) {
	input := signal.AlertInput()
	s.mu.Lock()
	s.targets = append(s.targets, input.TargetID)
	s.mu.Unlock()
	return s.inner.SubmitEvent(ctx, signal)
}

func (s *recordingEventSink) observed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.targets...)
}

func TestMultiClusterEventWatchersStaySeparate(t *testing.T) {
	repository, converger := newMultiClusterRepository(t)
	now := time.Now().UTC()
	eventA := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "event-a", Namespace: "business", UID: "event-a", CreationTimestamp: metav1.NewTime(now)},
		InvolvedObject: corev1.ObjectReference{Kind: "Deployment", Namespace: "business", Name: "deploy-a", UID: "deploy-a"},
		Reason:         "BackOff", Message: "deploy-a backoff", Type: corev1.EventTypeWarning,
		FirstTimestamp: metav1.NewTime(now), LastTimestamp: metav1.NewTime(now), Count: 1,
	}
	eventB := eventA.DeepCopy()
	eventB.Name, eventB.UID = "event-b", "event-b"
	eventB.InvolvedObject.Name, eventB.InvolvedObject.UID = "deploy-b", "deploy-b"
	eventB.Message = "deploy-b backoff"

	sink := &recordingEventSink{inner: converger}
	watcher := kube.NewEventWatcher(contextClients{clients: map[string]kubernetes.Interface{
		"/tmp/cluster-a|ctx-a": fake.NewSimpleClientset(eventA),
		"/tmp/cluster-b|ctx-b": fake.NewSimpleClientset(eventB),
	}}, nil, sink, nil)
	targetA, err := repository.GetTarget(context.Background(), "tgt-cluster-a")
	if err != nil {
		t.Fatalf("load cluster a: %v", err)
	}
	targetB, err := repository.GetTarget(context.Background(), "tgt-cluster-b")
	if err != nil {
		t.Fatalf("load cluster b: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wait sync.WaitGroup
	for _, target := range []store.Target{targetA, targetB} {
		wait.Add(1)
		go func(target store.Target) {
			defer wait.Done()
			_ = watcher.Run(ctx, target)
		}(target)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(sink.observed()) < 2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	wait.Wait()
	observed := sink.observed()
	if len(observed) != 2 {
		t.Fatalf("event watcher target isolation: %+v", observed)
	}
	ids := map[string]bool{}
	for _, id := range observed {
		ids[id] = true
	}
	if !ids["tgt-cluster-a"] || !ids["tgt-cluster-b"] {
		t.Fatalf("events were not scoped to their cluster: %+v", observed)
	}
}

func TestMultiClusterInspectionAndToolCallsStaySeparate(t *testing.T) {
	repository, converger := newMultiClusterRepository(t)
	redisClient := testsupport.Redis(t)
	first, err := repository.CreateTarget(context.Background(), store.TargetInput{
		Name: "redis-a", Kind: "middleware", ClusterID: "tgt-cluster-a", Type: "redis",
		Address: "redis-a.invalid", Port: 6379,
	})
	if err != nil {
		t.Fatalf("create middleware a: %v", err)
	}
	second, err := repository.CreateTarget(context.Background(), store.TargetInput{
		Name: "redis-b", Kind: "middleware", ClusterID: "tgt-cluster-b", Type: "redis",
		Address: "redis-b.invalid", Port: 6379,
	})
	if err != nil {
		t.Fatalf("create middleware b: %v", err)
	}
	scheduler, err := inspection.NewScheduler(repository, multiClusterInspector{}, converger, inspection.DefaultConfig(), redisClient, nil)
	if err != nil {
		t.Fatalf("new inspection scheduler: %v", err)
	}
	reports, findings, err := scheduler.RunOnce(context.Background(), time.Now().UTC())
	if err != nil {
		t.Fatalf("run inspection: %v", err)
	}
	if len(reports) != 2 || len(findings) != 2 {
		t.Fatalf("inspection reports=%d findings=%d", len(reports), len(findings))
	}
	if findings[0].IncidentID == findings[1].IncidentID {
		t.Fatalf("inspection findings from two targets shared one incident: %+v", findings)
	}
	targetIDs := map[string]bool{}
	for _, finding := range findings {
		targetIDs[finding.TargetID] = true
	}
	if !targetIDs[first.ID] || !targetIDs[second.ID] {
		t.Fatalf("inspection findings not scoped to middleware targets: %+v", findings)
	}

	resources := kube.NewResourceService(contextClients{dynamics: map[string]dynamic.Interface{
		"/tmp/cluster-a|ctx-a": dynamicPodClient("pod-a"),
		"/tmp/cluster-b|ctx-b": dynamicPodClient("pod-b"),
	}})
	mcpServer := mcp.NewServer(repository, mcp.Options{
		Version:       "multicluster-e2e",
		InternalToken: "multicluster-internal",
		Targets:       repository,
		Resources:     resources,
	})
	for targetID, podName := range map[string]string{"tgt-cluster-a": "pod-a", "tgt-cluster-b": "pod-b"} {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"k8s_get","arguments":{"target_id":%q,"namespace":"business","kind":"pod","name":%q}}}`, targetID, podName)
		request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer multicluster-internal")
		recorder := httptest.NewRecorder()
		mcpServer.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), podName) {
			t.Fatalf("tool call for %s status=%d body=%s", targetID, recorder.Code, recorder.Body.String())
		}
	}
}
