package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"k8s-platform/internal/evaluation"
	"k8s-platform/internal/store"
)

type faultCase struct {
	ID            string
	StandardCause string
	Keywords      []string
	Namespaces    []string
	Workloads     []string
	Signals       []string
	Nodes         []string
	Texts         []string
	WaitSignals   []string
}

var faultCases = []faultCase{
	{
		ID: "bad-env", StandardCause: "工作负载环境变量配置错误导致容器启动失败",
		Keywords: []string{"环境变量"}, Namespaces: []string{"business"},
		Workloads: []string{"fault-bad-env"},
		Signals:   []string{"BackOff", "CrashLoopBackOff", "KubePodCrashLooping"},
	},
	{
		ID: "bad-configmap", StandardCause: "ConfigMap 内容错误导致容器启动失败",
		Keywords: []string{"ConfigMap", "配置"}, Namespaces: []string{"business"},
		Workloads: []string{"fault-bad-configmap"},
		Signals:   []string{"BackOff", "CrashLoopBackOff", "KubePodCrashLooping"},
	},
	{
		ID: "bad-image", StandardCause: "镜像标签不存在导致 ImagePullBackOff",
		Keywords: []string{"镜像", "tag"}, Namespaces: []string{"business"},
		Workloads: []string{"fault-bad-image"},
		Signals:   []string{"ErrImagePull", "ImagePullBackOff", "KubePodImagePullBackOff", "KubePodErrImagePull"},
	},
	{
		ID: "hpa-downscale", StandardCause: "HPA 上限被下调导致副本不足",
		Keywords: []string{"HPA", "HorizontalPodAutoscaler", "副本"}, Namespaces: []string{"business"},
		Workloads:   []string{"fault-hpa"},
		Signals:     []string{"FaultHPAReplicasLow"},
		WaitSignals: []string{"FaultHPAReplicasLow"},
	},
	{
		ID: "mysql-slow", StandardCause: "MySQL 慢查询拖慢数据库",
		Keywords: []string{"慢查询", "SQL"}, Namespaces: []string{"middleware"},
		Signals: []string{"MySQL 慢查询", "mysql.slow_query_count", "MySQLSlowQueryHigh"},
	},
	{
		ID: "kafka-lag", StandardCause: "消费者暂停导致 Kafka 消费积压",
		Keywords:  []string{"Kafka", "消费"},
		Workloads: []string{"order-worker", "kafka"},
		Signals:   []string{"Kafka 消费延迟", "kafka.consumer_group_lag", "OrderConsumerLagHigh", "KafkaConsumerLagHigh"},
	},
	{
		ID: "api-errors", StandardCause: "MySQL Service 指向错误端口导致 API 数据库报错",
		Keywords: []string{"MySQL", "端口", "数据库"}, Namespaces: []string{"business"},
		Workloads:   []string{"order-web-api", "order-worker", "order-system"},
		Signals:     []string{"OrderDatabaseErrorRateHigh"},
		WaitSignals: []string{"OrderDatabaseErrorRateHigh"},
	},
	{
		ID: "oom-killed", StandardCause: "容器内存超限被 OOMKilled",
		Keywords: []string{"OOM", "内存"}, Namespaces: []string{"business"},
		Workloads: []string{"fault-oom"},
		Signals:   []string{"KubeContainerOOMKilled", "KubePodOOMKilled", "OOMKilling", "OOMKilled"},
	},
	{
		ID: "node-disk-pressure", StandardCause: "节点磁盘压力触发驱逐风险",
		Keywords: []string{"磁盘", "DiskPressure", "存储"},
		Signals:  []string{"NodeHasDiskPressure", "KubeNodeDiskPressure", "NodeFilesystemAlmostOutOfSpace"},
	},
	{
		ID: "pvc-nearly-full", StandardCause: "PVC 用量接近容量上限，业务数据卷即将写满",
		Keywords: []string{"PVC", "容量", "数据卷"},
		Signals:  []string{"cluster.pvc_used_percent", "PVC 用量"},
	},
	{
		ID: "crashloop-no-alert", StandardCause: "未配置告警的 CrashLoop 只能靠巡检发现",
		Keywords: []string{"CrashLoop", "退出", "崩溃"},
		Signals:  []string{"cluster.crashloop_workloads", "CrashLoopBackOff 工作负载"},
		Texts:    []string{"fault-crashloop-no-alert"},
	},
}

