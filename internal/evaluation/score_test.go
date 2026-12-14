package evaluation

import (
	"testing"

	"k8s-platform/internal/store"
)

func TestMatchCause(t *testing.T) {
	causes := []store.RootCauseCandidate{
		{Cause: "Pod 容器反复退出，触发 CrashLoopBackOff", Confidence: 0.82},
		{Cause: "工作负载环境变量配置错误", Confidence: 0.9},
		{Cause: "镜像标签不存在导致拉取失败", Confidence: 0.8},
		{Cause: "节点磁盘压力触发驱逐", Confidence: 0.7},
	}
	tests := []struct {
		name      string
		keywords  []string
		wantRank  int
		wantTop1  bool
		wantTop3  bool
		wantCause string
	}{
		{name: "first", keywords: []string{"CrashLoop"}, wantRank: 1, wantTop1: true, wantTop3: true, wantCause: causes[0].Cause},
		{name: "second", keywords: []string{"环境变量"}, wantRank: 2, wantTop1: false, wantTop3: true, wantCause: causes[1].Cause},
		{name: "third case insensitive", keywords: []string{"镜像"}, wantRank: 3, wantTop1: false, wantTop3: true, wantCause: causes[2].Cause},
		{name: "fourth", keywords: []string{"磁盘"}, wantRank: 4, wantTop1: false, wantTop3: false, wantCause: causes[3].Cause},
		{name: "no match", keywords: []string{"Kafka"}, wantRank: 0, wantTop1: false, wantTop3: false},
		{name: "empty keywords", keywords: nil, wantRank: 0, wantTop1: false, wantTop3: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := MatchCause(causes, test.keywords)
			if got.Rank != test.wantRank || got.Top1 != test.wantTop1 || got.Top3 != test.wantTop3 || got.Cause != test.wantCause {
				t.Fatalf("MatchCause() = %+v, want rank=%d top1=%v top3=%v cause=%q",
					got, test.wantRank, test.wantTop1, test.wantTop3, test.wantCause)
			}
		})
	}
}

func TestSummarize(t *testing.T) {
	rows := []Row{
		{RuleTop1: true, RuleTop3: true, RuleMS: 1000, AgentTop3: true, AgentMS: 5000, ToolCalls: 2},
		{RuleTop3: true, RuleMS: 3000, AgentTop1: true, AgentTop3: true, AgentMS: 7000, ToolCalls: 4},
		{Error: "timeout"},
	}
	got := Summarize(rows)
	if got.Total != 3 || got.RuleTop1 != 1 || got.RuleTop3 != 2 || got.AgentTop1 != 1 || got.AgentTop3 != 2 {
		t.Fatalf("counts = %+v", got)
	}
	if got.AvgRuleMS != 2000 || got.AvgAgentMS != 6000 {
		t.Fatalf("durations = %+v", got)
	}
	if got.AvgToolCalls != 2 {
		t.Fatalf("avg tool calls = %v, want 2", got.AvgToolCalls)
	}
	if got.RuleTop1Rate != 1.0/3 || got.RuleTop3Rate != 2.0/3 || got.AgentTop1Rate != 1.0/3 || got.AgentTop3Rate != 2.0/3 {
		t.Fatalf("rates = %+v", got)
	}
}
