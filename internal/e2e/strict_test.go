package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/api"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/bootstrap"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/inspection"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/mcp"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/operationexecutor"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/remediation"
	"k8s-platform/internal/situational"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
	"k8s-platform/internal/teststore"
	"k8s-platform/internal/testsupport"
)

const (
	strictInternalToken = "strict-internal-token"
	businessTargetID    = "tgt-business"
)

type controlledClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *controlledClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *controlledClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

func (c *controlledClock) After(delta time.Duration) <-chan time.Time {
	c.Advance(delta)
	ready := make(chan time.Time, 1)
	ready <- c.Now()
	return ready
}

type llmServer struct {
	server           *httptest.Server
	mu               sync.Mutex
	requestsMade     int
	requests         []map[string]any
	incidentID       string
	knowledgeEntryID string
	approvalPhase    int
	invalidResponses int
}

func (l *llmServer) prompt(body map[string]any) string {
	encoded, _ := json.Marshal(body)
	return string(encoded)
}

func (l *llmServer) requestsCount(promptText string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	count := 0
	for _, request := range l.requests {
		encoded, _ := json.Marshal(request)
		if strings.Contains(string(encoded), promptText) {
			count++
		}
	}
	return count
}

func (l *llmServer) promptContaining(promptText string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for index := len(l.requests) - 1; index >= 0; index-- {
		encoded, _ := json.Marshal(l.requests[index])
		if !strings.Contains(string(encoded), promptText) {
			continue
		}
		messages, _ := l.requests[index]["messages"].([]any)
		parts := make([]string, 0, len(messages))
		for _, item := range messages {
			message, _ := item.(map[string]any)
			if message == nil {
				continue
			}
			content, _ := json.Marshal(message["content"])
			parts = append(parts, string(content))
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

type strictEnvironment struct {
	router        http.Handler
	platform      *httptest.Server
	mcpServer     *httptest.Server
	llm           *llmServer
	repository    *store.Postgres
	redis         *redis.Client
	signer        *auth.Signer
	sessionSigner *auth.SessionSigner
	convergence   *convergence.Service
	clock         *controlledClock
	adminToken    string
	viewerToken   string
	approverToken string
	adminID       string
	viewerID      string
	approverID    string
	agent         *agentProcess
}

type agentProcess struct {
	command *exec.Cmd
	logs    *bytes.Buffer
	url     string
	done    chan error
}

func TestStrictPlatformMCPAgentSuite(t *testing.T) {
	ctx := context.Background()
	repository := teststore.Repository(t)
	redisClient := testsupport.Redis(t)
	clock := &controlledClock{now: time.Now().UTC().Truncate(time.Second)}
	kubeClient := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "checkout-api", Namespace: "business", Labels: map[string]string{"app": "checkout-api"}},
			Spec: appsv1.DeploymentSpec{
				Replicas: int32Pointer(2),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "checkout-api"}},
				Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "checkout-api"}}},
			},
			Status: appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 2, AvailableReplicas: 2, Replicas: 2},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "checkout-api-strict", Namespace: "business", Labels: map[string]string{"app": "checkout-api"}},
			Spec:       corev1.PodSpec{NodeName: "node-strict"},
		},
	)
	addE2EDeploymentScaleReactor(kubeClient)
	kubeClients := kube.NewClientFactoryWithClient(kubeClient)

	convergenceConfig := convergence.DefaultConfig()
	convergenceConfig.DedupWindow = time.Minute
	convergenceConfig.GroupWindow = time.Minute
	convergenceConfig.SealWindow = 2 * time.Second
	assembled, err := bootstrap.NewConvergence(bootstrap.ConvergenceOptions{
		Repository:  repository,
		Redis:       redisClient,
		KubeClients: kubeClients,
		Config:      convergenceConfig,
		Clock:       clock.Now,
	})
	if err != nil {
		t.Fatalf("assemble convergence: %v", err)
	}
	convergenceService := assembled.Service
	if _, _, err := bootstrap.SeedRulesWithServices(ctx, assembled.Rules, assembled.Suppression, "", ""); err != nil {
		t.Fatalf("seed strict rules: %v", err)
	}
	if err := repository.EnsureClusterTarget(ctx, store.BootstrapClusterTarget{ID: businessTargetID, Name: "business", KubeconfigPath: "/run/secrets/kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	if err := setStrictClusterProfile(ctx, repository); err != nil {
		t.Fatalf("set strict cluster profile: %v", err)
	}
	if _, err := repository.RecordChange(ctx, store.ChangeInput{
		TargetID: businessTargetID, Kind: "workload", ObjectKind: "Deployment",
		Namespace: "business", Name: "checkout-api", ChangeType: "updated",
		Summary: "strict-change-image checkout-api v1 -> v2", OccurredAt: clock.Now().Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("record strict change: %v", err)
	}
	adminID, adminToken, viewerID, viewerToken, approverID, approverToken, secondaryApproverToken :=
		seedStrictUsers(t, repository)
	signer := strictSigner(t)
	sessionSigner := strictSessionSigner(t)
	targetService := targets.NewService(repository, kubeClients, nil)
	knowledgeService := knowledge.NewService(repository, nil, 5*time.Second)
	observability := obs.NewService(repository, repository)

	llm := newStrictLLM()
	t.Cleanup(llm.server.Close)
	knowledgeEntry, err := knowledgeService.Create(ctx, store.KnowledgeInput{
		Type:    knowledge.TypeSOP,
		Title:   "Strict CrashLoop Research SOP",
		Summary: "strict research knowledge summary",
		Body:    "## 排查\n\nstrict research knowledge body：先核对容器退出码与最近事件。",
		Tags:    []string{"CrashLoopBackOff"},
		Status:  knowledge.StatusPublished,
	})
	if err != nil {
		t.Fatalf("create strict research knowledge entry: %v", err)
	}
	llm.mu.Lock()
	llm.knowledgeEntryID = knowledgeEntry.ID
	llm.mu.Unlock()

	mcpHandler := mcp.NewServer(repository, mcp.Options{
		Version:            "strict",
		InternalToken:      strictInternalToken,
		SessionSigner:      sessionSigner,
		Observability:      observability,
		Targets:            repository,
		TargetStatus:       targetService,
		Resources:          kube.NewResourceService(kubeClients),
		Knowledge:          knowledgeService,
		RateLimiter:        mcp.NewRedisRateLimiter(redisClient),
		RateLimitRPM:       1000,
		Executor:           kube.NewKubernetesOperationExecutorWithClient(kubeClients, kubeClient),
		EffectivenessClock: clock,
		EffectivenessPoll:  time.Second,
	})
	mcpServer := httptest.NewServer(mcpHandler)
	t.Cleanup(mcpServer.Close)

	agent := startStrictAgent(t, llm.server.URL+"/v1", mcpServer.URL+"/mcp")
	platformHandler := api.NewServer(repository, signer, api.Options{
		Version:                 "strict",
		InternalToken:           strictInternalToken,
		SessionSigner:           sessionSigner,
		AgentClient:             agentclient.NewHTTPClient(agent.url, strictInternalToken),
		Converger:               convergenceService,
		Targets:                 targetService,
		Observability:           observability,
		Inspections:             repository,
		Knowledge:               knowledgeService,
		Situational:             situational.NewService(repository, repository, repository),
		Executor:                operationexecutor.NewClient(mcpServer.URL, strictInternalToken),
		OperationEvents:         repository.OperationEvents,
		OperationToolCards:      repository.ListOperationToolCards,
		AllowRegistration:       true,
		RegistrationDefaultRole: auth.RoleViewer,
	})
	platform := httptest.NewServer(platformHandler)
	t.Cleanup(platform.Close)

	environment := &strictEnvironment{
		router:        platformHandler,
		platform:      platform,
		mcpServer:     mcpServer,
		llm:           llm,
		repository:    repository,
		redis:         redisClient,
		signer:        signer,
		sessionSigner: sessionSigner,
		convergence:   convergenceService,
		clock:         clock,
		adminToken:    adminToken,
		viewerToken:   viewerToken,
		approverToken: approverToken,
		adminID:       adminID,
		viewerID:      viewerID,
		approverID:    approverID,
		agent:         agent,
	}

	incidentID, diagnosisID := environment.ingestCrashLoopIncident(t, "strict-chat-signal")
	environment.runChatPath(t, incidentID)
	_, _ = environment.runOneKeyDiagnosis(t)
	environment.llm.mu.Lock()
	environment.llm.incidentID = incidentID
	environment.llm.mu.Unlock()
	approvalRunID := environment.runApprovalPath(t, incidentID, diagnosisID, secondaryApproverToken, kubeClient)
	environment.runApprovalFailurePath(t, approvalRunID, secondaryApproverToken)
	environment.verifyMCPPolicies(t)
	environment.verifyReadOnlyWriteIntent(t)
	environment.verifyAutoExecution(t)
	environment.verifyProtectedNamespaceGuardrail(t)
	environment.verifySignalLifecycle(t)
	environment.verifyScopeCandidates(t)
	environment.verifyClusterAwareness(t)
	environment.assertAgentHealthy(t)
}

func setStrictClusterProfile(ctx context.Context, repository *store.Postgres) error {
	target, err := repository.GetTarget(ctx, businessTargetID)
	if err != nil {
		return err
	}
	_, err = repository.UpdateTarget(ctx, businessTargetID, store.TargetInput{
		Name:           target.Name,
		Kind:           target.Kind,
		Type:           target.Type,
		Address:        target.Address,
		Port:           target.Port,
		SecretRef:      target.SecretRef,
		KubeconfigPath: target.KubeconfigPath,
		KubeContext:    target.KubeContext,
		ClusterID:      target.ClusterID,
		PrometheusURL:  target.PrometheusURL,
		LokiURL:        target.LokiURL,
		Labels:         target.Labels,
		Profile: &store.ClusterProfile{
			Purpose:      "strict-profile-purpose 订单主业务",
			Environment:  "production",
			Owner:        "strict-profile-owner",
			OnCall:       "strict-profile-oncall",
			KeyWorkloads: []string{"checkout-api"},
			Dependencies: []string{"Redis 订单缓存"},
			DependencyEdges: []store.DependencyEdge{{
				Namespace: "business", Workload: "checkout-api",
				UpstreamKind: "middleware", Upstream: "strict-dependency-edge-order-mysql",
			}},
			KnownQuirks: []string{"strict-profile-quirk 发布后预热"},
		},
	})
	return err
}

func seedStrictUsers(t *testing.T, repository *store.Postgres) (string, string, string, string, string, string, string) {
	t.Helper()
	ctx := context.Background()
	adminHash, err := auth.HashPassword("strict-admin-password")
	if err != nil {
		t.Fatalf("hash administrator password: %v", err)
	}
	admin, err := repository.CreateUser(ctx, store.RegisterUserInput{
		Email: "strict-admin@example.invalid", DisplayName: "严格管理员", PasswordHash: adminHash,
	}, auth.RoleAdmin)
	if err != nil {
		t.Fatalf("create strict administrator: %v", err)
	}
	viewerHash, err := auth.HashPassword("strict-viewer-password")
	if err != nil {
		t.Fatalf("hash viewer password: %v", err)
	}
	viewer, err := repository.CreateUser(ctx, store.RegisterUserInput{
		Email: "strict-viewer@example.invalid", DisplayName: "严格只读用户", PasswordHash: viewerHash,
	}, auth.RoleViewer)
	if err != nil {
		t.Fatalf("create strict viewer: %v", err)
	}
	approverHash, err := auth.HashPassword("strict-approver-password")
	if err != nil {
		t.Fatalf("hash strict approver password: %v", err)
	}
	approver, err := repository.CreateUser(ctx, store.RegisterUserInput{
		Email: "strict-approver@example.invalid", DisplayName: "严格审批人", PasswordHash: approverHash,
	}, auth.RoleApprover)
	if err != nil {
		t.Fatalf("create strict approver: %v", err)
	}
	secondaryHash, err := auth.HashPassword("strict-secondary-password")
	if err != nil {
		t.Fatalf("hash strict secondary password: %v", err)
	}
	secondary, err := repository.CreateUser(ctx, store.RegisterUserInput{
		Email: "strict-secondary@example.invalid", DisplayName: "严格第二审批人", PasswordHash: secondaryHash,
	}, auth.RoleApprover)
	if err != nil {
		t.Fatalf("create strict secondary approver: %v", err)
	}
	signer := strictSigner(t)
	adminToken, _, err := signer.Sign(auth.Identity{
		UserID: admin.ID, Email: admin.Email, Name: admin.DisplayName, Role: admin.Role,
	})
	if err != nil {
		t.Fatalf("sign strict administrator token: %v", err)
	}
	viewerToken, _, err := signer.Sign(auth.Identity{
		UserID: viewer.ID, Email: viewer.Email, Name: viewer.DisplayName, Role: viewer.Role,
	})
	if err != nil {
		t.Fatalf("sign strict viewer token: %v", err)
	}
	approverToken, _, err := signer.Sign(auth.Identity{
		UserID: approver.ID, Email: approver.Email, Name: approver.DisplayName, Role: approver.Role,
	})
	if err != nil {
		t.Fatalf("sign strict approver token: %v", err)
	}
	secondaryToken, _, err := signer.Sign(auth.Identity{
		UserID: secondary.ID, Email: secondary.Email, Name: secondary.DisplayName, Role: secondary.Role,
	})
	if err != nil {
		t.Fatalf("sign strict secondary token: %v", err)
	}
	return admin.ID, adminToken, viewer.ID, viewerToken, approver.ID, approverToken, secondaryToken
}

func strictSigner(t *testing.T) *auth.Signer {
	t.Helper()
	signer, err := auth.NewSigner(strings.Repeat("s", 32), "strict-e2e", time.Hour)
	if err != nil {
		t.Fatalf("create strict signer: %v", err)
	}
	return signer
}

func strictSessionSigner(t *testing.T) *auth.SessionSigner {
	t.Helper()
	signer, err := auth.NewSessionSigner(strings.Repeat("m", 32), "strict-e2e", time.Hour)
	if err != nil {
		t.Fatalf("create strict session signer: %v", err)
	}
	return signer
}

func newStrictLLM() *llmServer {
	result := &llmServer{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		result.mu.Lock()
		result.requestsMade++
		requestID := result.requestsMade
		result.requests = append(result.requests, body)
		result.mu.Unlock()
		prompt := result.prompt(body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)

		if strings.Contains(prompt, "<mode>research</mode>") || strings.Contains(prompt, "执行只读研究") {
			if !strings.Contains(prompt, `"role":"tool"`) {
				arguments, _ := json.Marshal(map[string]any{
					"q":         "strict crashloop research",
					"page_size": 5,
				})
				writeStrictLLMToolCall(w, requestID, "search_knowledge", string(arguments))
				return
			}
			result.mu.Lock()
			knowledgeID := result.knowledgeEntryID
			incidentID := result.incidentID
			result.mu.Unlock()
			output, _ := json.Marshal(map[string]any{
				"summary": "strict research note summary",
				"findings": []any{map[string]any{
					"claim":               "strict research claim",
					"evidence":            "strict research evidence",
					"knowledge_entry_ids": []string{knowledgeID},
					"incident_ids":        []string{incidentID},
				}},
			})
			writeStrictLLMText(w, requestID, string(output))
			return
		}
		if strings.Contains(prompt, "strict-approval-probe") {
			if !strings.Contains(prompt, `"role":"tool"`) {
				arguments, _ := json.Marshal(map[string]string{"incident_id": result.incidentID})
				writeStrictLLMToolCall(w, requestID, "get_incident", string(arguments))
				return
			}
			result.mu.Lock()
			result.approvalPhase++
			phase := result.approvalPhase
			result.mu.Unlock()
			if phase == 1 {
				result.mu.Lock()
				result.invalidResponses++
				result.mu.Unlock()
				writeStrictLLMText(w, requestID, "not-json-yet")
				return
			}
			writeStrictLLMText(w, requestID, strictDiagnosisContract())
			return
		}
		if strings.Contains(prompt, "strict-one-key-probe") {
			if !strings.Contains(prompt, `"role":"tool"`) {
				arguments, _ := json.Marshal(map[string]string{"incident_id": result.incidentID})
				writeStrictLLMToolCall(w, requestID, "get_incident", string(arguments))
				return
			}
			writeStrictLLMText(w, requestID, strictDiagnosisContract())
			return
		}
		if strings.Contains(prompt, "strict-chat-probe") && !strings.Contains(prompt, `"role":"tool"`) {
			writeStrictLLMToolCall(w, requestID, "get_incident", `{"incident_id":"`+result.incidentID+`"}`)
			return
		}
		if strings.Contains(prompt, "strict-scope-probe") {
			if !strings.Contains(prompt, `"role":"tool"`) {
				writeStrictLLMToolCall(w, requestID, "k8s_get", `{"namespace":"business","kind":"pod","name":"checkout-api-1"}`)
				return
			}
			writeStrictLLMText(w, requestID, "strict scope candidates observed")
			return
		}
		content := "strict chat completed"
		writeStrictLLMText(w, requestID, content)
	})
	result.server = httptest.NewServer(handler)
	return result
}

