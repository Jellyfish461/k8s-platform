package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

const (
	researchSummaryMaxRunes  = 1200
	researchFindingsMax      = 8
	researchClaimMaxRunes    = 400
	researchEvidenceMaxRunes = 800
	researchRefsMax          = 6
)

type diagnosisPlan struct {
	mainRun        store.AgentRun
	conversationID string
	incidentID     string
	prompt         string
	userID         string
	userRole       string
	pageContext    *store.PageContext
	scope          store.Scope
	researchRunID  string
}

func (s *server) startDiagnosisAgentRun(
	c *gin.Context,
	identity auth.Identity,
	conversationID string,
	request createRunRequest,
	scope store.Scope,
) {
	ctx := c.Request.Context()
	mainRun, err := s.repo.CreateQueuedDiagnosisRun(
		ctx, conversationID, identity.UserID, request.IncidentID, request.Prompt,
	)
	if errors.Is(err, store.ErrConflict) {
		writeError(c, http.StatusConflict, "concurrency_limit", "当前 Agent 运行数已满")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "会话不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "run_failed", "创建 Agent 运行失败")
		return
	}

	if _, err := s.repo.AppendMessage(ctx, store.MessageInput{
		ConversationID: conversationID,
		RunID:          mainRun.ID,
		Role:           "user",
		Content:        request.Prompt,
		Status:         "complete",
	}); err != nil {
		s.finishFromPlatform(ctx, mainRun.ID, "failed", "persist_message_failed", "")
		writeError(c, http.StatusInternalServerError, "run_failed", "保存消息失败")
		return
	}

	plan := diagnosisPlan{
		mainRun:        mainRun,
		conversationID: conversationID,
		incidentID:     request.IncidentID,
		prompt:         request.Prompt,
		userID:         identity.UserID,
		userRole:       string(identity.Role),
		pageContext:    request.PageContext,
		scope:          scope,
	}
	if s.opts.DisableResearch {
		updated, startErr := s.startMainDiagnosisRun(ctx, plan, nil, "开始诊断")
		if startErr != nil {
			writeDiagnosisStartError(c, startErr)
			return
		}
		c.JSON(http.StatusAccepted, updated)
		return
	}

	s.persistAndPublish(ctx, mainRun.ID, "run.status", mustJSON(runStatusData{
		Status:  "queued",
		Message: "研究子运行正在检索知识库与故障史",
	}))
	researchPrompt := fmt.Sprintf(
		"请针对当前故障 %s 执行只读研究，检索相关知识条目与历史故障，输出带引用的研究笔记 JSON。",
		request.IncidentID,
	)
	researchRun, err := s.repo.CreateResearchRun(ctx, mainRun.ID, identity.UserID, researchPrompt)
	if err != nil {
		slog.Warn("create research run failed", "run", mainRun.ID, "error", err)
		updated, startErr := s.startMainDiagnosisRun(ctx, plan, nil, "研究子运行未能启动，已直接开始诊断")
		if startErr != nil {
			writeDiagnosisStartError(c, startErr)
			return
		}
		c.JSON(http.StatusAccepted, updated)
		return
	}
	plan.researchRunID = researchRun.ID
	mainRun.ResearchRunID = researchRun.ID
	s.persistAndPublish(ctx, researchRun.ID, "run.status", mustJSON(runStatusData{
		Status:  "running",
		Message: "正在检索知识库与故障史",
	}))

	researchRequest, err := s.buildResearchAgentRequest(ctx, plan, researchRun, researchPrompt)
	if err != nil {
		s.finishFromPlatform(ctx, researchRun.ID, "failed", "session_token_failed", err.Error())
		updated, startErr := s.startMainDiagnosisRun(ctx, plan, nil, "研究子运行凭据签发失败，已直接开始诊断")
		if startErr != nil {
			writeDiagnosisStartError(c, startErr)
			return
		}
		c.JSON(http.StatusAccepted, updated)
		return
	}
	if err := s.opts.AgentClient.StartRun(ctx, researchRequest); err != nil {
		slog.Warn("start research agent run failed", "run", researchRun.ID, "error", err)
		s.finishFromPlatform(ctx, researchRun.ID, "failed", err.Error(), "")
		updated, startErr := s.startMainDiagnosisRun(ctx, plan, nil, "研究子运行启动失败，已直接开始诊断")
		if startErr != nil {
			writeDiagnosisStartError(c, startErr)
			return
		}
		c.JSON(http.StatusAccepted, updated)
		return
	}
	go s.followResearchRun(plan, researchRun.ID)
	c.JSON(http.StatusAccepted, mainRun)
}