func (c faultCase) matches(detail store.IncidentDetail) bool {
	textMatched := false
	if len(c.Texts) > 0 && !textMatches(c.Texts, detail) {
		return false
	}
	if len(c.Texts) > 0 {
		textMatched = true
	}
	locationMatched := contains(c.Workloads, detail.Incident.Workload) ||
		contains(c.Nodes, detail.Incident.Node)
	for _, signal := range detail.Signals {
		if contains(c.Workloads, signal.Workload) || contains(c.Nodes, signal.Node) {
			locationMatched = true
			break
		}
	}
	if len(c.Namespaces) > 0 && !namespaceMatches(c.Namespaces, detail) && !locationMatched {
		return false
	}
	if locationMatched || textMatched {
		return true
	}
	for _, signal := range detail.Signals {
		if contains(c.Signals, signal.Name) {
			return true
		}
		for _, key := range []string{"alertname", "check_item", "event_reason", "check"} {
			if contains(c.Signals, signal.Labels[key]) {
				return true
			}
		}
		if contains(c.Workloads, signal.Labels["workload"]) {
			return true
		}
	}
	return false
}

func textMatches(texts []string, detail store.IncidentDetail) bool {
	for _, text := range texts {
		if text == "" {
			continue
		}
		if strings.Contains(detail.Incident.Title, text) {
			return true
		}
		for _, signal := range detail.Signals {
			if strings.Contains(signal.Message, text) {
				return true
			}
		}
	}
	return false
}

func namespaceMatches(namespaces []string, detail store.IncidentDetail) bool {
	if contains(namespaces, detail.Incident.Namespace) {
		return true
	}
	for _, signal := range detail.Signals {
		if contains(namespaces, signal.Namespace) || contains(namespaces, signal.Labels["namespace"]) {
			return true
		}
	}
	return false
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value != "" && value == target {
			return true
		}
	}
	return false
}

type apiClient struct {
	baseURL       string
	token         string
	internalToken string
	clusterTarget string
	http          *http.Client
}

func newAPIClient(baseURL string) *apiClient {
	return &apiClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (client *apiClient) resolveClusterTarget(ctx context.Context) {
	if client.clusterTarget != "" {
		return
	}
	query := url.Values{}
	query.Set("kind", "cluster")
	query.Set("page_size", "1")
	var page store.TargetPage
	if err := client.do(ctx, http.MethodGet, "/api/v1/targets", query, nil, &page); err != nil {
		return
	}
	if len(page.Items) > 0 {
		client.clusterTarget = page.Items[0].ID
	}
}

func (client *apiClient) login(ctx context.Context, email, password string) error {
	var response struct {
		Token string `json:"token"`
	}
	if err := client.do(ctx, http.MethodPost, "/api/v1/auth/login", nil,
		map[string]string{"email": email, "password": password}, &response); err != nil {
		return err
	}
	if strings.TrimSpace(response.Token) == "" {
		return errors.New("login response did not include a token")
	}
	client.token = response.Token
	return nil
}

func (client *apiClient) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	endpoint := client.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if client.token != "" {
		request.Header.Set("Authorization", "Bearer "+client.token)
	}
	response, err := client.http.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("%s %s returned %s: %s", method, path, response.Status, strings.TrimSpace(string(payload)))
	}
	if out == nil || len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return fmt.Errorf("decode %s %s: %w", method, path, err)
	}
	return nil
}

func (client *apiClient) triggerInspections(ctx context.Context) error {
	if strings.TrimSpace(client.internalToken) == "" {
		return errors.New("internal token is required to trigger inspections")
	}
	endpoint := client.baseURL + "/api/v1/internal/inspections/run"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-Internal-Token", client.internalToken)
	response, err := client.http.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	payload, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode == http.StatusConflict {
		return nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("trigger inspections returned %s: %s", response.Status, strings.TrimSpace(string(payload)))
	}
	return nil
}

func (client *apiClient) listIncidents(ctx context.Context, from time.Time) (store.IncidentPage, error) {
	query := url.Values{}
	query.Set("page_size", "100")
	if !from.IsZero() {
		query.Set("from", from.UTC().Format(time.RFC3339))
	}
	var page store.IncidentPage
	err := client.do(ctx, http.MethodGet, "/api/v1/incidents", query, nil, &page)
	return page, err
}

func (client *apiClient) getIncident(ctx context.Context, id string) (store.IncidentDetail, error) {
	var detail store.IncidentDetail
	err := client.do(ctx, http.MethodGet, "/api/v1/incidents/"+url.PathEscape(id), nil, nil, &detail)
	return detail, err
}

