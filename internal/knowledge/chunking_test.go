package knowledge

import (
	"strings"
	"testing"
)

func TestChunkKnowledgeForTypeSplitsSOPSteps(t *testing.T) {
	body := `# Redis 排查 SOP

## 适用场景

连接失败。

## 排查步骤

1. 检查 Redis 监听地址。
2. 检查客户端连接池。

## 处置建议

恢复实例后验证。`
	chunks := ChunkKnowledgeForType("sop", "Redis 排查 SOP", body)
	first, second := -1, -1
	for index, chunk := range chunks {
		if strings.HasPrefix(chunk.Heading, "排查步骤 · 检查 Redis 监听地址") {
			first = index
		}
		if strings.HasPrefix(chunk.Heading, "排查步骤 · 检查客户端连接池") {
			second = index
		}
	}
	if first < 0 || second < 0 || first == second {
		t.Fatalf("SOP steps were not split into distinct chunks: %+v", chunks)
	}
	if !strings.Contains(chunks[first].Content, "监听地址") ||
		!strings.Contains(chunks[second].Content, "连接池") {
		t.Fatalf("SOP step content was lost: %+v", chunks)
	}
}

func TestChunkKnowledgeForTypeKeepsCaseSectionsTogether(t *testing.T) {
	body := `# 故障复盘案例

## 时间线

1. 告警触发。
2. 平台完成诊断。

## 结论

重启后恢复。`
	chunks := ChunkKnowledgeForType("case", "故障复盘案例", body)
	timeline := -1
	conclusion := -1
	for index, chunk := range chunks {
		switch chunk.Heading {
		case "时间线":
			timeline = index
		case "结论":
			conclusion = index
		}
	}
	if timeline < 0 || conclusion < 0 {
		t.Fatalf("case sections missing: %+v", chunks)
	}
	if !strings.Contains(chunks[timeline].Content, "告警触发") ||
		!strings.Contains(chunks[timeline].Content, "平台完成诊断") {
		t.Fatalf("case retrospective section was split by list items: %+v", chunks)
	}
}

func TestChunkKnowledgeForTypeKeepsSingleSubheadingStepTogether(t *testing.T) {
	body := `# Redis 排查 SOP

## 排查步骤

### 检查监听地址

1. 读取配置。
2. 核对监听端口。`
	chunks := ChunkKnowledgeForType("sop", "Redis 排查 SOP", body)
	stepChunks := 0
	for _, chunk := range chunks {
		if strings.Contains(chunk.Heading, "检查监听地址") {
			stepChunks++
			if !strings.Contains(chunk.Content, "读取配置") || !strings.Contains(chunk.Content, "核对监听端口") {
				t.Fatalf("single subheading step was split: %+v", chunk)
			}
		}
	}
	if stepChunks != 1 {
		t.Fatalf("single subheading step chunks = %d, want 1: %+v", stepChunks, chunks)
	}
}
