package evaluation

import (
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

type Row struct {
	Fault         string `json:"fault"`
	StandardCause string `json:"standard_cause"`
	IncidentID    string `json:"incident_id,omitempty"`
	RuleRank      int    `json:"rule_rank"`
	RuleTop1      bool   `json:"rule_top1"`
	RuleTop3      bool   `json:"rule_top3"`
	RuleMS        int64  `json:"rule_ms"`
	AgentRank     int    `json:"agent_rank"`
	AgentTop1     bool   `json:"agent_top1"`
	AgentTop3     bool   `json:"agent_top3"`
	AgentMS       int64  `json:"agent_ms"`
	ToolCalls     int    `json:"tool_calls"`
	Error         string `json:"error,omitempty"`
}

type Summary struct {
	Total         int     `json:"total"`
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