func (client *apiClient) closeIncident(ctx context.Context, id string) error {
	return client.do(ctx, http.MethodPost, "/api/v1/incidents/"+url.PathEscape(id)+"/close", nil,
		map[string]string{"conclusion": "fault-score evaluation cleanup"}, nil)
}

func (client *apiClient) startAgentRun(ctx context.Context, detail store.IncidentDetail) (store.AgentRun, error) {
	var run store.AgentRun
	prompt := fmt.Sprintf("请对故障 %s（%s）执行只读一键诊断，给出根因候选、排查步骤与处置建议。", detail.Incident.ID, detail.Incident.Title)
	body := map[string]any{
		"mode":        "diagnose",
		"prompt":      prompt,
		"incident_id": detail.Incident.ID,
	}
	err := client.do(ctx, http.MethodPost, "/api/v1/runs", nil, body, &run)
	return run, err
}

func (client *apiClient) getRun(ctx context.Context, id string) (store.AgentRun, error) {
	var run store.AgentRun
	err := client.do(ctx, http.MethodGet, "/api/v1/runs/"+url.PathEscape(id), nil, nil, &run)
	return run, err
}

func (client *apiClient) abortRun(ctx context.Context, id string) error {
	return client.do(ctx, http.MethodPost, "/api/v1/runs/"+url.PathEscape(id)+"/abort", nil, map[string]string{}, nil)
}

func latestDiagnosis(diagnoses []store.Diagnosis, source string) *store.Diagnosis {
	var latest *store.Diagnosis
	for index := range diagnoses {
		diagnosis := &diagnoses[index]
		if diagnosis.Source != source {
			continue
		}
		if latest == nil || diagnosis.CreatedAt.After(latest.CreatedAt) {
			latest = diagnosis
		}
	}
	return latest
}

func diagnosisForRun(diagnoses []store.Diagnosis, run store.AgentRun) *store.Diagnosis {
	for index := range diagnoses {
		diagnosis := &diagnoses[index]
		if diagnosis.Source != "agent" {
			continue
		}
		if (run.DiagnosisID != "" && diagnosis.ID == run.DiagnosisID) || (run.ID != "" && diagnosis.RunID == run.ID) {
			return diagnosis
		}
	}
	return latestDiagnosis(diagnoses, "agent")
}

func waitIncident(
	ctx context.Context,
	client *apiClient,
	item faultCase,
	before map[string]struct{},
	start time.Time,
	trigger func() error,
	triggerInterval time.Duration,
	timeout, interval time.Duration,
) (store.IncidentDetail, error) {
	deadline := time.Now().Add(timeout)
	freshAfter := start.Add(-5 * time.Second)
	lastTrigger := time.Time{}
	for {
		if trigger != nil && (lastTrigger.IsZero() || time.Since(lastTrigger) >= triggerInterval) {
			_ = trigger()
			lastTrigger = time.Now()
		}
		page, err := client.listIncidents(ctx, time.Time{})
		if err != nil {
			return store.IncidentDetail{}, err
		}
		for _, incident := range page.Items {
			_, existed := before[incident.ID]
			if existed {
				if incident.LastSignalAt.Before(freshAfter) {
					continue
				}
			} else if incident.OpenedAt.Before(freshAfter) {
				continue
			}
			detail, err := client.getIncident(ctx, incident.ID)
			if err != nil {
				continue
			}
			if item.matches(detail) {
				return detail, nil
			}
		}
		if time.Now().After(deadline) {
			return store.IncidentDetail{}, fmt.Errorf("timed out waiting for %s incident after %s", item.ID, timeout)
		}
		select {
		case <-ctx.Done():
			return store.IncidentDetail{}, ctx.Err()
		case <-time.After(interval):
		}
	}
}

