package mcp

import (
	"context"
	"errors"
	"fmt"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/remediation"
	"k8s-platform/internal/store"
	"strings"
	"time"
)

type listIncidentsArguments struct {
	Page      int      `json:"page"`
	PageSize  int      `json:"page_size"`
	Status    []string `json:"status"`
	Severity  []string `json:"severity"`
	Namespace []string `json:"namespace"`
	TargetID  string   `json:"target_id"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Query     string   `json:"q"`
	Sort      string   `json:"sort"`
}

func (s *Server) listIncidentsToolCall(ctx context.Context, args listIncidentsArguments, _ string) (any, string, error) {
	resolved := s.resolveTargetArgument(ctx, args.TargetID)
	if resolved.NeedsTarget() {
		return resolved.Candidate, resolved.Summary, nil
	}
	args.TargetID = resolved.TargetID
	page, err := s.listIncidents(ctx, args)
	if err != nil {
		return nil, "", err
	}
	return page, fmt.Sprintf("返回 %d 个故障（共 %d 个）", len(page.Items), page.Total), nil
}

func (s *Server) getIncident(ctx context.Context, args getIncidentArguments, _ string) (any, string, error) {
	detail, err := s.repo.GetIncident(ctx, strings.TrimSpace(args.IncidentID))
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", fmt.Errorf("故障不存在")
	}
	if err != nil {
		return nil, "", fmt.Errorf("读取故障失败")
	}
	result := incidentToolDetail{
		IncidentDetail: detail,
		Changes:        s.incidentChangesForTool(ctx, detail),
	}
	return result, fmt.Sprintf(
		"故障 %s：%d 条信号，%d 条操作",
		detail.Incident.ID,
		len(detail.Signals),
		len(detail.Operations),
	), nil
}

type incidentToolDetail struct {
	store.IncidentDetail
	Changes []store.ChangeEvent `json:"changes"`
}

func (s *Server) incidentChangesForTool(ctx context.Context, detail store.IncidentDetail) []store.ChangeEvent {
	targetID := strings.TrimSpace(detail.Incident.TargetID)
	if targetID == "" {
		targetID = s.effectiveTargetID(ctx, "")
	}
	if targetID != "" && s.opts.Targets != nil {
		if cluster, err := s.resolveReadClusterTarget(ctx, targetID); err == nil {
			targetID = cluster.ID
		}
	}
	namespace := strings.TrimSpace(detail.Incident.Namespace)
	workload := strings.TrimSpace(detail.Incident.Workload)
	node := strings.TrimSpace(detail.Incident.Node)
	recent := make([]store.ChangeEvent, 0)
	if targetID != "" && (namespace != "" || workload != "" || node != "") {
		now := time.Now().UTC()
		filter := store.ChangeFilter{
			TargetID: targetID,
			From:     now.Add(-time.Hour),
			To:       now,
			Limit:    50,
		}
		if workload != "" {
			filter.Namespace = namespace
			filter.Workload = workload
		} else if node != "" {
			filter.Limit = 500
		} else {
			filter.Namespace = namespace
		}
		if page, err := s.repo.ListChanges(ctx, filter); err == nil {
			for _, change := range page.Items {
				if workload == "" && node != "" &&
					(!strings.EqualFold(strings.TrimSpace(change.ObjectKind), "node") ||
						strings.TrimSpace(change.Name) != node) {
					continue
				}
				recent = append(recent, change)
				if len(recent) == 50 {
					break
				}
			}
		}
	}
	result := make([]store.ChangeEvent, 0, len(recent)+len(detail.Changes))
	seen := make(map[string]struct{}, len(recent)+len(detail.Changes))
	for _, change := range append(recent, detail.Changes...) {
		if _, exists := seen[change.ID]; exists {
			continue
		}
		seen[change.ID] = struct{}{}
		result = append(result, change)
	}
	return result
}

type getIncidentArguments struct {
	IncidentID string `json:"incident_id"`
}

type searchKnowledgeArguments struct {
	Query          string `json:"q"`
	QueryAlias     string `json:"query"`
	Type           string `json:"type"`
	Tag            string `json:"tag"`
	MiddlewareType string `json:"middleware_type"`
	IncidentRef    string `json:"incident_ref"`
	IncidentID     string `json:"incident_id"`
	TargetID       string `json:"target_id"`
	Environment    string `json:"environment"`
	Page           int    `json:"page"`
	PageSize       int    `json:"page_size"`
}

type knowledgeSearchHit struct {
	EntryID       string   `json:"entry_id"`
	Display       string   `json:"display"`
	Type          string   `json:"type,omitempty"`
	Title         string   `json:"title,omitempty"`
	ChunkID       string   `json:"chunk_id,omitempty"`
	Heading       string   `json:"heading,omitempty"`
	Snippet       string   `json:"snippet,omitempty"`
	Body          string   `json:"body,omitempty"`
	Highlights    []string `json:"highlights,omitempty"`
	MatchChannels []string `json:"match_channels,omitempty"`
	Score         float64  `json:"score,omitempty"`
}

type knowledgeSearchToolResult struct {
	Items    []knowledgeSearchHit `json:"items"`
	Total    int                  `json:"total"`
	Page     int                  `json:"page"`
	PageSize int                  `json:"page_size"`
	Warning  string               `json:"warning,omitempty"`
}

type queryMetricsArguments struct {
	Query      string `json:"query"`
	Start      string `json:"start"`
	End        string `json:"end"`
	Step       string `json:"step"`
	TargetID   string `json:"target_id"`
	IncidentID string `json:"incident_id"`
}

type queryLogsArguments struct {
	Query      string `json:"query"`
	Namespace  string `json:"namespace"`
	Pod        string `json:"pod"`
	Container  string `json:"container"`
	Start      string `json:"start"`
	End        string `json:"end"`
	Limit      int    `json:"limit"`
	TargetID   string `json:"target_id"`
	IncidentID string `json:"incident_id"`
	Pattern    string `json:"pattern"`
}

type listResourcesArguments struct {
	TargetID      string `json:"target_id"`
	IncidentID    string `json:"incident_id"`
	Kind          string `json:"kind"`
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	LabelSelector string `json:"label_selector"`
	Status        string `json:"status"`
}

type targetStatusArguments struct {
	TargetID string `json:"target_id"`
}

type resourceToolArguments struct {
	TargetID   string `json:"target_id"`
	IncidentID string `json:"incident_id"`
	Namespace  string `json:"namespace"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

func (s *Server) searchKnowledge(ctx context.Context, args searchKnowledgeArguments, _ string) (any, string, error) {
	args.Query = strings.TrimSpace(args.Query)
	if args.Query == "" {
		args.Query = strings.TrimSpace(args.QueryAlias)
	}
	if args.Page < 1 {
		args.Page = 1
	}
	if args.PageSize < 1 {
		args.PageSize = 20
	}
	if args.PageSize > 100 {
		args.PageSize = 100
	}
	if s.opts.Knowledge == nil {
		return nil, "", fmt.Errorf("知识检索服务未配置")
	}
	alerts := []string{}
	keywords := []string{}
	rootCauseTags := []string{}
	middlewareHint := ""
	if incidentID := strings.TrimSpace(args.IncidentID); incidentID != "" {
		detail, err := s.repo.GetIncident(ctx, incidentID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, "", fmt.Errorf("故障不存在")
		}
		if err != nil {
			return nil, "", fmt.Errorf("读取故障信号失败")
		}
		alerts, keywords, rootCauseTags, middlewareHint = knowledge.QueryFromSignals(detail.Signals)
		if args.Query == "" {
			args.Query = strings.TrimSpace(detail.Incident.Title + " " + detail.Incident.Summary)
		}
		if strings.TrimSpace(args.TargetID) == "" {
			args.TargetID = detail.Incident.TargetID
		}
	}
	if args.Query == "" && len(keywords) == 0 && len(alerts) == 0 {
		return nil, "", fmt.Errorf("q 或 incident_id 至少提供一个")
	}
	resolved := s.resolveTargetArgument(ctx, args.TargetID)
	if resolved.NeedsTarget() {
		return resolved.Candidate, resolved.Summary, nil
	}
	args.TargetID = resolved.TargetID
	targetID, environment := s.knowledgeScope(ctx, args.TargetID)
	if explicit := strings.TrimSpace(args.Environment); explicit != "" {
		environment = explicit
	}
	scope := scopeFromContext(ctx)
	page, err := s.opts.Knowledge.Search(ctx, store.KnowledgeFilter{
		Query:               args.Query,
		Type:                args.Type,
		Tag:                 args.Tag,
		MiddlewareType:      args.MiddlewareType,
		QueryMiddlewareType: middlewareHint,
		AlertNames:          alerts,
		Keywords:            keywords,
		RootCauseTags:       rootCauseTags,
		IncidentRef:         args.IncidentRef,
		TargetID:            targetID,
		Environment:         environment,
		EnforceScope:        true,
		Status:              "published",
		Role:                string(auth.RoleSystem),
		Page:                args.Page,
		PageSize:            args.PageSize,
	})
	if err != nil {
		return nil, "", fmt.Errorf("知识检索失败")
	}
	incidentID := strings.TrimSpace(args.IncidentID)
	if incidentID == "" {
		incidentID = strings.TrimSpace(scope.IncidentID)
	}
	if incidentID != "" && len(page.Items) > 0 {
		entryIDs := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			entryIDs = append(entryIDs, item.ID)
		}
		if err := s.repo.RecordIncidentKnowledgeRefs(ctx, incidentID, entryIDs, "agent_search"); err != nil {
			s.log.Error("record incident knowledge search refs", "incident", incidentID, "error", err)
		}
	}
	result := knowledgeSearchToolResult{
		Items:    make([]knowledgeSearchHit, 0, len(page.Items)),
		Total:    page.Total,
		Page:     page.Page,
		PageSize: page.PageSize,
		Warning:  page.Warning,
	}
	for _, item := range page.Items {
		display := fmt.Sprintf("[%s] %s", item.ID, item.Title)
		if item.Heading != "" {
			display += " / " + item.Heading
		}
		if item.Snippet != "" {
			display += "\n" + item.Snippet
		}
		result.Items = append(result.Items, knowledgeSearchHit{
			EntryID:       item.ID,
			Display:       display,
			Type:          item.Type,
			Title:         item.Title,
			ChunkID:       item.ChunkID,
			Heading:       item.Heading,
			Snippet:       item.Snippet,
			Body:          item.Body,
			Highlights:    item.Highlights,
			MatchChannels: item.MatchChannels,
			Score:         item.Score,
		})
	}
	return result, fmt.Sprintf("返回 %d 个知识片段（来自 %d 个条目）", len(result.Items), result.Total), nil
}

