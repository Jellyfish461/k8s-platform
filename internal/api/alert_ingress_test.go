package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestAlertIngressUsesPathTargetAndIgnoresLabels(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	admin := loginToken(t, harness.router, "admin@example.invalid", "correct-password")

	rotated := performRequest(harness.router, http.MethodPost, "/api/v1/targets/tgt-business/alert-ingress", admin, "")
	if rotated.Code != http.StatusOK {
		t.Fatalf("rotate ingress status = %d, body = %s", rotated.Code, rotated.Body.String())
	}
	var ingress struct {
		Path       string `json:"alert_ingress_path"`
		Token      string `json:"alert_ingress_token"`
		TargetID   string `json:"target_id"`
		Configured bool   `json:"alert_ingress_configured"`
	}
	if err := json.Unmarshal(rotated.Body.Bytes(), &ingress); err != nil {
		t.Fatalf("decode ingress response: %v", err)
	}
	if ingress.Path != "/api/v1/webhooks/alertmanager/tgt-business" || ingress.Token == "" || ingress.TargetID != "tgt-business" || !ingress.Configured {
		t.Fatalf("unexpected ingress response: %+v", ingress)
	}

	payload := `{"status":"firing","alerts":[{"status":"firing","labels":{"alertname":"IngressScoped","namespace":"business","workload":"api","target_id":"tgt-other","cluster_id":"tgt-other","severity":"warning"},"annotations":{"summary":"scoped"},"startsAt":"2026-12-14T02:00:00Z"}]}`
	unauthorized := performRequest(harness.router, http.MethodPost, ingress.Path, "", payload)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("missing ingress token status = %d, body = %s", unauthorized.Code, unauthorized.Body.String())
	}

	response := performRequest(harness.router, http.MethodPost, ingress.Path, ingress.Token, payload)
	if response.Code != http.StatusOK {
		t.Fatalf("target ingress status = %d, body = %s", response.Code, response.Body.String())
	}
	var webhook webhookResponse
	if err := json.Unmarshal(response.Body.Bytes(), &webhook); err != nil {
		t.Fatalf("decode webhook response: %v", err)
	}
	if len(webhook.Incidents) != 1 {
		t.Fatalf("webhook incidents = %+v", webhook)
	}
	detail := fetchIncidentDetail(t, harness.router, webhook.Incidents[0])
	if detail.Incident.TargetID != "tgt-business" {
		t.Fatalf("incident target = %q, want tgt-business", detail.Incident.TargetID)
	}
	if detail.Incident.GroupKey != "tgt-business|business/api" {
		t.Fatalf("incident group key = %q", detail.Incident.GroupKey)
	}

	legacy := performRequest(harness.router, http.MethodPost, "/api/v1/webhooks/alertmanager", "", `{"status":"firing","alerts":[{"status":"firing","labels":{"alertname":"LegacySingleCluster","namespace":"business","workload":"legacy","severity":"warning"},"annotations":{"summary":"legacy"},"startsAt":"2026-12-14T02:01:00Z"}]}`)
	if legacy.Code != http.StatusOK {
		t.Fatalf("legacy ingress status = %d, body = %s", legacy.Code, legacy.Body.String())
	}
}

func TestLegacyAlertIngressRequiresTargetWhenAmbiguous(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	if _, err := harness.repo.CreateTarget(t.Context(), store.TargetInput{
		Name: "second", Kind: "cluster", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("create second cluster target: %v", err)
	}
	response := performRequest(harness.router, http.MethodPost, "/api/v1/webhooks/alertmanager", "", `{"status":"firing","alerts":[{"status":"firing","labels":{"alertname":"Ambiguous","namespace":"business","severity":"warning"},"annotations":{"summary":"ambiguous"},"startsAt":"2026-12-14T02:02:00Z"}]}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("ambiguous legacy ingress status = %d, body = %s", response.Code, response.Body.String())
	}
}