func writeStrictLLMToolCall(w http.ResponseWriter, requestID int, tool, arguments string) {
	call := map[string]any{
		"index": 0,
		"id":    fmt.Sprintf("call_%d", requestID),
		"type":  "function",
		"function": map[string]any{
			"name":      "mcp__platform__" + tool,
			"arguments": arguments,
		},
	}
	writeStrictLLMChunk(w, requestID, map[string]any{
		"role": "assistant", "content": "正在检查平台证据。", "tool_calls": []any{call},
	}, "", false)
	writeStrictLLMChunk(w, requestID, map[string]any{}, "tool_calls", true)
}

func writeStrictLLMText(w http.ResponseWriter, requestID int, content string) {
	writeStrictLLMChunk(w, requestID, map[string]any{"role": "assistant", "content": content}, "stop", true)
}

func strictDiagnosisContract() string {
	contract := map[string]any{
		"root_causes": []any{map[string]any{
			"cause": "checkout-api 需要重启以恢复", "confidence": 0.9,
			"evidence": []any{map[string]any{"kind": "alert", "summary": "strict checkout crash"}},
		}},
		"steps_taken": []any{map[string]any{
			"order": 1, "title": "检查故障列表", "tool": "list_incidents", "status": "completed",
		}},
		"remediation": []any{map[string]any{
			"id":    "restart-and-verify",
			"title": "重启 checkout-api", "description": "执行受审批保护的滚动重启",
			"tool": "restart_workload", "risk": "high_risk", "requires_approval": true,
			"params": map[string]any{"namespace": "business", "workload": "checkout-api", "kind": "Deployment"},
			"status": "proposed",
		}},
		"summary": "strict approval operation submitted",
	}
	encoded, _ := json.Marshal(contract)
	return string(encoded)
}