type submitDiagnosisArguments struct {
	RootCauses  []store.RootCauseCandidate `json:"root_causes"`
	Remediation []store.Remediation        `json:"remediation"`
	Summary     string                     `json:"summary"`
}

type submittedDiagnosis struct {
	RootCauses  []store.RootCauseCandidate `json:"root_causes"`
	Remediation []store.Remediation        `json:"remediation"`
	Summary     string                     `json:"summary"`
}

func (s *Server) submitDiagnosis(_ context.Context, args submitDiagnosisArguments, _ string) (any, string, error) {
	summary := strings.TrimSpace(args.Summary)
	if summary == "" {
		return nil, "", fmt.Errorf("summary 必填")
	}
	if len(args.RootCauses) == 0 {
		return nil, "", fmt.Errorf("root_causes 至少包含一个根因候选")
	}
	for index := range args.RootCauses {
		cause := &args.RootCauses[index]
		cause.Cause = strings.TrimSpace(cause.Cause)
		if cause.Cause == "" {
			return nil, "", fmt.Errorf("root_causes[%d].cause 必填", index)
		}
		if cause.Confidence < 0 || cause.Confidence > 1 {
			return nil, "", fmt.Errorf("root_causes[%d].confidence 必须在 0 到 1 之间", index)
		}
		if len(cause.Evidence) == 0 {
			return nil, "", fmt.Errorf("root_causes[%d].evidence 至少包含一条证据", index)
		}
		for evidenceIndex := range cause.Evidence {
			evidence := &cause.Evidence[evidenceIndex]
			evidence.Kind = strings.TrimSpace(evidence.Kind)
			evidence.Summary = strings.TrimSpace(evidence.Summary)
			if evidence.Summary == "" {
				return nil, "", fmt.Errorf("root_causes[%d].evidence[%d].summary 必填", index, evidenceIndex)
			}
		}
	}
	remediation.NormalizeProposals(args.Remediation)
	for index := range args.Remediation {
		if args.Remediation[index].Description == "" {
			return nil, "", fmt.Errorf("remediation[%d].description 必填", index)
		}
	}
	diagnosis := submittedDiagnosis{
		RootCauses:  args.RootCauses,
		Remediation: args.Remediation,
		Summary:     summary,
	}
	return map[string]any{
		"accepted":  true,
		"diagnosis": diagnosis,
		"next_step": "诊断已提交，不要继续调用工具或输出 JSON。",
	}, "诊断已提交", nil
}

