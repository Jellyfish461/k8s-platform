package api

import (
	"context"
	"io"
	"strings"
	"sync"

	"k8s-platform/internal/agentclient"
)

type fakeAgentClient struct {
	mu       sync.Mutex
	starts   []agentclient.RunRequest
	aborts   []string
	startErr error
	stream   string
	holdOpen bool
	release  chan struct{}
}

func (f *fakeAgentClient) StartRun(_ context.Context, request agentclient.RunRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, request)
	return f.startErr
}

func (f *fakeAgentClient) StreamEvents(context.Context, string, string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.holdOpen {
		release := f.release
		reader, writer := io.Pipe()
		go func() {
			_, _ = writer.Write([]byte(": waiting\n\n"))
			<-release
			_ = writer.Close()
		}()
		return reader, nil
	}
	return io.NopCloser(strings.NewReader(f.stream)), nil
}

func (f *fakeAgentClient) AbortRun(_ context.Context, runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborts = append(f.aborts, runID)
	if f.holdOpen {
		select {
		case <-f.release:
		default:
			close(f.release)
		}
	}
	return nil
}