func (s *server) buildResearchAgentRequest(
	ctx context.Context,
	plan diagnosisPlan,
	researchRun store.AgentRun,
	researchPrompt string,
) (agentclient.RunRequest, error) {
	scope := plan.scope
	sessionToken, sessionExpiresAt, err := s.opts.SessionSigner.Sign(auth.SessionIdentity{
		ConversationID: plan.conversationID,
		UserID:         plan.userID,
		Mode:           auth.SessionModeResearch,
		Scope: auth.SessionScope{
			TargetID:   scope.TargetID,
			Namespace:  scope.Namespace,
			IncidentID: scope.IncidentID,
		},
	})
	if err != nil {
		return agentclient.RunRequest{}, err
	}
	contextRequest := createRunRequest{
		IncidentID:  plan.incidentID,
		PageContext: plan.pageContext,
		Scope:       &scope,
		Prompt:      researchPrompt,
	}
	runContext := s.buildAgentRunContext(ctx, contextRequest)
	if runContext.Incident != nil {
		runContext.Incident.ResearchNotes = nil
	}
	return agentclient.RunRequest{
		RunID:             researchRun.ID,
		ConversationID:    plan.conversationID,
		Mode:              "research",
		Prompt:            researchPrompt,
		UserID:            plan.userID,
		UserRole:          plan.userRole,
		IncidentID:        plan.incidentID,
		PageContext:       plan.pageContext,
		Scope:             &scope,
		Context:           runContext,
		MCPToken:          sessionToken,
		MCPTokenExpiresAt: sessionExpiresAt.UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *server) startMainDiagnosisRun(
	ctx context.Context,
	plan diagnosisPlan,
	note *store.ResearchNote,
	statusMessage string,
) (store.AgentRun, error) {
	mainRun, err := s.repo.GetAgentRunInternal(ctx, plan.mainRun.ID)
	if err != nil {
		return store.AgentRun{}, err
	}
	if mainRun.Status != "queued" {
		return mainRun, nil
	}
	started, err := s.repo.StartAgentRun(ctx, mainRun.ID)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			s.finishFromPlatform(ctx, mainRun.ID, "failed", "concurrency_limit", "当前 Agent 运行数已满")
		} else {
			s.finishFromPlatform(ctx, mainRun.ID, "failed", "run_start_failed", err.Error())
		}
		return mainRun, err
	}
	if statusMessage == "" {
		if note != nil {
			statusMessage = "研究笔记已生成，开始诊断"
		} else {
			statusMessage = "开始诊断"
		}
	}
	s.persistAndPublish(ctx, started.ID, "run.status", mustJSON(runStatusData{
		Status:  "running",
		Message: statusMessage,
	}))

	history, _ := s.repo.ListConversationHistory(ctx, plan.conversationID, 40)
	previous := make([]agentclient.PreviousTurn, 0, len(history))
	for _, message := range history {
		if message.Role != "user" && message.Role != "assistant" {
			continue
		}
		if message.RunID == started.ID || (plan.researchRunID != "" && message.RunID == plan.researchRunID) {
			continue
		}
		previous = append(previous, agentclient.PreviousTurn{Role: message.Role, Content: message.Content})
	}
	scope := plan.scope
	sessionToken, sessionExpiresAt, tokenErr := s.opts.SessionSigner.Sign(auth.SessionIdentity{
		ConversationID: plan.conversationID,
		UserID:         plan.userID,
		Mode:           auth.SessionModeDiagnose,
		Scope: auth.SessionScope{
			TargetID:   scope.TargetID,
			Namespace:  scope.Namespace,
			IncidentID: scope.IncidentID,
		},
	})
	if tokenErr != nil {
		s.finishFromPlatform(ctx, started.ID, "failed", "session_token_failed", tokenErr.Error())
		return started, tokenErr
	}
	contextRequest := createRunRequest{
		IncidentID:  plan.incidentID,
		PageContext: plan.pageContext,
		Scope:       &scope,
		Prompt:      plan.prompt,
	}
	runContext := s.buildAgentRunContext(ctx, contextRequest)
	if runContext.Incident != nil {
		if note != nil {
			runContext.Incident.ResearchNotes = []agentclient.ResearchPrompt{{
				ID:       note.ID,
				Summary:  note.Summary,
				Findings: note.Findings,
			}}
		} else {
			runContext.Incident.ResearchNotes = nil
		}
	}
	agentRequest := agentclient.RunRequest{
		RunID:             started.ID,
		ConversationID:    plan.conversationID,
		Mode:              "diagnose",
		Prompt:            plan.prompt,
		UserID:            plan.userID,
		UserRole:          plan.userRole,
		IncidentID:        plan.incidentID,
		PageContext:       plan.pageContext,
		Scope:             &scope,
		Context:           runContext,
		MCPToken:          sessionToken,
		MCPTokenExpiresAt: sessionExpiresAt.UTC().Format(time.RFC3339Nano),
		Previous:          previous,
	}
	if err := s.opts.AgentClient.StartRun(ctx, agentRequest); err != nil {
		slog.Warn("start main diagnosis agent run failed", "run", started.ID, "error", err)
		s.finishFromPlatform(ctx, started.ID, "failed", err.Error(), "")
		return started, err
	}
	go s.followAgentRun(started.ID)
	return started, nil
}

