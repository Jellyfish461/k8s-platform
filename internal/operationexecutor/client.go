package operationexecutor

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

type Client struct {
	baseURL string
	token   string
	client  *http.Client
}

func NewClient(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		token:   token,
		client:  &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *Client) ExecuteOperation(ctx context.Context, operationID string) (store.Operation, error) {
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		fmt.Sprintf("%s/internal/operations/%s/execute", c.baseURL, operationID),
		bytes.NewBufferString(`{}`),
	)
	if err != nil {
		return store.Operation{}, fmt.Errorf("create execution request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := c.client.Do(request)
	if err != nil {
		return store.Operation{}, fmt.Errorf("call mcp executor: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return store.Operation{}, fmt.Errorf("read mcp executor response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return store.Operation{}, fmt.Errorf("mcp executor returned %d", response.StatusCode)
	}
	var operation store.Operation
	if err := json.Unmarshal(body, &operation); err != nil {
		return store.Operation{}, fmt.Errorf("decode mcp executor response: %w", err)
	}
	return operation, nil
}