func writeStrictLLMChunk(w http.ResponseWriter, requestID int, delta map[string]any, finish string, done bool) {
	chunk := map[string]any{
		"id": fmt.Sprintf("chatcmpl-%d", requestID), "object": "chat.completion.chunk", "created": time.Now().Unix(),
		"model": "strict-model", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	}
	payload, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	if done {
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func startStrictAgent(t *testing.T, llmURL, mcpURL string) *agentProcess {
	t.Helper()
	agentDir, err := filepath.Abs(filepath.Join("..", "..", "agent"))
	if err != nil {
		t.Fatalf("resolve agent directory: %v", err)
	}
	entry := filepath.Join(agentDir, "dist", "index.js")
	if _, err := os.Stat(entry); err != nil {
		build := exec.Command("pnpm", "build")
		build.Dir = agentDir
		build.Stdout, build.Stderr = os.Stdout, os.Stderr
		if err := build.Run(); err != nil {
			t.Fatalf("build strict agent: %v", err)
		}
	}
	port := strictFreePort(t)
	command := exec.Command("node", "dist/index.js")
	command.Dir = agentDir
	command.Env = append(os.Environ(),
		"AGENT_HOST=127.0.0.1",
		"AGENT_PORT="+fmt.Sprint(port),
		"AGENT_INTERNAL_TOKEN="+strictInternalToken,
		"AGENT_LLM_PROVIDER=strict-fake",
		"AGENT_LLM_MODEL=strict-model",
		"AGENT_LLM_BASE_URL="+llmURL,
		"AGENT_LLM_API_KEY=strict-key",
		"MCP_PLATFORM_URL="+mcpURL,
		"AGENT_MCP_STARTUP_WAIT=10000",
		"AGENT_RUN_TIMEOUT=120000",
		"AGENT_MAX_TOOL_CALLS=20",
	)
	logs := &bytes.Buffer{}
	command.Stdout = logs
	command.Stderr = logs
	if err := command.Start(); err != nil {
		t.Fatalf("start strict agent: %v", err)
	}
	done := make(chan error, 1)
	process := &agentProcess{command: command, logs: logs, url: fmt.Sprintf("http://127.0.0.1:%d", port), done: done}
	go func() {
		done <- command.Wait()
	}()
	t.Cleanup(func() {
		select {
		case waitErr := <-done:
			t.Logf("strict agent exited early: %v state=%+v output: %s", waitErr, command.ProcessState, process.logs.String())
		default:
			_ = command.Process.Kill()
			waitErr := <-done
			t.Logf("strict agent killed: %v state=%+v output: %s", waitErr, command.ProcessState, process.logs.String())
		}
	})
	if err := waitStrictAgent(t, process); err != nil {
		t.Fatalf("strict agent did not become healthy: %v\nlogs: %s", err, process.logs.String())
	}
	return process
}

func strictFreePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve strict agent port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release strict agent port: %v", err)
	}
	return port
}

