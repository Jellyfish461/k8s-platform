package kube

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRESTConfigUsesBusinessContext(t *testing.T) {
	path := writeKubeconfig(t, "other", true)
	config, err := loadRESTConfig(path)
	if err != nil {
		t.Fatalf("load REST config: %v", err)
	}
	if config.Host != "https://business.example.invalid:6443" {
		t.Fatalf("host = %q, want business cluster", config.Host)
	}
}

func TestLoadRESTConfigRequiresBusinessContext(t *testing.T) {
	path := writeKubeconfig(t, "other", false)
	if _, err := loadRESTConfig(path); err == nil || !strings.Contains(err.Error(), BusinessContext) {
		t.Fatalf("error = %v, want missing context %s", err, BusinessContext)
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