func writeDiagnosisStartError(c *gin.Context, err error) {
	if errors.Is(err, store.ErrConflict) {
		writeError(c, http.StatusConflict, "concurrency_limit", "当前 Agent 运行数已满")
		return
	}
	writeError(c, http.StatusBadGateway, "agent_unavailable", "Agent 服务暂不可用")
}

func (s *server) startMainAfterResearch(plan diagnosisPlan, note *store.ResearchNote, message string) {
	if _, err := s.startMainDiagnosisRun(context.Background(), plan, note, message); err != nil {
		slog.Warn("continue main diagnosis after research failed", "run", plan.mainRun.ID, "error", err)
	}
}

func (s *server) followResearchRun(plan diagnosisPlan, researchRunID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var note *store.ResearchNote
	statusMessage := ""
	handled := false
	err := s.consumeAgentStream(ctx, researchRunID, func(ctx context.Context, eventType string, data []byte) bool {
		if !strings.HasPrefix(eventType, "run.") {
			s.handleAgentEvent(ctx, researchRunID, eventType, data)
			return true
		}
		switch eventType {
		case "run.completed":
			note, statusMessage = s.completeResearchRun(ctx, plan, researchRunID, data)
			handled = true
			return false
		case "run.aborted":
			var payload runAbortedData
			_ = json.Unmarshal(data, &payload)
			s.finishFromPlatform(ctx, researchRunID, "aborted", "", payload.Reason)
			statusMessage = "研究子运行已中止，已直接开始诊断"
			handled = true
			return false
		case "run.failed":
			var payload runFailedData
			_ = json.Unmarshal(data, &payload)
			message := payload.Error
			if message == "" {
				message = payload.Message
			}
			slog.Warn("research subrun failed", "run", researchRunID, "error", message)
			s.finishFromPlatform(ctx, researchRunID, "failed", message, "")
			statusMessage = "研究子运行失败，已直接开始诊断"
			handled = true
			return false
		default:
			return true
		}
	})
	if handled {
		s.startMainAfterResearch(plan, note, statusMessage)
		return
	}
	if err != nil {
		if run, getErr := s.repo.GetAgentRunInternal(context.Background(), researchRunID); getErr == nil &&
			(run.Status == "running" || run.Status == "queued") {
			s.finishFromPlatform(context.Background(), researchRunID, "failed", err.Error(), "")
			s.startMainAfterResearch(plan, nil, "研究子运行连接中断，已直接开始诊断")
		}
		return
	}
	if run, getErr := s.repo.GetAgentRunInternal(context.Background(), researchRunID); getErr == nil &&
		(run.Status == "running" || run.Status == "queued") {
		s.finishFromPlatform(context.Background(), researchRunID, "failed", "research_event_stream_ended", "")
		s.startMainAfterResearch(plan, nil, "研究子运行未完成，已直接开始诊断")
	}
}