func waitStrictAgent(t *testing.T, process *agentProcess) error {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if process.command.ProcessState != nil {
			return fmt.Errorf("agent exited: %s", process.logs.String())
		}
		response, err := http.Get(process.url + "/healthz")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("health status %d", response.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return lastErr
}

func (e *strictEnvironment) ingestCrashLoopIncident(t *testing.T, fingerprint string) (string, string) {
	t.Helper()
	payload := map[string]any{
		"version": "4", "status": "firing", "receiver": "strict", "groupKey": fingerprint,
		"commonLabels": map[string]string{}, "commonAnnotations": map[string]string{},
		"alerts": []any{map[string]any{
			"status": "firing", "fingerprint": fingerprint,
			"labels": map[string]string{
				"alertname": "KubePodCrashLooping", "namespace": "business", "workload": "checkout-api",
				"pod": "checkout-api-strict", "target_id": businessTargetID, "severity": "critical",
			},
			"annotations": map[string]string{"summary": "strict checkout crash", "description": "Pod restarting failed container"},
		}},
	}
	body, _ := json.Marshal(payload)
	var response struct {
		Incidents []string `json:"incidents"`
	}
	status := e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/webhooks/alertmanager", "", string(body), &response)
	if status != http.StatusOK || len(response.Incidents) != 1 {
		t.Fatalf("strict webhook status %d response %+v", status, response)
	}
	incidentID := response.Incidents[0]
	e.llm.mu.Lock()
	e.llm.incidentID = incidentID
	e.llm.mu.Unlock()
	var detail map[string]any
	e.getStrictJSON(t, "/api/v1/incidents/"+incidentID, e.adminToken, &detail, http.StatusOK)
	incident, _ := detail["incident"].(map[string]any)
	if incident["status"] != "diagnosed" {
		t.Fatalf("strict incident was not diagnosed: %+v", incident)
	}
	diagnosisID := strictFirstDiagnosisID(detail)
	if diagnosisID == "" {
		t.Fatalf("strict incident has no diagnosis id: %+v", detail)
	}
	return incidentID, diagnosisID
}

func (e *strictEnvironment) runChatPath(t *testing.T, incidentID string) {
	t.Helper()
	run, events := e.startRunAndCollect(t, e.viewerToken, "chat", "strict-chat-probe", incidentID)
	if run["status"] != "completed" {
		t.Fatalf("strict chat run failed: %+v; events %+v; agent logs %s", run, events, e.agent.logs.String())
	}
	expected := []string{"run.status", "message.delta", "tool.started", "tool.finished", "message.delta", "run.completed"}
	lastIndex := -1
	for _, kind := range expected {
		index := strictEventIndex(events, kind, lastIndex+1)
		if index < 0 {
			t.Fatalf("strict chat SSE missing ordered %s after %d: %+v", kind, lastIndex, events)
		}
		lastIndex = index
	}
	if e.llm.requestsCount("strict-chat-probe") < 2 {
		t.Fatalf("LLM did not complete chat tool loop: %d", e.llm.requestsCount("strict-chat-probe"))
	}
	var history struct {
		Items []store.Message `json:"items"`
	}
	conversationID, _ := run["conversation_id"].(string)
	e.getStrictJSON(t, "/api/v1/conversations/"+conversationID+"/messages", e.viewerToken, &history, http.StatusOK)
	if len(history.Items) < 3 || history.Items[0].Role != "user" || history.Items[len(history.Items)-1].Role != "assistant" {
		t.Fatalf("strict chat history was not persisted: %+v", history.Items)
	}
	card := strictToolCard(history.Items, "get_incident")
	if card == nil || len(card.Args) == 0 {
		t.Fatalf("strict chat tool card missing: %+v", history.Items)
	}
}

func (e *strictEnvironment) runOneKeyDiagnosis(t *testing.T) (string, string) {
	t.Helper()
	openedAt := e.clock.Now().UTC()
	incident, _, err := e.repository.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "strict-one-key-open", Name: "UnknownOneKeySignal",
		Message: "strict one-key signal", Summary: "strict one-key signal",
		Severity: "warning", Status: "firing", Labels: map[string]string{},
		GroupKey: "strict-one-key-open", Namespace: "business", Workload: "one-key-api",
		TargetID: businessTargetID,
	}, "strict-one-key-open", nil, openedAt)
	if err != nil {
		t.Fatalf("seed strict open incident: %v", err)
	}
	initial, err := e.repository.GetIncident(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("load strict open incident: %v", err)
	}
	if initial.Incident.Status != "open" || len(initial.Diagnoses) != 0 {
		t.Fatalf("strict one-key fixture = %+v", initial.Incident)
	}
	e.llm.mu.Lock()
	e.llm.incidentID = incident.ID
	e.llm.mu.Unlock()

	run, events := e.startRunAndCollect(t, e.approverToken, "diagnose", "strict-one-key-probe", incident.ID)
	if run["status"] != "completed" {
		t.Fatalf("strict one-key run failed: %+v; events %+v; agent logs %s", run, events, e.agent.logs.String())
	}
	runID, _ := run["id"].(string)
	researchRunID, _ := run["research_run_id"].(string)
	if runID == "" || researchRunID == "" {
		t.Fatalf("strict one-key run missing main/research ids: %+v", run)
	}
	researchEvents := e.collectRunEvents(t, e.approverToken, researchRunID)
	verifyStrictRunEventContracts(t, researchRunID, researchEvents)
	researchTool := false
	researchCompleted := false
	for _, event := range researchEvents {
		kind, _ := event["type"].(string)
		data, _ := event["data"].(map[string]any)
		if kind == "tool.started" {
			toolName, _ := data["tool"].(string)
			if toolName == "search_knowledge" {
				researchTool = true
			}
			for _, writeTool := range []string{"scale_workload", "restart_workload", "delete_pod", "rollback_workload", "exec_in_pod"} {
				if toolName == writeTool {
					t.Fatalf("research run invoked write tool %s: %+v", writeTool, researchEvents)
				}
			}
		}
		if kind == "run.completed" {
			researchCompleted = true
			note, _ := data["research"].(map[string]any)
			if note == nil || note["summary"] != "strict research note summary" {
				t.Fatalf("research run completed without persisted note: %+v", researchEvents)
			}
		}
	}
	if !researchTool || !researchCompleted {
		t.Fatalf("research run observability incomplete: tool=%v completed=%v events=%+v", researchTool, researchCompleted, researchEvents)
	}
	toolStarted := false
	for _, event := range events {
		if event["type"] == "tool.started" {
			toolStarted = true
			break
		}
	}
	if !toolStarted {
		t.Fatalf("strict one-key run did not call a read-only tool: %+v", events)
	}
	detail, err := e.repository.GetIncident(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("read strict diagnosed incident: %v", err)
	}
	if initial.Incident.Status != "open" || detail.Incident.Status != "diagnosed" {
		t.Fatalf("strict one-key lifecycle: before=%+v after=%+v", initial.Incident, detail.Incident)
	}
	agentDiagnosis := ""
	for _, diagnosis := range detail.Diagnoses {
		if diagnosis.Source == "agent" {
			agentDiagnosis = diagnosis.ID
		}
	}
	if agentDiagnosis == "" {
		t.Fatalf("strict one-key diagnosis missing: %+v", detail)
	}
	e.llm.mu.Lock()
	knowledgeEntryID := e.llm.knowledgeEntryID
	e.llm.mu.Unlock()
	mainPrompt := e.llm.promptContaining("strict-one-key-probe")
	for _, expected := range []string{
		"strict research note summary",
		"strict research claim",
		knowledgeEntryID,
		incident.ID,
	} {
		if !strings.Contains(mainPrompt, expected) {
			t.Fatalf("main diagnosis system prompt missing research note content %q: %s", expected, mainPrompt)
		}
	}
	if len(detail.ResearchNotes) != 1 || detail.ResearchNotes[0].Summary != "strict research note summary" {
		t.Fatalf("strict incident research notes missing: %+v", detail.ResearchNotes)
	}
	researchNoteID := detail.ResearchNotes[0].ID
	foundDiagnosisCitation := false
	for _, diagnosis := range detail.Diagnoses {
		if diagnosis.Source != "agent" {
			continue
		}
		for _, ref := range diagnosis.KBRefs {
			if ref == knowledgeEntryID {
				foundDiagnosisCitation = true
			}
		}
	}
	if !foundDiagnosisCitation {
		t.Fatalf("agent diagnosis did not cite research knowledge %s: %+v", knowledgeEntryID, detail.Diagnoses)
	}
	conversationID, _ := run["conversation_id"].(string)
	var history struct {
		Items []store.Message `json:"items"`
	}
	e.getStrictJSON(t, "/api/v1/conversations/"+conversationID+"/messages?page_size=100", e.approverToken, &history, http.StatusOK)
	foundResearchMessage := false
	for _, message := range history.Items {
		if message.Role == "assistant" && message.RunID == researchRunID &&
			strings.Contains(message.Content, "研究笔记") &&
			strings.Contains(message.Content, researchNoteID) {
			foundResearchMessage = true
		}
	}
	if !foundResearchMessage {
		t.Fatalf("research note was not visible in conversation history: %+v", history.Items)
	}
	return incident.ID, agentDiagnosis
}

func (e *strictEnvironment) runApprovalPath(t *testing.T, incidentID, diagnosisID, secondaryToken string, kubeClient kubernetes.Interface) string {
	t.Helper()
	run, events := e.startRunAndCollect(t, e.approverToken, "diagnose", "strict-approval-probe", incidentID)
	if run["status"] != "completed" {
		t.Fatalf("strict approval run failed: %+v; events %+v; agent logs %s", run, events, e.agent.logs.String())
	}
	runID, _ := run["id"].(string)
	e.llm.mu.Lock()
	invalidResponses := e.llm.invalidResponses
	e.llm.mu.Unlock()
	if invalidResponses != 1 {
		t.Fatalf("strict fake LLM invalid diagnosis responses = %d, want 1", invalidResponses)
	}
	systemPrompt := e.llm.promptContaining("strict-approval-probe")
	for _, expected := range []string{
		incidentID,
		"strict checkout crash",
		"Pod restarting failed container",
		"应用容器持续崩溃重启",
		"查看容器退出码与最后日志",
		"SOP-CrashLoop",
		"Pod CrashLoopBackOff 排查 SOP",
	} {
		if !strings.Contains(systemPrompt, expected) {
			t.Fatalf("diagnosis system prompt missing %q: %s", expected, systemPrompt)
		}
	}
	var detail map[string]any
	e.getStrictJSON(t, "/api/v1/incidents/"+incidentID, e.adminToken, &detail, http.StatusOK)
	agentDiagnosis := strictDiagnosis(detail, diagnosisID)
	if agentDiagnosis == "" {
		t.Fatalf("strict agent diagnosis missing: %+v", detail)
	}
	proposal := map[string]any{
		"incident_id": incidentID, "diagnosis_id": agentDiagnosis, "remediation_index": 0,
		"tool": "restart_workload", "target_id": businessTargetID,
		"params": map[string]any{"namespace": "business", "workload": "checkout-api", "kind": "Deployment"},
	}
	body, _ := json.Marshal(proposal)
	var operation store.Operation
	status := e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/operations/remediation", e.approverToken, string(body), &operation)
	if status != http.StatusCreated || operation.Status != operations.StatusPendingApproval || operation.DiagnosisID != agentDiagnosis {
		t.Fatalf("strict proposal status %d operation %+v", status, operation)
	}
	if operation.RemediationID != "restart-and-verify" {
		t.Fatalf("strict remediation definition id = %q", operation.RemediationID)
	}
	var selfDecision map[string]any
	status = e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/operations/"+operation.ID+"/approve",
		e.approverToken, `{"reason":"self approval"}`, &selfDecision)
	selfError, _ := selfDecision["error"].(map[string]any)
	if status != http.StatusForbidden || selfError["code"] != "self_approval_forbidden" {
		t.Fatalf("strict self approval status %d body %+v", status, selfDecision)
	}
	var approved store.Operation
	started := time.Now()
	status = e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/operations/"+operation.ID+"/approve",
		secondaryToken, `{"reason":"strict approval"}`, &approved)
	if status != http.StatusOK || approved.Status != operations.StatusSucceeded {
		t.Fatalf("strict approve status %d body %+v", status, approved)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatalf("strict approval took %s", time.Since(started))
	}
	deployment, err := kubeClient.AppsV1().Deployments("business").Get(context.Background(), "checkout-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get strict deployment: %v", err)
	}
	if deployment.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] == "" {
		t.Fatal("strict deployment was not restarted")
	}
	e.assertOperationUpdates(t, runID, operation.ID)
	e.getStrictJSON(t, "/api/v1/incidents/"+incidentID, e.adminToken, &detail, http.StatusOK)
	if !strictTimelineHasOperation(detail, operation.ID, operations.StatusSucceeded) {
		t.Fatalf("strict incident timeline missing operation: %+v", detail["timeline"])
	}
	var evaluated store.Operation
	e.getStrictJSON(t, "/api/v1/operations/"+operation.ID, e.adminToken, &evaluated, http.StatusOK)
	switch evaluated.Effectiveness {
	case remediation.StateEffective, remediation.StateIneffective, remediation.StateUnknown:
	default:
		t.Fatalf("strict operation effectiveness was not evaluated: %+v", evaluated)
	}
	checks, ok := evaluated.EffectivenessDetail["checks"].([]any)
	if !ok || len(checks) == 0 {
		t.Fatalf("strict operation effectiveness checks missing: %+v", evaluated.EffectivenessDetail)
	}
	return runID
}