func (s *Server) knowledgeScope(ctx context.Context, requestedTargetID string) (string, string) {
	targetID := strings.TrimSpace(requestedTargetID)
	if targetID == "" {
		targetID = strings.TrimSpace(scopeFromContext(ctx).TargetID)
	}
	environment := ""
	if targetID != "" && s.opts.Targets != nil {
		if target, err := s.opts.Targets.GetTarget(ctx, targetID); err == nil && target.Profile != nil {
			environment = strings.TrimSpace(target.Profile.Environment)
		}
	}
	return targetID, environment
}

func (s *Server) queryMetricsToolCall(ctx context.Context, args queryMetricsArguments, _ string) (any, string, error) {
	if strings.TrimSpace(args.TargetID) == "" && strings.TrimSpace(args.IncidentID) != "" {
		targetID, err := s.incidentTargetID(ctx, args.IncidentID)
		if err != nil {
			return nil, "", err
		}
		args.TargetID = targetID
	}
	resolved := s.resolveTargetArgument(ctx, args.TargetID)
	if resolved.NeedsTarget() {
		return resolved.Candidate, resolved.Summary, nil
	}
	args.TargetID = resolved.TargetID
	result, summary, err := s.queryMetrics(ctx, args)
	if err != nil {
		return nil, "", err
	}
	return result, summary, nil
}