func (s *server) completeResearchRun(ctx context.Context, plan diagnosisPlan, researchRunID string, data []byte) (*store.ResearchNote, string) {
	if current, err := s.repo.GetAgentRunInternal(ctx, researchRunID); err == nil &&
		current.Status != "running" && current.Status != "queued" {
		return nil, ""
	}
	var payload runCompletedData
	if err := json.Unmarshal(data, &payload); err != nil {
		s.finishFromPlatform(ctx, researchRunID, "failed", "research_contract_invalid", err.Error())
		return nil, "研究笔记格式非法，已直接开始诊断"
	}
	output := payload.ResearchOutput
	if output == nil {
		if len(payload.Contract) > 0 {
			output, _ = decodeResearchOutput(payload.Contract)
		} else if payload.Message != nil {
			output, _ = decodeResearchOutput([]byte(payload.Message.Content))
		}
	}
	if output == nil {
		s.finishFromPlatform(ctx, researchRunID, "failed", "research_contract_invalid", "研究子运行未输出研究笔记 JSON")
		return nil, "研究笔记缺失，已直接开始诊断"
	}
	validated, err := s.validateResearchOutput(ctx, *output)
	if err != nil {
		s.finishFromPlatform(ctx, researchRunID, "failed", "research_note_invalid", err.Error())
		return nil, "研究笔记没有有效引用，已直接开始诊断"
	}
	note, err := s.repo.CreateResearchNote(ctx, store.ResearchNoteInput{
		IncidentID:     plan.incidentID,
		RunID:          researchRunID,
		ConversationID: plan.conversationID,
		Summary:        validated.Summary,
		Findings:       validated.Findings,
	})
	if err != nil {
		s.finishFromPlatform(ctx, researchRunID, "failed", "research_note_persist_failed", err.Error())
		return nil, "研究笔记保存失败，已直接开始诊断"
	}
	var persistedMessage *store.Message
	if message, appendErr := s.repo.AppendMessage(ctx, store.MessageInput{
		ConversationID: plan.conversationID,
		RunID:          researchRunID,
		Role:           "assistant",
		Content:        formatResearchNoteMessage(note),
		Status:         "complete",
	}); appendErr == nil {
		persistedMessage = &message
	} else {
		slog.Warn("persist research note message failed", "run", researchRunID, "error", appendErr)
	}
	if _, err := s.repo.FinishAgentRun(ctx, researchRunID, "completed", "", ""); err != nil {
		return &note, "研究笔记已生成，开始诊断"
	}
	s.persistAndPublish(ctx, researchRunID, "run.completed", mustJSON(runCompletedData{
		Message:  persistedMessage,
		Research: &note,
		Summary:  note.Summary,
	}))
	return &note, "研究笔记已生成，开始诊断"
}

func decodeResearchOutput(raw []byte) (*store.ResearchOutput, error) {
	text := strings.TrimSpace(string(stripJSONFence(json.RawMessage(raw))))
	var output store.ResearchOutput
	if err := json.Unmarshal([]byte(text), &output); err != nil {
		return nil, err
	}
	return &output, nil
}