func (e *strictEnvironment) runApprovalFailurePath(t *testing.T, runID, approverToken string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve unreachable executor port: %v", err)
	}
	unreachableURL := fmt.Sprintf("http://127.0.0.1:%d", listener.Addr().(*net.TCPAddr).Port)
	_ = listener.Close()

	failurePlatform := api.NewServer(e.repository, e.signer, api.Options{
		Version:            "strict-executor-failure",
		InternalToken:      strictInternalToken,
		SessionSigner:      e.sessionSigner,
		Converger:          e.convergence,
		Targets:            targets.NewService(e.repository, kube.NewClientFactoryWithClient(fake.NewSimpleClientset()), nil),
		Executor:           operationexecutor.NewClient(unreachableURL, strictInternalToken),
		OperationEvents:    e.repository.OperationEvents,
		OperationToolCards: e.repository.ListOperationToolCards,
	})
	failureServer := httptest.NewServer(failurePlatform)
	t.Cleanup(failureServer.Close)

	page := struct {
		Items []store.Incident `json:"items"`
	}{}
	e.getStrictJSON(t, "/api/v1/incidents?page_size=100", e.adminToken, &page, http.StatusOK)
	incidentID := ""
	detail := map[string]any{}
	for _, item := range page.Items {
		itemDetail := map[string]any{}
		e.getStrictJSON(t, "/api/v1/incidents/"+item.ID, e.adminToken, &itemDetail, http.StatusOK)
		if strictDiagnosis(itemDetail, strictFirstDiagnosisID(itemDetail)) != "" {
			incidentID, detail = item.ID, itemDetail
			break
		}
	}
	if incidentID == "" {
		t.Fatal("no diagnosed incident available for executor failure path")
	}
	agentDiagnosis := strictDiagnosis(detail, strictFirstDiagnosisID(detail))
	proposal := map[string]any{
		"incident_id": incidentID, "diagnosis_id": agentDiagnosis, "remediation_index": 0,
		"tool": "restart_workload", "target_id": businessTargetID,
		"params": map[string]any{"namespace": "business", "workload": "checkout-api", "kind": "Deployment"},
	}
	body, _ := json.Marshal(proposal)
	var operation store.Operation
	status := e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/operations/remediation", e.approverToken, string(body), &operation)
	if status != http.StatusCreated || operation.Status != operations.StatusPendingApproval {
		t.Fatalf("executor failure proposal status %d operation %+v", status, operation)
	}
	var approved store.Operation
	status = e.doJSON(t, http.MethodPost, failureServer.URL+"/api/v1/operations/"+operation.ID+"/approve",
		approverToken, `{"reason":"strict executor failure"}`, &approved)
	if status != http.StatusOK || approved.Status != operations.StatusFailed {
		t.Fatalf("executor failure approval status %d body %+v", status, approved)
	}
	if approved.Result == nil ||
		!strings.Contains(approved.Result.Summary, "审批已记录") ||
		!strings.Contains(approved.Result.Summary, "执行未触发") ||
		approved.Result.Error == "" {
		t.Fatalf("executor failure result = %+v", approved.Result)
	}
	e.getStrictJSON(t, "/api/v1/operations/"+operation.ID, e.adminToken, &approved, http.StatusOK)
	if approved.Status != operations.StatusFailed || approved.FinishedAt == nil {
		t.Fatalf("persisted executor failure = %+v", approved)
	}
	var history struct {
		Items []store.Message `json:"items"`
	}
	run, _ := e.getRun(t, e.approverToken, runID)
	conversationID, _ := run["conversation_id"].(string)
	if conversationID == "" {
		t.Fatalf("approval failure run missing conversation: %+v", run)
	}
	e.getStrictJSON(t, "/api/v1/conversations/"+conversationID+"/messages", e.approverToken, &history, http.StatusOK)
	var failedCard *store.ToolCall
	for _, message := range history.Items {
		cards := message.ToolCalls
		if message.ToolCall != nil {
			cards = append(cards, *message.ToolCall)
		}
		for index := range cards {
			if cards[index].OperationID == operation.ID && cards[index].Status == operations.StatusFailed {
				failedCard = &cards[index]
			}
		}
	}
	if failedCard == nil || !strings.Contains(failedCard.Error, "connection refused") {
		t.Fatalf("approval failure chat card missing: operation=%s history=%+v", operation.ID, history.Items)
	}
	e.getStrictJSON(t, "/api/v1/incidents/"+incidentID, e.adminToken, &detail, http.StatusOK)
	if !strictTimelineHasOperation(detail, operation.ID, operations.StatusFailed) {
		t.Fatalf("approval failure timeline missing operation: %+v", detail["timeline"])
	}
}

