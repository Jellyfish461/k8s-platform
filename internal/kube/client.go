package kube

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const BusinessContext = "k8s-business"

type ClientProvider interface {
	Client(kubeconfigPath string) (kubernetes.Interface, error)
}

type RESTConfigProvider interface {
	RESTConfig(kubeconfigPath string) (*rest.Config, error)
}

type cachedClient struct {
	client  kubernetes.Interface
	modTime time.Time
	size    int64
}

type cachedDynamicClient struct {
	client  dynamic.Interface
	modTime time.Time
	size    int64
}

type kubeconfigInfo struct {
	modTime time.Time
	size    int64
}

type ClientFactory struct {
	mu       sync.Mutex
	client   kubernetes.Interface
	clients  map[string]cachedClient
	dynamics map[string]cachedDynamicClient
}

func NewClientFactory() *ClientFactory {
	return &ClientFactory{clients: map[string]cachedClient{}, dynamics: map[string]cachedDynamicClient{}}
}

func NewClientFactoryWithClient(client kubernetes.Interface) *ClientFactory {
	return &ClientFactory{client: client, clients: map[string]cachedClient{}, dynamics: map[string]cachedDynamicClient{}}
}

func (f *ClientFactory) Client(kubeconfigPath string) (kubernetes.Interface, error) {
	path := strings.TrimSpace(kubeconfigPath)
	if path == "" {
		return nil, fmt.Errorf("kubeconfig path is empty")
	}
	if f.client != nil {
		return f.client, nil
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

	config, err := loadRESTConfig(path)
	if err != nil {
		return nil, err
	}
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

func (f *ClientFactory) RESTConfig(kubeconfigPath string) (*rest.Config, error) {
	path := strings.TrimSpace(kubeconfigPath)
	if path == "" {
		return nil, fmt.Errorf("kubeconfig path is empty")
	}
	if f.client != nil {
		return &rest.Config{Host: "https://kubernetes.fixed.invalid"}, nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("stat kubeconfig: %w", err)
	}
	config, err := loadRESTConfig(path)
	if err != nil {
		return nil, err
	}
	return config, nil
}

func loadRESTConfig(kubeconfigPath string) (*rest.Config, error) {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	loadingRules.ExplicitPath = kubeconfigPath
	clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		loadingRules,
		&clientcmd.ConfigOverrides{CurrentContext: BusinessContext},
	)
	config, err := clientConfig.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig context %s: %w", BusinessContext, err)
	}
	config.Timeout = 10 * time.Second
	config.QPS = 20
	config.Burst = 40
	return config, nil
}