func (s *server) validateResearchOutput(
	ctx context.Context,
	output store.ResearchOutput,
) (store.ResearchOutput, error) {
	summary := truncateRunes(strings.TrimSpace(output.Summary), researchSummaryMaxRunes)
	if summary == "" {
		return store.ResearchOutput{}, errors.New("研究笔记缺少 summary")
	}
	findings := make([]store.ResearchFinding, 0, min(len(output.Findings), researchFindingsMax))
	incidentCache := map[string]bool{}
	for _, finding := range output.Findings {
		if len(findings) >= researchFindingsMax {
			break
		}
		claim := truncateRunes(strings.TrimSpace(finding.Claim), researchClaimMaxRunes)
		evidence := truncateRunes(strings.TrimSpace(finding.Evidence), researchEvidenceMaxRunes)
		if claim == "" || evidence == "" {
			continue
		}
		knowledgeIDs, err := s.validateKnowledgeRefs(ctx, finding.KnowledgeEntryIDs)
		if err != nil {
			return store.ResearchOutput{}, err
		}
		incidentIDs := make([]string, 0, min(len(finding.IncidentIDs), researchRefsMax))
		for _, id := range uniqueNonEmptyStrings(finding.IncidentIDs) {
			if len(incidentIDs) >= researchRefsMax {
				break
			}
			exists, cached := incidentCache[id]
			if !cached {
				_, getErr := s.repo.GetIncident(ctx, id)
				if getErr == nil {
					exists = true
				} else if !errors.Is(getErr, store.ErrNotFound) {
					return store.ResearchOutput{}, getErr
				}
				incidentCache[id] = exists
			}
			if exists {
				incidentIDs = append(incidentIDs, id)
			}
		}
		if len(knowledgeIDs) == 0 && len(incidentIDs) == 0 {
			continue
		}
		findings = append(findings, store.ResearchFinding{
			Claim:             claim,
			Evidence:          evidence,
			KnowledgeEntryIDs: knowledgeIDs,
			IncidentIDs:       incidentIDs,
		})
	}
	if len(findings) == 0 {
		return store.ResearchOutput{}, errors.New("研究笔记没有带有效引用的发现")
	}
	return store.ResearchOutput{Summary: summary, Findings: findings}, nil
}

func (s *server) validateKnowledgeRefs(ctx context.Context, raw []string) ([]string, error) {
	refs := uniqueNonEmptyStrings(raw)
	if len(refs) == 0 {
		return []string{}, nil
	}
	entries, err := s.repo.ListKnowledgeEntriesByIDs(ctx, refs)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		existing[entry.ID] = struct{}{}
	}
	result := make([]string, 0, min(len(refs), researchRefsMax))
	for _, ref := range refs {
		if len(result) >= researchRefsMax {
			break
		}
		if _, ok := existing[ref]; ok {
			result = append(result, ref)
		}
	}
	return result, nil
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit == 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func mergeUniqueStrings(groups ...[]string) []string {
	seen := map[string]struct{}{}
	result := []string{}
	for _, group := range groups {
		for _, value := range uniqueNonEmptyStrings(group) {
			if _, ok := seen[value]; ok {
				continue
			}
			seen[value] = struct{}{}
			result = append(result, value)
		}
	}
	return result
}

func researchNoteKnowledgeRefs(notes []store.ResearchNote, runID string) []string {
	if runID == "" || len(notes) == 0 {
		return []string{}
	}
	var selected *store.ResearchNote
	for index := range notes {
		if notes[index].RunID == runID {
			selected = &notes[index]
			break
		}
	}
	if selected == nil {
		return []string{}
	}
	groups := make([][]string, 0, len(selected.Findings))
	for _, finding := range selected.Findings {
		groups = append(groups, finding.KnowledgeEntryIDs)
	}
	return mergeUniqueStrings(groups...)
}

func formatResearchNoteMessage(note store.ResearchNote) string {
	var builder strings.Builder
	builder.WriteString("## 研究笔记\n\n")
	builder.WriteString("> 笔记 ID：")
	builder.WriteString(note.ID)
	builder.WriteString("\n\n")
	builder.WriteString(note.Summary)
	for _, finding := range note.Findings {
		builder.WriteString("\n\n- ")
		builder.WriteString(finding.Claim)
		builder.WriteString("\n  - 证据：")
		builder.WriteString(finding.Evidence)
		if len(finding.KnowledgeEntryIDs) > 0 {
			builder.WriteString("\n  - 知识条目：")
			builder.WriteString(strings.Join(finding.KnowledgeEntryIDs, "、"))
		}
		if len(finding.IncidentIDs) > 0 {
			builder.WriteString("\n  - 故障引用：")
			builder.WriteString(strings.Join(finding.IncidentIDs, "、"))
		}
	}
	return strings.TrimSpace(builder.String())
}