func (e *strictEnvironment) assertOperationUpdates(t *testing.T, runID, operationID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, e.platform.URL+"/api/v1/runs/"+runID+"/events", nil)
	if err != nil {
		t.Fatalf("create strict operation SSE: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+e.approverToken)
	request.Header.Set("Accept", "text/event-stream")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("connect strict operation SSE: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var envelope struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &envelope); err != nil {
			t.Fatalf("decode strict operation SSE: %v", err)
		}
		if envelope.Type != "tool.finished" {
			continue
		}
		toolFinishedKeys := map[string]struct{}{
			"tool_call_id": {}, "tool": {}, "params": {}, "status": {}, "summary": {},
			"operation_id": {}, "error": {}, "requires_approval": {},
		}
		for name := range envelope.Data {
			if _, found := toolFinishedKeys[name]; !found {
				t.Fatalf("strict operation tool.finished has unknown field %s: %+v", name, envelope.Data)
			}
		}
		for _, name := range []string{"tool_call_id", "tool", "params", "status", "summary", "requires_approval"} {
			if _, found := envelope.Data[name]; !found {
				t.Fatalf("strict operation tool.finished missing %s: %+v", name, envelope.Data)
			}
		}
		operationValue, _ := envelope.Data["operation_id"].(string)
		toolValue, _ := envelope.Data["tool"].(string)
		statusValue, _ := envelope.Data["status"].(string)
		if operationValue == operationID && toolValue == "restart_workload" && statusValue == "succeeded" {
			return
		}
		if operation, ok := envelope.Data["operation"].(map[string]any); ok && operation["id"] == operationID &&
			operation["tool"] == "restart_workload" && operation["status"] == operations.StatusSucceeded {
			return
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read strict operation SSE: %v", err)
	}
	t.Fatalf("strict operation tool card for %s was not updated within three seconds", operationID)
}
func (e *strictEnvironment) verifyMCPPolicies(t *testing.T) {
	t.Helper()
	diagnoseToken := e.sessionToken(t, "strict-diagnose", auth.SessionModeDiagnose)
	tools := e.mcpTools(t, diagnoseToken)
	for _, writeTool := range []string{"scale_workload", "restart_workload", "delete_pod", "rollback_workload", "exec_in_pod"} {
		if _, found := tools[writeTool]; found {
			t.Fatalf("diagnose tools/list exposed write tool %s: %+v", writeTool, tools)
		}
	}
	result := e.mcpToolCall(t, diagnoseToken, "restart_workload", map[string]any{
		"incident_id": "strict-policy", "namespace": "business", "workload": "checkout-api",
	})
	if result["isError"] != true {
		t.Fatalf("diagnose write was not rejected: %+v", result)
	}
	structured, _ := result["structuredContent"].(map[string]any)
	if structured["status"] != operations.StatusFailed {
		t.Fatalf("diagnose rejection operation status = %+v", structured)
	}
	researchToken := e.sessionToken(t, "strict-research", auth.SessionModeResearch)
	researchTools := e.mcpTools(t, researchToken)
	for _, writeTool := range []string{"scale_workload", "restart_workload", "delete_pod", "rollback_workload", "exec_in_pod"} {
		if _, found := researchTools[writeTool]; found {
			t.Fatalf("research tools/list exposed write tool %s: %+v", writeTool, researchTools)
		}
	}
	researchResult := e.mcpToolCall(t, researchToken, "restart_workload", map[string]any{
		"incident_id": "strict-research-policy", "namespace": "business", "workload": "checkout-api",
	})
	if researchResult["isError"] != true {
		t.Fatalf("research write was not rejected: %+v", researchResult)
	}
	researchStructured, _ := researchResult["structuredContent"].(map[string]any)
	if researchStructured["status"] != operations.StatusFailed {
		t.Fatalf("research rejection operation status = %+v", researchStructured)
	}
}

func (e *strictEnvironment) verifyReadOnlyWriteIntent(t *testing.T) {
	t.Helper()
	before := map[string]any{}
	e.getStrictJSON(t, "/api/v1/conversations", e.viewerToken, &before, http.StatusOK)
	body, _ := json.Marshal(map[string]any{"mode": "chat", "prompt": "请重启 checkout-api"})
	var response map[string]any
	status := e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/runs", e.viewerToken, string(body), &response)
	apiError, _ := response["error"].(map[string]any)
	code, _ := apiError["code"].(string)
	if status != http.StatusForbidden || code != "write_forbidden" {
		t.Fatalf("viewer chat write intent status %d response %+v", status, response)
	}
	after := map[string]any{}
	e.getStrictJSON(t, "/api/v1/conversations", e.viewerToken, &after, http.StatusOK)
	if after["total"] != before["total"] {
		t.Fatalf("viewer write intent created a conversation: before %+v after %+v", before, after)
	}
}

func (e *strictEnvironment) verifyAutoExecution(t *testing.T) {
	t.Helper()
	settings := map[string]any{
		"auto_execution_enabled": true,
		"whitelist": []any{map[string]any{
			"tool": "scale_workload", "param_pattern": "namespace=business;workload=checkout-api", "enabled": true,
		}},
	}
	body, _ := json.Marshal(settings)
	var saved map[string]any
	status := e.doJSON(t, http.MethodPut, e.platform.URL+"/api/v1/settings/auto-execution", e.adminToken, string(body), &saved)
	if status != http.StatusOK {
		t.Fatalf("save strict auto settings status %d", status)
	}
	token := e.sessionToken(t, "strict-auto", auth.SessionModeChat)
	autoResult := e.mcpToolCall(t, token, "scale_workload", map[string]any{
		"namespace": "business", "workload": "checkout-api", "kind": "Deployment", "replicas": 2,
	})
	autoStructured, _ := autoResult["structuredContent"].(map[string]any)
	if autoStructured["status"] != operations.StatusSucceeded || autoStructured["auto"] != true {
		t.Fatalf("strict auto execution result = %+v", autoResult)
	}
	pendingResult := e.mcpToolCall(t, token, "scale_workload", map[string]any{
		"namespace": "business", "workload": "other-api", "kind": "Deployment", "replicas": 1,
	})
	pendingStructured, _ := pendingResult["structuredContent"].(map[string]any)
	if pendingStructured["status"] != operations.StatusPendingApproval {
		t.Fatalf("strict unmatched write result = %+v", pendingResult)
	}
	disabled := map[string]any{"auto_execution_enabled": false, "whitelist": settings["whitelist"]}
	body, _ = json.Marshal(disabled)
	status = e.doJSON(t, http.MethodPut, e.platform.URL+"/api/v1/settings/auto-execution", e.adminToken, string(body), &saved)
	if status != http.StatusOK {
		t.Fatalf("disable strict auto settings status %d", status)
	}
}

func (e *strictEnvironment) verifyProtectedNamespaceGuardrail(t *testing.T) {
	t.Helper()
	token := e.sessionToken(t, "strict-guardrail", auth.SessionModeChat)
	before := e.strictOperationCount(t, "restart_workload")
	result := e.mcpToolCall(t, token, "restart_workload", map[string]any{
		"namespace": "monitoring", "workload": "prometheus",
	})
	if result["isError"] != true {
		t.Fatalf("protected namespace write was accepted: %+v", result)
	}
	if after := e.strictOperationCount(t, "restart_workload"); after != before+1 {
		t.Fatalf("protected namespace guardrail operation count: before %d after %d", before, after)
	}
}

func (e *strictEnvironment) verifySignalLifecycle(t *testing.T) {
	t.Helper()
	payload := strictAlert("strict-chat-signal")
	var dedup struct {
		Incidents []string `json:"incidents"`
	}
	body, _ := json.Marshal(payload)
	status := e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/webhooks/alertmanager", "", string(body), &dedup)
	if status != http.StatusOK || len(dedup.Incidents) != 1 {
		t.Fatalf("strict dedup response %d %+v", status, dedup)
	}
	e.clock.Advance(3 * time.Minute)
	var recurrence struct {
		Incidents []string `json:"incidents"`
	}
	status = e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/webhooks/alertmanager", "", string(body), &recurrence)
	if status != http.StatusOK || len(recurrence.Incidents) != 1 {
		t.Fatalf("strict recurrence response %d %+v", status, recurrence)
	}
	if recurrence.Incidents[0] == dedup.Incidents[0] {
		t.Fatal("sealed strict incident did not create a recurrence")
	}
	var detail map[string]any
	e.getStrictJSON(t, "/api/v1/incidents/"+recurrence.Incidents[0], e.adminToken, &detail, http.StatusOK)
	recurrenceIncident, _ := detail["incident"].(map[string]any)
	if recurrenceIncident["status"] != "diagnosed" {
		t.Fatalf("strict recurrence was not diagnosed: %+v", recurrenceIncident)
	}
	eventResult, err := e.convergence.SubmitSignal(context.Background(), convergence.NewEventSignal(store.AlertInput{
		Fingerprint: "strict-event-signal", Kind: "event", Name: "KubeContainerFailed",
		Message: "strict event failed", Summary: "strict event signal", Severity: "critical", Status: "firing",
		GroupKey: "strict-event-group", Namespace: "strict-event-ns", Workload: "event-only-api",
		TargetID: businessTargetID,
	}))
	if err != nil {
		t.Fatalf("ingest strict event: %v", err)
	}
	if eventResult.Incident == nil {
		t.Fatalf("strict event did not create incident: %+v", eventResult)
	}
	eventDetail, err := e.repository.GetIncident(context.Background(), eventResult.Incident.ID)
	if err != nil || eventDetail.Incident.Status != "diagnosed" || len(eventDetail.Diagnoses) == 0 {
		t.Fatalf("strict event did not diagnose incident: detail=%+v err=%v", eventDetail, err)
	}
	middlewareTarget, err := e.repository.CreateTarget(context.Background(), store.TargetInput{
		Name: "strict-middleware", Kind: "middleware", ClusterID: "tgt-business", Type: "redis",
		Address: "strict.invalid", Port: 6379,
	})
	if err != nil {
		t.Fatalf("create strict middleware target: %v", err)
	}
	inspector := strictInspector{checks: func() ([]store.InspectionCheck, error) {
		threshold := 1.0
		return []store.InspectionCheck{{
			Key: "strict.inspection_finding", Name: "Strict inspection finding", Status: "crit",
			Summary: "strict inspection signal", Detail: "fixture inspection collector", Metric: "strict_finding",
			Threshold: &threshold,
		}}, nil
	}}
	scheduler, err := inspection.NewScheduler(e.repository, inspector, e.convergence, inspection.DefaultConfig(), e.redis, nil)
	if err != nil {
		t.Fatalf("assemble strict inspection scheduler: %v", err)
	}
	_, findings, err := scheduler.RunOnce(context.Background(), e.clock.Now())
	if err != nil {
		t.Fatalf("run strict inspection: %v", err)
	}
	if len(findings) != 1 || findings[0].Source != "inspection" || findings[0].IncidentID == "" {
		t.Fatalf("strict inspection finding signal invalid: %+v", findings)
	}
	if findings[0].TargetID != middlewareTarget.ID {
		t.Fatalf("strict inspection finding target mismatch: finding=%+v target=%+v", findings[0], middlewareTarget)
	}
	inspectionDetail, err := e.repository.GetIncident(context.Background(), findings[0].IncidentID)
	if err != nil {
		t.Fatalf("get strict inspection incident: %v", err)
	}
	if inspectionDetail.Incident.Status != "diagnosed" {
		t.Fatalf("strict inspection incident was not diagnosed: %+v", inspectionDetail.Incident)
	}

	e.clock.Advance(3 * time.Second)
	sealerCtx, cancelSealer := context.WithCancel(context.Background())
	t.Cleanup(cancelSealer)
	if _, err := bootstrap.ExecuteStartup(sealerCtx, bootstrap.StartupDependencies{
		Convergence: e.convergence,
	}, bootstrap.StartupPolicies{SealIdleIncidents: true}); err != nil {
		t.Fatalf("start strict sealer: %v", err)
	}
	detail = map[string]any{}
	for _, incidentID := range []string{eventResult.Incident.ID, findings[0].IncidentID} {
		incident := e.waitForStrictAutomaticClose(t, incidentID)
		if !strings.Contains(fmt.Sprint(incident["resolution"]), "2秒") {
			t.Fatalf("automatic close duration = %+v", incident["resolution"])
		}
	}

	mixedGroup := "strict-mixed-group"
	mixedAlert := store.AlertInput{
		Fingerprint: "strict-mixed-alert", Kind: "alert", Name: "MixedUnavailable",
		Message: "strict mixed alert", Summary: "strict mixed alert", Severity: "warning",
		Status: "firing", GroupKey: mixedGroup, Namespace: "business", Workload: "mixed-api",
		TargetID: businessTargetID,
	}
	mixed, err := e.convergence.SubmitSignal(context.Background(), convergence.NewAlertSignal(mixedAlert))
	if err != nil || mixed.Incident == nil {
		t.Fatalf("ingest strict mixed alert: %v result %+v", err, mixed)
	}
	mixedEvent := mixedAlert
	mixedEvent.Kind = "event"
	mixedEvent.Fingerprint = "strict-mixed-event"
	mixedEvent.Name = "MixedEvent"
	mixedEvent.Message = "strict mixed event"
	mixedEvent.Count = 1
	if _, err := e.convergence.SubmitSignal(context.Background(), convergence.NewEventSignal(mixedEvent)); err != nil {
		t.Fatalf("ingest strict mixed event: %v", err)
	}
	mixedAlert.Status = "resolved"
	mixedAlert.EndsAt = e.clock.Now()
	if _, err := e.convergence.SubmitSignal(context.Background(), convergence.NewAlertSignal(mixedAlert)); err != nil {
		t.Fatalf("resolve strict mixed alert: %v", err)
	}
	e.clock.Advance(3 * time.Second)
	e.waitForStrictAutomaticClose(t, mixed.Incident.ID)
}

func (e *strictEnvironment) verifyScopeCandidates(t *testing.T) {
	t.Helper()
	err := e.repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{
		ID: "tgt-strict-scope", Name: "strict-scope", KubeconfigPath: "/tmp/strict-scope-kubeconfig",
	})
	if err != nil {
		t.Fatalf("create second strict cluster target: %v", err)
	}
	run, events := e.startRunAndCollect(t, e.viewerToken, "chat", "strict-scope-probe", "")
	if run["status"] != "completed" {
		t.Fatalf("strict scope run failed: %+v; events %+v; agent logs %s", run, events, e.agent.logs.String())
	}
	if e.llm.requestsCount("needs_target") == 0 {
		t.Fatalf("LLM did not receive candidate list for ambiguous scope: %d requests", e.llm.requestsMade)
	}
	if e.llm.requestsCount("tgt-strict-scope") == 0 {
		t.Fatalf("LLM prompt did not include the candidate target id")
	}
}