func waitSignalsResolved(
	ctx context.Context,
	client *apiClient,
	incidentID string,
	signalNames []string,
	timeout, interval time.Duration,
) error {
	if strings.TrimSpace(incidentID) == "" || len(signalNames) == 0 {
		return nil
	}
	deadline := time.Now().Add(timeout)
	for {
		detail, err := client.getIncident(ctx, incidentID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		matched := false
		active := false
		for _, signal := range detail.Signals {
			if !contains(signalNames, signal.Name) {
				continue
			}
			matched = true
			if !strings.EqualFold(strings.TrimSpace(signal.Status), "resolved") {
				active = true
			}
		}
		if !matched || !active {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s to resolve", strings.Join(signalNames, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func runFaultScript(ctx context.Context, script, action, fault string) error {
	command := exec.CommandContext(ctx, "sh", script, action, fault)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", action, fault, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func existingIncidentIDs(page store.IncidentPage) map[string]struct{} {
	result := make(map[string]struct{}, len(page.Items))
	for _, incident := range page.Items {
		result[incident.ID] = struct{}{}
	}
	return result
}

func durationMS(start, end time.Time) int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

func scoreAttempt(
	ctx context.Context,
	client *apiClient,
	item faultCase,
	options options,
	runNumber int,
) evaluation.Attempt {
	attempt := evaluation.Attempt{Run: runNumber}
	if err := runFaultScript(ctx, options.faultScript, "recover", item.ID); err != nil {
		attempt.Error = err.Error()
		return attempt
	}
	beforePage, err := client.listIncidents(ctx, time.Time{})
	if err != nil {
		attempt.Error = err.Error()
		return attempt
	}
	start := time.Now().UTC()
	if err := runFaultScript(ctx, options.faultScript, "inject", item.ID); err != nil {
		attempt.Error = err.Error()
		return attempt
	}
	defer func() {
		recoverCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = runFaultScript(recoverCtx, options.faultScript, "recover", item.ID)
		if options.closeIncident {
			_ = resetIncidents(recoverCtx, client)
		}
	}()
	var trigger func() error
	if options.triggerInspections && strings.TrimSpace(options.internalToken) != "" {
		trigger = func() error {
			return client.triggerInspections(ctx)
		}
	}

	detail, err := waitIncident(
		ctx, client, item, existingIncidentIDs(beforePage), start, trigger, 30*time.Second,
		options.incidentTimeout, options.pollInterval,
	)
	if err != nil {
		attempt.Error = appendError(attempt.Error, err.Error())
		return attempt
	}
	attempt.IncidentID = detail.Incident.ID

	if diagnosis := latestDiagnosis(detail.Diagnoses, "rules"); diagnosis != nil {
		ranking := evaluation.MatchCause(diagnosis.RootCauses, item.Keywords)
		attempt.RuleRank = ranking.Rank
		attempt.RuleTop1 = ranking.Top1
		attempt.RuleTop3 = ranking.Top3
		attempt.RuleMS = durationMS(detail.Incident.OpenedAt, diagnosis.CreatedAt)
	}
	if options.skipAgent {
		return attempt
	}

	run, err := client.startAgentRun(ctx, detail)
	if err != nil {
		attempt.Error = appendError(attempt.Error, "agent start: "+err.Error())
		return attempt
	}
	run, err = waitRun(ctx, client, run, options.agentTimeout, options.pollInterval)
	attempt.Status = run.Status
	if err != nil {
		attempt.Error = appendError(attempt.Error, "agent run: "+err.Error())
		return attempt
	}
	detail, err = client.getIncident(ctx, detail.Incident.ID)
	if err != nil {
		attempt.Error = appendError(attempt.Error, "reload incident: "+err.Error())
		return attempt
	}
	if diagnosis := diagnosisForRun(detail.Diagnoses, run); diagnosis != nil && run.Status == "completed" {
		ranking := evaluation.MatchCause(diagnosis.RootCauses, item.Keywords)
		attempt.AgentRank = ranking.Rank
		attempt.AgentTop1 = ranking.Top1
		attempt.AgentTop3 = ranking.Top3
	}
	startedAt := run.StartedAt
	if startedAt == nil {
		startedAt = &run.CreatedAt
	}
	if run.FinishedAt != nil {
		attempt.AgentMS = durationMS(*startedAt, *run.FinishedAt)
	}
	attempt.ToolCalls = run.ToolCallCount
	if run.Status != "completed" {
		message := run.Error
		if message == "" {
			message = run.AbortedReason
		}
		if message == "" {
			message = "status " + run.Status
		}
		attempt.Error = appendError(attempt.Error, "agent: "+message)
	}
	return attempt
}

func appendError(current, next string) string {
	next = strings.TrimSpace(next)
	if next == "" {
		return current
	}
	if current == "" {
		return next
	}
	return current + "; " + next
}

func waitRun(
	ctx context.Context,
	client *apiClient,
	run store.AgentRun,
	timeout, interval time.Duration,
) (store.AgentRun, error) {
	deadline := time.Now().Add(timeout)
	for {
		switch run.Status {
		case "completed", "failed", "aborted":
			return run, nil
		case "pending_approval":
			_ = client.abortRun(ctx, run.ID)
			return run, errors.New("agent run is waiting for approval; aborted")
		}
		if time.Now().After(deadline) {
			_ = client.abortRun(ctx, run.ID)
			return run, fmt.Errorf("timed out after %s", timeout)
		}
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-time.After(interval):
		}
		updated, err := client.getRun(ctx, run.ID)
		if err != nil {
			return run, err
		}
		run = updated
	}
}

func selectCases(ids string) ([]faultCase, error) {
	if strings.TrimSpace(ids) == "" || strings.TrimSpace(ids) == "all" {
		return faultCases, nil
	}
	wanted := make(map[string]struct{})
	for _, value := range strings.Split(ids, ",") {
		value = strings.TrimSpace(value)
		if value != "" {
			wanted[value] = struct{}{}
		}
	}
	cases := make([]faultCase, 0, len(wanted))
	for _, item := range faultCases {
		if _, ok := wanted[item.ID]; ok {
			cases = append(cases, item)
			delete(wanted, item.ID)
		}
	}
	if len(wanted) > 0 {
		unknown := make([]string, 0, len(wanted))
		for id := range wanted {
			unknown = append(unknown, id)
		}
		return nil, fmt.Errorf("unknown faults: %s", strings.Join(unknown, ", "))
	}
	return cases, nil
}

type options struct {
	baseURL            string
	email              string
	password           string
	faultScript        string
	faults             string
	incidentTimeout    time.Duration
	agentTimeout       time.Duration
	pollInterval       time.Duration
	skipAgent          bool
	closeIncident      bool
	reset              bool
	jsonOutput         bool
	internalToken      string
	triggerInspections bool
}

func resetIncidents(ctx context.Context, client *apiClient) error {
	for {
		query := url.Values{}
		query.Add("status", "open")
		query.Add("status", "diagnosed")
		query.Set("page_size", "100")
		var page store.IncidentPage
		if err := client.do(ctx, http.MethodGet, "/api/v1/incidents", query, nil, &page); err != nil {
			return err
		}
		if len(page.Items) == 0 {
			return nil
		}
		for _, incident := range page.Items {
			if err := client.closeIncident(ctx, incident.ID); err != nil {
				return fmt.Errorf("close %s: %w", incident.ID, err)
			}
		}
	}
}

func resetFaults(ctx context.Context, script string) error {
	for _, item := range faultCases {
		if err := runFaultScript(ctx, script, "recover", item.ID); err != nil {
			return fmt.Errorf("reset %s: %w", item.ID, err)
		}
	}
	return nil
}

func printTable(rows []evaluation.Row, summary evaluation.Summary) {
	fmt.Println("| 故障 | 次数 | Agent 状态 | 规则首位 | 规则前三 | 规则排名 | 规则耗时 | Agent 首位 | Agent 前三 | Agent 排名 | Agent 耗时 | 工具调用 | 备注 |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|---|---|---|---|")
	for _, row := range rows {
		if len(row.Attempts) == 0 {
			fmt.Printf("| `%s` | 0 | - | - | - | - | - | - | - | - | - | - | %s |\n", row.Fault, row.Error)
			continue
		}
		for _, attempt := range row.Attempts {
			note := attempt.Error
			if note == "" && attempt.IncidentID != "" {
				note = attempt.IncidentID
			}
			status := attempt.Status
			if status == "" {
				status = "-"
			}
			fmt.Printf("| `%s` | %d | %s | %s | %s | %d | %dms | %s | %s | %d | %dms | %d | %s |\n",
				row.Fault, attempt.Run, status,
				yesNo(attempt.RuleTop1), yesNo(attempt.RuleTop3), attempt.RuleRank, attempt.RuleMS,
				yesNo(attempt.AgentTop1), yesNo(attempt.AgentTop3), attempt.AgentRank, attempt.AgentMS, attempt.ToolCalls, note)
		}
	}
	fmt.Printf("\n总计 %d 条，%d 次运行；意外中止 %d 次。每条 3 次全部命中才计入通过。\n",
		summary.Total, summary.Attempts, summary.Aborted)
	fmt.Printf("规则首位 %d/%d（%.0f%%），前三 %d/%d（%.0f%%）；Agent 首位 %d/%d（%.0f%%），前三 %d/%d（%.0f%%）。\n",
		summary.RuleTop1, summary.Total, summary.RuleTop1Rate*100,
		summary.RuleTop3, summary.Total, summary.RuleTop3Rate*100,
		summary.AgentTop1, summary.Total, summary.AgentTop1Rate*100,
		summary.AgentTop3, summary.Total, summary.AgentTop3Rate*100,
	)
	fmt.Printf("平均规则耗时 %dms；平均 Agent 耗时 %dms；平均工具调用 %.1f 次。\n",
		summary.AvgRuleMS, summary.AvgAgentMS, summary.AvgToolCalls)
}

func yesNo(value bool) string {
	if value {
		return "是"
	}
	return "否"
}

func main() {
	var opts options
	flag.StringVar(&opts.baseURL, "base-url", os.Getenv("PLATFORM_BASE_URL"), "platform base URL")
	flag.StringVar(&opts.email, "email", os.Getenv("PLATFORM_ADMIN_EMAIL"), "platform admin email")
	flag.StringVar(&opts.password, "password", os.Getenv("PLATFORM_ADMIN_PASSWORD"), "platform admin password")
	flag.StringVar(&opts.faultScript, "fault-script", "scripts/fault-library.sh", "fault library script")
	flag.StringVar(&opts.faults, "faults", "all", "comma separated fault ids or all")
	flag.DurationVar(&opts.incidentTimeout, "incident-timeout", 6*time.Minute, "timeout waiting for an incident")
	flag.DurationVar(&opts.agentTimeout, "agent-timeout", 3*time.Minute, "timeout waiting for the agent diagnosis")
	flag.DurationVar(&opts.pollInterval, "poll", 5*time.Second, "polling interval")
	flag.BoolVar(&opts.skipAgent, "no-agent", false, "skip agent diagnosis")
	flag.BoolVar(&opts.closeIncident, "close", true, "close the matched incident after each fault")
	flag.BoolVar(&opts.reset, "reset", false, "close all open/diagnosed incidents before running")
	flag.BoolVar(&opts.jsonOutput, "json", false, "print JSON report")
	flag.StringVar(&opts.internalToken, "internal-token", os.Getenv("PLATFORM_INTERNAL_TOKEN"), "platform internal token for triggering inspections")
	flag.BoolVar(&opts.triggerInspections, "trigger-inspections", false, "trigger an inspection run after injecting each fault")
	flag.Parse()

	if opts.baseURL == "" || opts.email == "" || opts.password == "" {
		fmt.Fprintln(os.Stderr, "PLATFORM_BASE_URL, PLATFORM_ADMIN_EMAIL and PLATFORM_ADMIN_PASSWORD are required")
		os.Exit(2)
	}
	cases, err := selectCases(opts.faults)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := newAPIClient(opts.baseURL)
	client.internalToken = opts.internalToken
	if err := client.login(ctx, opts.email, opts.password); err != nil {
		fmt.Fprintln(os.Stderr, "login failed:", err)
		os.Exit(1)
	}
	client.resolveClusterTarget(ctx)
	if opts.reset {
		if err := resetFaults(ctx, opts.faultScript); err != nil {
			fmt.Fprintln(os.Stderr, "reset faults failed:", err)
			os.Exit(1)
		}
		if err := resetIncidents(ctx, client); err != nil {
			fmt.Fprintln(os.Stderr, "reset incidents failed:", err)
			os.Exit(1)
		}
	}
	rows := make([]evaluation.Row, 0, len(cases))
	for _, item := range cases {
		attempts := make([]evaluation.Attempt, 0, 3)
		previousIncidentID := ""
		for runNumber := 1; runNumber <= 3; runNumber++ {
			if runNumber > 1 {
				if err := waitSignalsResolved(ctx, client, previousIncidentID, item.WaitSignals, 8*time.Minute, opts.pollInterval); err != nil {
					fmt.Fprintf(os.Stderr, "%s wait clear before run %d: %v\n", item.ID, runNumber, err)
				}
			}
			attempt := scoreAttempt(ctx, client, item, opts, runNumber)
			attempts = append(attempts, attempt)
			previousIncidentID = attempt.IncidentID
			if !opts.jsonOutput {
				fmt.Fprintf(os.Stderr, "%s run %d: incident=%s rule=%d agent=%d status=%s tool_calls=%d err=%s\n",
					item.ID, runNumber, attempt.IncidentID, attempt.RuleRank, attempt.AgentRank,
					attempt.Status, attempt.ToolCalls, attempt.Error)
			}
		}
		row := evaluation.Aggregate(item.ID, item.StandardCause, attempts)
		rows = append(rows, row)
	}
	summary := evaluation.Summarize(rows)
	if opts.jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(map[string]any{"rows": rows, "summary": summary}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	printTable(rows, summary)
}
