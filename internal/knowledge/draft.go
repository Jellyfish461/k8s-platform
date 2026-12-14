package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

type DraftGenerator interface {
	Draft(ctx context.Context, detail store.IncidentDetail) (string, error)
}

type OpenAIDraftGenerator struct {
	baseURL string
	apiKey  string
	model   string
	client  *http.Client
}

func NewOpenAIDraftGenerator(baseURL, apiKey, model string) *OpenAIDraftGenerator {
	return &OpenAIDraftGenerator{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  strings.TrimSpace(apiKey),
		model:   strings.TrimSpace(model),
		client:  &http.Client{Timeout: 45 * time.Second},
	}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

func (g *OpenAIDraftGenerator) Draft(ctx context.Context, detail store.IncidentDetail) (string, error) {
	if g.baseURL == "" || g.model == "" {
		return "", fmt.Errorf("draft base URL and model are required")
	}
	payload, err := json.Marshal(chatRequest{
		Model: g.model,
		Messages: []chatMessage{
			{
				Role: "system",
				Content: "你是 Kubernetes 与中间件故障复盘助手。只依据给定事实写中文 Markdown，不要虚构。" +
					"必须包含二级标题：症状、根因、证据、有效处置、预防。" +
					"根因不确定时明确写“未确认”，不要编造。",
			},
			{Role: "user", Content: caseDraftPrompt(detail)},
		},
		Temperature: 0.2,
	})
	if err != nil {
		return "", fmt.Errorf("encode draft request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, g.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("create draft request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if g.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+g.apiKey)
	}
	response, err := g.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("request draft endpoint: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("read draft response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("draft endpoint returned %d", response.StatusCode)
	}
	var decoded chatResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", fmt.Errorf("decode draft response: %w", err)
	}
	if len(decoded.Choices) == 0 {
		return "", fmt.Errorf("draft endpoint returned no choices")
	}
	content := strings.TrimSpace(decoded.Choices[0].Message.Content)
	if content == "" {
		return "", fmt.Errorf("draft endpoint returned empty content")
	}
	return content, nil
}

func caseDraftPrompt(detail store.IncidentDetail) string {
	facts := struct {
		Incident   store.Incident                `json:"incident"`
		Signals    []store.Signal                `json:"signals"`
		Diagnoses  []store.Diagnosis             `json:"diagnoses"`
		Operations []store.Operation             `json:"operations"`
		Timeline   []store.IncidentTimelineEntry `json:"timeline"`
	}{
		Incident:   detail.Incident,
		Signals:    detail.Signals,
		Diagnoses:  detail.Diagnoses,
		Operations: detail.Operations,
		Timeline:   detail.Timeline,
	}
	raw, err := json.Marshal(facts)
	if err != nil {
		raw = []byte("{}")
	}
	text := string(raw)
	if len([]rune(text)) > 16000 {
		text = string([]rune(text)[:16000])
	}
	return "请把下面的故障事实写成可发布案例草稿。\n\n事实 JSON：\n" + text
}