func (s *Server) queryLogsToolCall(ctx context.Context, args queryLogsArguments, _ string) (any, string, error) {
	if strings.TrimSpace(args.TargetID) == "" && strings.TrimSpace(args.IncidentID) != "" {
		targetID, err := s.incidentTargetID(ctx, args.IncidentID)
		if err != nil {
			return nil, "", err
		}
		args.TargetID = targetID
	}
	resolved := s.resolveTargetArgument(ctx, args.TargetID)
	if resolved.NeedsTarget() {
		return resolved.Candidate, resolved.Summary, nil
	}
	args.TargetID = resolved.TargetID
	result, _, err := s.queryLogs(ctx, args)
	if err != nil {
		return nil, "", err
	}
	patterns := aggregateLogPatterns(result, args.Pattern)
	return patterns, fmt.Sprintf(
		"返回 %d 条日志，归并为 %d 个模式",
		patterns.TotalEntries,
		patterns.PatternCount,
	), nil
}

func (s *Server) listResourcesToolCall(ctx context.Context, args listResourcesArguments, _ string) (any, string, error) {
	if s.opts.Targets == nil || s.opts.Resources == nil {
		return nil, "", fmt.Errorf("集群资源查询服务未配置")
	}
	resolved := s.resolveTargetArgument(ctx, args.TargetID)
	if resolved.NeedsTarget() {
		return resolved.Candidate, resolved.Summary, nil
	}
	args.TargetID = resolved.TargetID
	target, err := s.resolveReadClusterTarget(ctx, s.effectiveTargetID(ctx, args.TargetID))
	if err != nil {
		return nil, "", err
	}
	list, err := s.opts.Resources.ListResources(
		ctx,
		target.KubeconfigPath,
		strings.TrimSpace(args.Namespace),
		strings.TrimSpace(args.Kind),
		strings.TrimSpace(args.LabelSelector),
		target.KubeContext,
	)
	if err != nil {
		return nil, "", err
	}
	statusFilter := strings.ToLower(strings.TrimSpace(args.Status))
	if statusFilter != "" {
		filtered := make([]kube.ResourceRow, 0, len(list.Items))
		for _, item := range list.Items {
			if strings.Contains(strings.ToLower(item.Status), statusFilter) {
				filtered = append(filtered, item)
			}
		}
		list.Items = filtered
		list.Total = len(filtered)
	}
	nameFilter := strings.TrimSpace(args.Name)
	if nameFilter != "" {
		filtered := make([]kube.ResourceRow, 0, len(list.Items))
		for _, item := range list.Items {
			if strings.EqualFold(item.Name, nameFilter) {
				filtered = append(filtered, item)
			}
		}
		list.Items = filtered
		list.Total = len(filtered)
	}
	return list, fmt.Sprintf("返回 %d 个 %s 资源", len(list.Items), list.Kind), nil
}

func (s *Server) incidentTargetID(ctx context.Context, incidentID string) (string, error) {
	detail, err := s.repo.GetIncident(ctx, strings.TrimSpace(incidentID))
	if errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("故障不存在")
	}
	if err != nil {
		return "", fmt.Errorf("读取故障失败")
	}
	return strings.TrimSpace(detail.Incident.TargetID), nil
}

func (s *Server) getTargetStatusToolCall(ctx context.Context, args targetStatusArguments, _ string) (any, string, error) {
	resolved := s.resolveTargetArgument(ctx, args.TargetID)
	if resolved.NeedsTarget() {
		return resolved.Candidate, resolved.Summary, nil
	}
	if s.opts.TargetStatus == nil {
		return nil, "", fmt.Errorf("目标状态服务未配置")
	}
	args.TargetID = resolved.TargetID
	status, summary, err := s.targetStatus(ctx, args)
	if err != nil {
		return nil, "", err
	}
	return status, summary, nil
}

func (s *Server) readResource(ctx context.Context, name string, args resourceToolArguments, operationID string) (any, string, error) {
	if s.opts.Targets == nil || s.opts.Resources == nil {
		return nil, "", fmt.Errorf("集群资源查询服务未配置")
	}
	result, summary, err := s.readClusterResource(ctx, name, args)
	if err != nil {
		return nil, "", err
	}
	result.OperationID = operationID
	return result, summary, nil
}
