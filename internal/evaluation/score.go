package evaluation

import (
	"math"
	"strconv"
	"strings"

	"k8s-platform/internal/store"
)

type Ranking struct {
	Rank       int
	Top1       bool
	Top3       bool
	Cause      string
	Confidence float64
}

func MatchCause(causes []store.RootCauseCandidate, keywords []string) Ranking {
	normalized := make([]string, 0, len(keywords))
	for _, keyword := range keywords {
		keyword = strings.ToLower(strings.TrimSpace(keyword))
		if keyword != "" {
			normalized = append(normalized, keyword)
		}
	}
	for index, candidate := range causes {
		cause := strings.ToLower(candidate.Cause)
		for _, keyword := range normalized {
			if strings.Contains(cause, keyword) {
				rank := index + 1
				return Ranking{
					Rank:       rank,
					Top1:       rank == 1,
					Top3:       rank <= 3,
					Cause:      candidate.Cause,
					Confidence: candidate.Confidence,
				}
			}
		}
	}
	return Ranking{}
}

type Attempt struct {
	Run        int    `json:"run"`
	IncidentID string `json:"incident_id,omitempty"`
	RuleRank   int    `json:"rule_rank"`
	RuleTop1   bool   `json:"rule_top1"`
	RuleTop3   bool   `json:"rule_top3"`
	RuleMS     int64  `json:"rule_ms"`
	AgentRank  int    `json:"agent_rank"`
	AgentTop1  bool   `json:"agent_top1"`
	AgentTop3  bool   `json:"agent_top3"`
	AgentMS    int64  `json:"agent_ms"`
	ToolCalls  int    `json:"tool_calls"`
	Status     string `json:"status,omitempty"`
	Error      string `json:"error,omitempty"`
}

type Row struct {
	Fault         string    `json:"fault"`
	StandardCause string    `json:"standard_cause"`
	IncidentID    string    `json:"incident_id,omitempty"`
	RuleRank      int       `json:"rule_rank"`
	RuleTop1      bool      `json:"rule_top1"`
	RuleTop3      bool      `json:"rule_top3"`
	RuleMS        int64     `json:"rule_ms"`
	AgentRank     int       `json:"agent_rank"`
	AgentTop1     bool      `json:"agent_top1"`
	AgentTop3     bool      `json:"agent_top3"`
	AgentMS       int64     `json:"agent_ms"`
	ToolCalls     int       `json:"tool_calls"`
	Error         string    `json:"error,omitempty"`
	Attempts      []Attempt `json:"attempts"`
}

type Summary struct {
	Total         int     `json:"total"`
	Attempts      int     `json:"attempts"`
	Aborted       int     `json:"aborted"`
	RuleTop1      int     `json:"rule_top1"`
	RuleTop3      int     `json:"rule_top3"`
	AgentTop1     int     `json:"agent_top1"`
	AgentTop3     int     `json:"agent_top3"`
	AvgRuleMS     int64   `json:"avg_rule_ms"`
	AvgAgentMS    int64   `json:"avg_agent_ms"`
	AvgToolCalls  float64 `json:"avg_tool_calls"`
	RuleTop1Rate  float64 `json:"rule_top1_rate"`
	RuleTop3Rate  float64 `json:"rule_top3_rate"`
	AgentTop1Rate float64 `json:"agent_top1_rate"`
	AgentTop3Rate float64 `json:"agent_top3_rate"`
}

func Aggregate(fault, standardCause string, attempts []Attempt) Row {
	row := Row{
		Fault:         fault,
		StandardCause: standardCause,
		Attempts:      attempts,
	}
	if len(attempts) == 0 {
		row.Error = "no attempts were recorded"
		return row
	}
	row.IncidentID = attempts[0].IncidentID
	row.RuleTop1 = true
	row.RuleTop3 = true
	row.AgentTop1 = true
	row.AgentTop3 = true
	var ruleMS, agentMS int64
	var ruleRows, agentRows, toolCalls int
	for _, attempt := range attempts {
		row.RuleTop1 = row.RuleTop1 && attempt.RuleTop1
		row.RuleTop3 = row.RuleTop3 && attempt.RuleTop3
		row.AgentTop1 = row.AgentTop1 && attempt.AgentTop1 && attempt.Status == "completed"
		row.AgentTop3 = row.AgentTop3 && attempt.AgentTop3 && attempt.Status == "completed"
		if attempt.RuleRank > row.RuleRank {
			row.RuleRank = attempt.RuleRank
		}
		if attempt.AgentRank > row.AgentRank {
			row.AgentRank = attempt.AgentRank
		}
		if attempt.RuleMS > 0 {
			ruleMS += attempt.RuleMS
			ruleRows++
		}
		if attempt.AgentMS > 0 {
			agentMS += attempt.AgentMS
			agentRows++
		}
		toolCalls += attempt.ToolCalls
		if attempt.Error != "" {
			row.Error = appendMessage(row.Error, "run "+strconv.Itoa(attempt.Run)+": "+attempt.Error)
		}
	}
	if ruleRows > 0 {
		row.RuleMS = ruleMS / int64(ruleRows)
	}
	if agentRows > 0 {
		row.AgentMS = agentMS / int64(agentRows)
	}
	row.ToolCalls = int(math.Round(float64(toolCalls) / float64(len(attempts))))
	return row
}

func appendMessage(current, next string) string {
	if current == "" {
		return next
	}
	return current + "; " + next
}

func Summarize(rows []Row) Summary {
	summary := Summary{Total: len(rows)}
	var ruleMS, agentMS int64
	var ruleMSRows, agentMSRows int
	var toolCalls int
	for _, row := range rows {
		if row.RuleTop1 {
			summary.RuleTop1++
		}
		if row.RuleTop3 {
			summary.RuleTop3++
		}
		if row.AgentTop1 {
			summary.AgentTop1++
		}
		if row.AgentTop3 {
			summary.AgentTop3++
		}
		for _, attempt := range row.Attempts {
			summary.Attempts++
			if attempt.Status == "aborted" {
				summary.Aborted++
			}
		}
		if row.RuleMS > 0 {
			ruleMS += row.RuleMS
			ruleMSRows++
		}
		if row.AgentMS > 0 {
			agentMS += row.AgentMS
			agentMSRows++
		}
		if row.ToolCalls > 0 {
			toolCalls += row.ToolCalls
		}
	}
	if summary.Total > 0 {
		total := float64(summary.Total)
		summary.RuleTop1Rate = float64(summary.RuleTop1) / total
		summary.RuleTop3Rate = float64(summary.RuleTop3) / total
		summary.AgentTop1Rate = float64(summary.AgentTop1) / total
		summary.AgentTop3Rate = float64(summary.AgentTop3) / total
		summary.AvgToolCalls = float64(toolCalls) / total
	}
	if ruleMSRows > 0 {
		summary.AvgRuleMS = ruleMS / int64(ruleMSRows)
	}
	if agentMSRows > 0 {
		summary.AvgAgentMS = agentMS / int64(agentMSRows)
	}
	return summary
}
