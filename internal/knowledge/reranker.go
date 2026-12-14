package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

type OpenAIReranker struct {
	baseURL string
	apiKey  string
	model   string
	client  *http.Client
}

func NewOpenAIReranker(baseURL, apiKey, model string) *OpenAIReranker {
	return &OpenAIReranker{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  strings.TrimSpace(apiKey),
		model:   strings.TrimSpace(model),
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

type rerankRequest struct {
	Model           string   `json:"model"`
	Query           string   `json:"query"`
	Documents       []string `json:"documents"`
	ReturnDocuments bool     `json:"return_documents"`
}

type rerankResponse struct {
	Results []struct {
		Index          int      `json:"index"`
		RelevanceScore *float64 `json:"relevance_score"`
		Score          *float64 `json:"score"`
	} `json:"results"`
}

func (r *OpenAIReranker) Rerank(ctx context.Context, query string, documents []string) ([]float64, error) {
	if len(documents) == 0 {
		return []float64{}, nil
	}
	if r.baseURL == "" || r.model == "" {
		return nil, fmt.Errorf("rerank base URL and model are required")
	}
	payload, err := json.Marshal(rerankRequest{
		Model:           r.model,
		Query:           query,
		Documents:       documents,
		ReturnDocuments: false,
	})
	if err != nil {
		return nil, fmt.Errorf("encode rerank request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/rerank", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create rerank request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if r.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+r.apiKey)
	}
	response, err := r.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("request rerank endpoint: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read rerank response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("rerank endpoint returned %d", response.StatusCode)
	}
	var decoded rerankResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("decode rerank response: %w", err)
	}
	if len(decoded.Results) != len(documents) {
		return nil, fmt.Errorf(
			"rerank endpoint returned %d results for %d documents",
			len(decoded.Results),
			len(documents),
		)
	}
	scores := make([]float64, len(documents))
	seen := make([]bool, len(documents))
	for _, result := range decoded.Results {
		if result.Index < 0 || result.Index >= len(documents) {
			return nil, fmt.Errorf("rerank result index %d is out of range", result.Index)
		}
		if seen[result.Index] {
			return nil, fmt.Errorf("rerank result index %d is duplicated", result.Index)
		}
		seen[result.Index] = true
		score := result.RelevanceScore
		if score == nil {
			score = result.Score
		}
		if score == nil {
			return nil, fmt.Errorf("rerank result index %d has no score", result.Index)
		}
		if math.IsNaN(*score) || math.IsInf(*score, 0) {
			return nil, fmt.Errorf("rerank result index %d has a non-finite score", result.Index)
		}
		scores[result.Index] = *score
	}
	for index, found := range seen {
		if !found {
			return nil, fmt.Errorf("rerank result index %d is missing", index)
		}
	}
	return scores, nil
}