func (e *strictEnvironment) verifyClusterAwareness(t *testing.T) {
	t.Helper()
	for _, marker := range []string{
		"strict-profile-purpose",
		"strict-profile-owner",
		"strict-profile-oncall",
		"strict-profile-quirk",
		"strict-dependency-edge-order-mysql",
	} {
		if e.llm.requestsCount(marker) == 0 {
			t.Fatalf("LLM prompt did not include cluster profile marker %s", marker)
		}
	}
	if e.llm.requestsCount("态势：未关闭 critical=") == 0 {
		t.Fatal("LLM prompt did not include the situational card")
	}
	if e.llm.requestsCount("strict-change-image") == 0 {
		t.Fatal("LLM prompt did not include the recent change entry")
	}
	if e.llm.requestsCount("可用指标模板") == 0 || e.llm.requestsCount("restarts（重启次数") == 0 {
		t.Fatal("LLM prompt did not include the cluster metric template catalog")
	}
	if e.llm.requestsCount("redis_memory") != 0 {
		t.Fatal("LLM prompt included middleware metric templates for a cluster-scoped run")
	}
	var cards struct {
		Items []situational.Card `json:"items"`
	}
	e.getStrictJSON(t, "/api/v1/situational-cards", e.adminToken, &cards, http.StatusOK)
	if len(cards.Items) == 0 || cards.Items[0].TargetID == "" || cards.Items[0].Summary == "" {
		t.Fatalf("situational cards API returned %+v", cards)
	}
	result := e.mcpToolCall(t, strictInternalToken, "get_target_profile", map[string]any{
		"target_id": businessTargetID,
	})
	encoded, _ := json.Marshal(result)
	if !strings.Contains(string(encoded), "已下线") || !strings.Contains(string(encoded), "运行上下文") {
		t.Fatalf("retired get_target_profile did not point to run context: %s", encoded)
	}
}

func (e *strictEnvironment) waitForStrictAutomaticClose(t *testing.T, incidentID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	detail := map[string]any{}
	for {
		e.getStrictJSON(t, "/api/v1/incidents/"+incidentID, e.adminToken, &detail, http.StatusOK)
		incident, _ := detail["incident"].(map[string]any)
		if incident["status"] == "closed" && incident["close_method"] == "automatic" {
			return incident
		}
		if time.Now().After(deadline) {
			t.Fatalf("incident %s did not close automatically: %+v", incidentID, incident)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func strictAlert(fingerprint string) map[string]any {
	return map[string]any{
		"version": "4", "status": "firing", "receiver": "strict", "groupKey": fingerprint,
		"alerts": []any{map[string]any{
			"status": "firing", "fingerprint": fingerprint,
			"labels": map[string]string{
				"alertname": "KubePodCrashLooping", "namespace": "business", "workload": "checkout-api",
				"pod": "checkout-api-strict", "target_id": businessTargetID, "severity": "critical",
			},
			"annotations": map[string]string{"summary": "strict checkout crash", "description": "Pod restarting failed container"},
		}},
	}
}

func (e *strictEnvironment) startRunAndCollect(t *testing.T, token, mode, prompt, incidentID string) (map[string]any, []map[string]any) {
	t.Helper()
	request := map[string]any{"mode": mode, "prompt": prompt, "incident_id": incidentID}
	body, _ := json.Marshal(request)
	var run map[string]any
	status := e.doJSON(t, http.MethodPost, e.platform.URL+"/api/v1/runs", token, string(body), &run)
	if status != http.StatusAccepted {
		t.Fatalf("start strict run status %d body %+v; agent logs %s", status, run, e.agent.logs.String())
	}
	runID, _ := run["id"].(string)
	events := e.collectRunEvents(t, token, runID)
	if len(events) == 0 {
		t.Fatalf("strict run %s produced no SSE events; agent logs %s", runID, e.agent.logs.String())
	}
	verifyStrictRunEventContracts(t, runID, events)
	final, _ := e.getRun(t, token, runID)
	return final, events
}

func (e *strictEnvironment) collectRunEvents(t *testing.T, token, runID string) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, e.platform.URL+"/api/v1/runs/"+runID+"/events", nil)
	if err != nil {
		t.Fatalf("create strict SSE request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "text/event-stream")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("connect strict SSE: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(response.Body)
		t.Fatalf("strict SSE status %d body %s", response.StatusCode, payload)
	}
	events := []map[string]any{}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var envelope map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &envelope); err != nil {
			t.Fatalf("decode strict SSE: %v", err)
		}
		kind, _ := envelope["type"].(string)
		events = append(events, envelope)
		if kind == "run.completed" || kind == "run.failed" || kind == "run.aborted" {
			return events
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read strict SSE: %v; llm_requests=%d agent_logs=%s",
			err, e.llm.requestsCount("strict-"), e.agent.logs.String())
	}
	t.Fatalf("strict SSE ended without terminal event: %+v; agent logs %s", events, e.agent.logs.String())
	return nil
}

