package kube

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

type ClientProvider interface {
	Client(kubeconfigPath string) (kubernetes.Interface, error)
}

type cachedClient struct {
	client  kubernetes.Interface
	modTime time.Time
	size    int64
}

type ClientFactory struct {
	mu      sync.Mutex
	clients map[string]cachedClient
}

func NewClientFactory() *ClientFactory {
	return &ClientFactory{clients: map[string]cachedClient{}}
}

func (f *ClientFactory) Client(kubeconfigPath string) (kubernetes.Interface, error) {
	path := strings.TrimSpace(kubeconfigPath)
	if path == "" {
		return nil, fmt.Errorf("kubeconfig path is empty")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat kubeconfig: %w", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if cached, ok := f.clients[path]; ok &&
		cached.modTime.Equal(info.ModTime()) &&
		cached.size == info.Size() {
		return cached.client, nil
	}

	config, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig: %w", err)
	}
	config.Timeout = 10 * time.Second
	config.QPS = 20
	config.Burst = 40
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes client: %w", err)
	}
	f.clients[path] = cachedClient{
		client:  client,
		modTime: info.ModTime(),
		size:    info.Size(),
	}
	return client, nil
}
