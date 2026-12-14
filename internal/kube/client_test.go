package kube

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRESTConfigUsesCurrentContext(t *testing.T) {
	path := writeKubeconfig(t, "other", true)
	config, err := loadRESTConfig(path)
	if err != nil {
		t.Fatalf("load REST config: %v", err)
	}
	if config.Host != "https://other.example.invalid:6443" {
		t.Fatalf("host = %q, want current context", config.Host)
	}
}

func TestLoadRESTConfigUsesExplicitContext(t *testing.T) {
	path := writeKubeconfig(t, "other", true)
	config, err := loadRESTConfig(path, "k8s-business")
	if err != nil {
		t.Fatalf("load REST config: %v", err)
	}
	if config.Host != "https://business.example.invalid:6443" {
		t.Fatalf("host = %q, want explicit context", config.Host)
	}
}

func TestLoadRESTConfigReportsMissingExplicitContext(t *testing.T) {
	path := writeKubeconfig(t, "other", false)
	if _, err := loadRESTConfig(path, "missing"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("error = %v, want missing context name", err)
	}
}

func writeKubeconfig(t *testing.T, currentContext string, includeBusiness bool) string {
	t.Helper()
	businessContext := ""
	if includeBusiness {
		businessContext = `
- name: k8s-business
  context:
    cluster: business-cluster
    user: business-user
`
	}
	content := `apiVersion: v1
kind: Config
clusters:
- name: business-cluster
  cluster:
    server: https://business.example.invalid:6443
    insecure-skip-tls-verify: true
- name: other-cluster
  cluster:
    server: https://other.example.invalid:6443
    insecure-skip-tls-verify: true
contexts:
- name: other
  context:
    cluster: other-cluster
    user: other-user
` + businessContext + `
current-context: ` + currentContext + `
users:
- name: business-user
  user:
    token: fake
- name: other-user
  user:
    token: fake
`
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}
	return path
}