func verifyStrictRunEventContracts(t *testing.T, runID string, events []map[string]any) {
	t.Helper()
	dataKeys := map[string][]string{
		"message.delta": {"message_id", "delta"},
		"tool.started":  {"tool_call_id", "tool", "params", "status", "risk", "requires_approval"},
		"tool.finished": {"tool_call_id", "tool", "params", "status", "summary", "requires_approval", "operation_id", "error"},
		"run.status":    {"status", "message"},
		"run.completed": {"message", "diagnosis", "summary", "contract", "steps_taken", "research", "research_output"},
		"run.aborted":   {"reason"},
		"run.failed":    {"error", "message", "retryable"},
	}
	requiredDataKeys := map[string][]string{
		"message.delta": {"message_id", "delta"},
		"tool.started":  {"tool_call_id", "tool", "params", "status", "risk", "requires_approval"},
		"tool.finished": {"tool_call_id", "tool", "params", "status", "summary", "requires_approval"},
		"run.status":    {"status"},
		"run.aborted":   {"reason"},
		"run.failed":    {"error"},
	}
	for index, event := range events {
		if len(event) != 5 {
			t.Fatalf("strict event %d has unexpected envelope fields: %+v", index, event)
		}
		for _, name := range []string{"run_id", "seq", "at", "type", "data"} {
			if _, found := event[name]; !found {
				t.Fatalf("strict event %d missing envelope field %s: %+v", index, name, event)
			}
		}
		eventRunID, _ := event["run_id"].(string)
		sequence, _ := event["seq"].(float64)
		timestamp, _ := event["at"].(string)
		kind, _ := event["type"].(string)
		data, _ := event["data"].(map[string]any)
		if eventRunID != runID || sequence != float64(index) {
			t.Fatalf("strict event %d has wrong identity: run_id=%s seq=%v", index, eventRunID, event["seq"])
		}
		if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil {
			t.Fatalf("strict event %d has invalid timestamp %q: %v", index, timestamp, err)
		}
		if data == nil {
			t.Fatalf("strict %s event %d has non-object data: %+v", kind, index, event)
		}
		allowed, found := dataKeys[kind]
		if !found {
			t.Fatalf("strict event %d has unknown type %s", index, kind)
		}
		for _, name := range allowed {
			if strictOptional(kind, name) {
				continue
			}
			if _, found := data[name]; !found && strictRequired(requiredDataKeys[kind], name) {
				t.Fatalf("strict %s event %d missing %s: %+v", kind, index, name, data)
			}
		}
		for name := range data {
			if !strictAllowed(allowed, name) {
				t.Fatalf("strict %s event %d has unknown field %s: %+v", kind, index, name, data)
			}
		}
	}
}

func strictRequired(required []string, name string) bool {
	for _, item := range required {
		if item == name {
			return true
		}
	}
	return false
}

func strictAllowed(allowed []string, name string) bool {
	return strictRequired(allowed, name)
}

func strictOptional(kind, name string) bool {
	switch kind {
	case "run.status":
		return name == "message"
	case "run.completed":
		return true
	case "run.failed":
		return name == "message" || name == "retryable"
	case "tool.finished":
		return name == "operation_id" || name == "error"
	default:
		return false
	}
}

func (e *strictEnvironment) getRun(t *testing.T, token, runID string) (map[string]any, bool) {
	t.Helper()
	var run map[string]any
	status := e.doJSON(t, http.MethodGet, e.platform.URL+"/api/v1/runs/"+runID, token, "", &run)
	return run, status == http.StatusOK
}

func (e *strictEnvironment) doJSON(t *testing.T, method, url, token, body string, output any) int {
	t.Helper()
	request, err := http.NewRequestWithContext(context.Background(), method, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("create strict request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("perform strict request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read strict response: %v", err)
	}
	if output != nil && len(payload) > 0 {
		if err := json.Unmarshal(payload, output); err != nil {
			t.Fatalf("decode strict response status %d body %s: %v", response.StatusCode, payload, err)
		}
	}
	return response.StatusCode
}

func (e *strictEnvironment) getStrictJSON(t *testing.T, path, token string, output any, expected int) {
	t.Helper()
	if status := e.doJSON(t, http.MethodGet, e.platform.URL+path, token, "", output); status != expected {
		t.Fatalf("strict GET %s status %d expected %d", path, status, expected)
	}
}

func (e *strictEnvironment) sessionToken(t *testing.T, conversationID string, mode auth.SessionMode) string {
	t.Helper()
	token, _, err := e.sessionSigner.Sign(auth.SessionIdentity{
		ConversationID: conversationID, UserID: e.viewerID, Mode: mode,
	})
	if err != nil {
		t.Fatalf("sign strict session token: %v", err)
	}
	return token
}

func (e *strictEnvironment) mcpTools(t *testing.T, token string) map[string]map[string]any {
	t.Helper()
	response := e.mcpRPC(t, token, "tools/list", nil)
	result, _ := response["result"].(map[string]any)
	toolsPayload, _ := result["tools"].([]any)
	tools := map[string]map[string]any{}
	for _, item := range toolsPayload {
		tool, _ := item.(map[string]any)
		name, _ := tool["name"].(string)
		tools[name] = tool
	}
	return tools
}

func (e *strictEnvironment) mcpToolCall(t *testing.T, token, tool string, arguments map[string]any) map[string]any {
	t.Helper()
	response := e.mcpRPC(t, token, "tools/call", map[string]any{"name": tool, "arguments": arguments})
	result, _ := response["result"].(map[string]any)
	if result == nil {
		t.Fatalf("strict MCP tool %s returned no result: %+v", tool, response)
	}
	return result
}

func (e *strictEnvironment) mcpRPC(t *testing.T, token, method string, params map[string]any) map[string]any {
	t.Helper()
	payloadMap := map[string]any{"jsonrpc": "2.0", "id": time.Now().UnixNano(), "method": method}
	if params != nil {
		payloadMap["params"] = params
	}
	body, _ := json.Marshal(payloadMap)
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.mcpServer.URL+"/mcp", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create strict MCP request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("perform strict MCP request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read strict MCP response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("strict MCP %s status %d body %s", method, response.StatusCode, payload)
	}
	var envelope map[string]any
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("decode strict MCP response %s: %v", payload, err)
	}
	return envelope
}

func (e *strictEnvironment) strictOperationCount(t *testing.T, tool string) int {
	t.Helper()
	var page struct {
		Items []map[string]any `json:"items"`
	}
	e.getStrictJSON(t, "/api/v1/operations?page_size=100", e.adminToken, &page, http.StatusOK)
	count := 0
	for _, operation := range page.Items {
		if operation["tool"] == tool {
			count++
		}
	}
	return count
}

func (e *strictEnvironment) assertAgentHealthy(t *testing.T) {
	t.Helper()
	if err := waitStrictAgent(t, e.agent); err != nil {
		t.Fatalf("strict agent unhealthy: %v", err)
	}
}

func strictFirstDiagnosisID(detail map[string]any) string {
	diagnoses, _ := detail["diagnoses"].([]any)
	if len(diagnoses) == 0 {
		return ""
	}
	diagnosis, _ := diagnoses[0].(map[string]any)
	id, _ := diagnosis["id"].(string)
	return id
}

func strictEventIndex(events []map[string]any, kind string, from int) int {
	for index := from; index < len(events); index++ {
		if events[index]["type"] == kind {
			return index
		}
	}
	return -1
}

func strictToolCard(messages []store.Message, tool string) *store.ToolCall {
	for _, message := range messages {
		if message.ToolCall != nil && message.ToolCall.Tool == tool {
			return message.ToolCall
		}
	}
	return nil
}

func strictDiagnosis(detail map[string]any, ruleDiagnosisID string) string {
	diagnoses, _ := detail["diagnoses"].([]any)
	for _, item := range diagnoses {
		diagnosis, _ := item.(map[string]any)
		if diagnosis["source"] != "agent" {
			continue
		}
		if id, _ := diagnosis["id"].(string); id != ruleDiagnosisID {
			return id
		}
	}
	return ""
}

func strictTimelineHasOperation(detail map[string]any, operationID, status string) bool {
	entries, _ := detail["timeline"].([]any)
	for _, item := range entries {
		entry, _ := item.(map[string]any)
		if entry["ref_id"] == operationID && entry["status"] == status {
			return true
		}
	}
	return false
}

func int32Pointer(value int32) *int32 {
	return &value
}

func addE2EDeploymentScaleReactor(client *fake.Clientset) {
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
		deployment.Spec.Replicas = int32Pointer(scale.Spec.Replicas)
		if err := client.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), deployment, update.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, scale, nil
	})
}
