package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/rules"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
)

func TestLoginSuccessAndFailure(t *testing.T) {
	router, _, _, _, _ := newTestServer(t, time.Hour)

	success := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"admin@example.invalid","password":"correct-password"}`)
	if success.Code != http.StatusOK {
		t.Fatalf("login success status = %d, body = %s", success.Code, success.Body.String())
	}
	var response struct {
		Token string `json:"token"`
		User  struct {
			Role auth.Role `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(success.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if response.Token == "" || response.User.Role != auth.RoleAdmin {
		t.Fatalf("unexpected login response: %+v", response)
	}

	failure := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"admin@example.invalid","password":"wrong-password"}`)
	if failure.Code != http.StatusUnauthorized {
		t.Fatalf("login failure status = %d, want 401; body = %s", failure.Code, failure.Body.String())
	}

	unknown := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"nobody@example.invalid","password":"wrong-password"}`)
	if unknown.Code != http.StatusUnauthorized {
		t.Fatalf("unknown user status = %d, want 401", unknown.Code)
	}
}

func TestExpiredTokenRequiresLogin(t *testing.T) {
	router, _, _, _, _ := newTestServer(t, -time.Minute)

	login := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"email":"viewer@example.invalid","password":"viewer-password"}`)
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", login.Code, login.Body.String())
	}
	token := tokenFromResponse(t, login)

	me := performRequest(router, http.MethodGet, "/api/v1/auth/me", token, "")
	if me.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401; body = %s", me.Code, me.Body.String())
	}
}

func TestRolePermissions(t *testing.T) {
	router, _, _, _, _ := newTestServer(t, time.Hour)

	tests := []struct {
		name           string
		email          string
		password       string
		method         string
		path           string
		body           string
		expectedStatus int
	}{
		{"viewer reads incidents", "viewer@example.invalid", "viewer-password", http.MethodGet, "/api/v1/incidents", "", http.StatusOK},
		{"viewer cannot read approvals", "viewer@example.invalid", "viewer-password", http.MethodGet, "/api/v1/approvals", "", http.StatusForbidden},
		{"viewer cannot change settings", "viewer@example.invalid", "viewer-password", http.MethodPut, "/api/v1/settings/auto-execution", `{"enabled":true}`, http.StatusForbidden},
		{"approver reads approvals", "approver@example.invalid", "approver-password", http.MethodGet, "/api/v1/approvals", "", http.StatusOK},
		{"approver cannot change settings", "approver@example.invalid", "approver-password", http.MethodPut, "/api/v1/settings/auto-execution", `{"enabled":true}`, http.StatusForbidden},
		{"admin reads approvals", "admin@example.invalid", "correct-password", http.MethodGet, "/api/v1/approvals", "", http.StatusOK},
		{"admin changes settings", "admin@example.invalid", "correct-password", http.MethodPut, "/api/v1/settings/auto-execution", `{"enabled":true,"whitelist":[]}`, http.StatusOK},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			token := loginToken(t, router, test.email, test.password)
			response := performRequest(router, test.method, test.path, token, test.body)
			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d; body = %s", response.Code, test.expectedStatus, response.Body.String())
			}
		})
	}
}

func TestApprovalInvariants(t *testing.T) {
	router, repo, _, _, _ := newTestServer(t, time.Hour)
	token := loginToken(t, router, "approver@example.invalid", "approver-password")

	self := performRequest(router, http.MethodPost, "/api/v1/operations/op-self/approve", token, `{}`)
	if self.Code != http.StatusForbidden {
		t.Fatalf("self approval status = %d, want 403; body = %s", self.Code, self.Body.String())
	}

	approved := performRequest(router, http.MethodPost, "/api/v1/operations/op-agent/approve", token, `{"reason":"已在变更窗口执行"}`)
	if approved.Code != http.StatusOK {
		t.Fatalf("approve status = %d, want 200; body = %s", approved.Code, approved.Body.String())
	}
	if repo.operations["op-agent"].Status != "approved" {
		t.Fatalf("operation status = %q, want approved", repo.operations["op-agent"].Status)
	}

	missingReason := performRequest(router, http.MethodPost, "/api/v1/operations/op-reject/reject", token, `{}`)
	if missingReason.Code != http.StatusBadRequest {
		t.Fatalf("missing rejection reason status = %d, want 400", missingReason.Code)
	}

	rejected := performRequest(router, http.MethodPost, "/api/v1/operations/op-reject/reject", token, `{"reason":"目标版本尚未验证"}`)
	if rejected.Code != http.StatusOK {
		t.Fatalf("reject status = %d, want 200; body = %s", rejected.Code, rejected.Body.String())
	}
	if repo.operations["op-reject"].Status != "rejected" {
		t.Fatalf("operation status = %q, want rejected", repo.operations["op-reject"].Status)
	}
}

func TestMeAndLogout(t *testing.T) {
	router, _, _, _, _ := newTestServer(t, time.Hour)
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")

	me := performRequest(router, http.MethodGet, "/api/v1/auth/me", token, "")
	if me.Code != http.StatusOK {
		t.Fatalf("me status = %d, body = %s", me.Code, me.Body.String())
	}
	var meBody struct {
		ID          string    `json:"id"`
		Email       string    `json:"email"`
		DisplayName string    `json:"display_name"`
		Role        auth.Role `json:"role"`
		CreatedAt   time.Time `json:"created_at"`
	}
	if err := json.Unmarshal(me.Body.Bytes(), &meBody); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if meBody.ID != "viewer-1" || meBody.Role != auth.RoleViewer || meBody.Email == "" {
		t.Fatalf("me body = %s", me.Body.String())
	}

	logout := performRequest(router, http.MethodPost, "/api/v1/auth/logout", token, "")
	if logout.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", logout.Code)
	}
}

func TestAlertmanagerWebhookCreatesIncidentAndSignal(t *testing.T) {
	router, _, _, _, _ := newTestServer(t, time.Hour)

	payload := `{
		"version": "4",
		"status": "firing",
		"receiver": "platform-webhook",
		"groupKey": "{}:{alertname=\"KubePodCrashLooping\"}",
		"alerts": [{
			"status": "firing",
			"labels": {
				"alertname": "KubePodCrashLooping",
				"severity": "critical",
				"namespace": "business",
				"workload": "checkout-api",
				"node": "k8s-worker1",
				"pod": "checkout-api-7d8c9f6d8-6bx2k"
			},
			"annotations": {
				"summary": "checkout-api 持续 CrashLoopBackOff",
				"description": "Pod 在 10 分钟内重启 12 次"
			},
			"startsAt": "2026-12-09T02:00:00Z",
			"endsAt": "0001-01-01T00:00:00Z",
			"fingerprint": "fp-crashloop"
		}]
	}`
	webhook := performRequest(router, http.MethodPost, "/api/v1/webhooks/alertmanager", "", payload)
	if webhook.Code != http.StatusOK {
		t.Fatalf("webhook status = %d, body = %s", webhook.Code, webhook.Body.String())
	}
	var webhookBody struct {
		Alerts    int      `json:"alerts"`
		Incidents []string `json:"incidents"`
	}
	if err := json.Unmarshal(webhook.Body.Bytes(), &webhookBody); err != nil {
		t.Fatalf("decode webhook response: %v", err)
	}
	if webhookBody.Alerts != 1 || len(webhookBody.Incidents) != 1 {
		t.Fatalf("unexpected webhook response: %+v", webhookBody)
	}
	incidentID := webhookBody.Incidents[0]

	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	list := performRequest(router, http.MethodGet, "/api/v1/incidents?status=open&severity=critical&namespace=business", token, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list incidents status = %d, body = %s", list.Code, list.Body.String())
	}
	var page struct {
		Items  []store.Incident     `json:"items"`
		Total  int                  `json:"total"`
		Counts store.IncidentCounts `json:"counts"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode incident page: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("incident page = %+v", page)
	}
	if page.Items[0].ID != incidentID || page.Items[0].Title != "checkout-api 持续 CrashLoopBackOff" {
		t.Fatalf("unexpected incident: %+v", page.Items[0])
	}
	if page.Items[0].SignalCount != 1 || page.Items[0].Namespace != "business" {
		t.Fatalf("unexpected incident counts/scope: %+v", page.Items[0])
	}
	if page.Counts.Critical != 1 || page.Counts.Open != 1 {
		t.Fatalf("unexpected counts: %+v", page.Counts)
	}

	detailResponse := performRequest(router, http.MethodGet, "/api/v1/incidents/"+incidentID, token, "")
	if detailResponse.Code != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", detailResponse.Code, detailResponse.Body.String())
	}
	var detail store.IncidentDetail
	if err := json.Unmarshal(detailResponse.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode incident detail: %v", err)
	}
	if len(detail.Signals) != 1 {
		t.Fatalf("detail signals = %d, want 1", len(detail.Signals))
	}
	if detail.Signals[0].Kind != "alert" || detail.Signals[0].Fingerprint != "fp-crashloop" {
		t.Fatalf("unexpected signal: %+v", detail.Signals[0])
	}
	if detail.Signals[0].Labels["severity"] != "critical" {
		t.Fatalf("signal labels = %+v", detail.Signals[0].Labels)
	}
	if len(detail.Timeline) == 0 {
		t.Fatal("expected non-empty timeline")
	}
	if detail.Operations == nil || detail.Diagnoses == nil {
		t.Fatal("detail arrays must be empty arrays, not null")
	}

	filteredOut := performRequest(router, http.MethodGet, "/api/v1/incidents?namespace=other", token, "")
	if filteredOut.Code != http.StatusOK {
		t.Fatalf("filtered list status = %d", filteredOut.Code)
	}
	var emptyPage struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(filteredOut.Body.Bytes(), &emptyPage); err != nil {
		t.Fatalf("decode filtered page: %v", err)
	}
	if emptyPage.Total != 0 {
		t.Fatalf("namespace filter total = %d, want 0", emptyPage.Total)
	}
}

func TestAlertmanagerConvergenceScenarios(t *testing.T) {
	start := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	harness := newTestHarness(t, time.Hour, start)

	alertA := alertFixture{
		Name:        "KubePodCrashLooping",
		Fingerprint: "fp-convergence-a",
		Severity:    "warning",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-1",
		Summary:     "checkout-api 持续重启",
		StartsAt:    start,
	}

	first := postAlertFixture(t, harness.router, alertA)
	if len(first.Incidents) != 1 {
		t.Fatalf("first webhook incidents = %+v", first)
	}
	incidentID := first.Incidents[0]

	harness.clock.Advance(30 * time.Second)
	repeated := postAlertFixture(t, harness.router, alertA)
	if len(repeated.Incidents) != 1 || repeated.Incidents[0] != incidentID {
		t.Fatalf("repeated webhook incidents = %+v, want %s", repeated, incidentID)
	}
	detail := fetchIncidentDetail(t, harness.router, incidentID)
	if len(detail.Signals) != 1 {
		t.Fatalf("deduplicated signals = %d, want 1", len(detail.Signals))
	}
	if detail.Signals[0].Count != 2 {
		t.Fatalf("deduplicated count = %d, want 2", detail.Signals[0].Count)
	}
	if !detail.Signals[0].LastSeen.Equal(start.Add(30 * time.Second)) {
		t.Fatalf("deduplicated last_seen = %s, want %s", detail.Signals[0].LastSeen, start.Add(30*time.Second))
	}

	harness.clock.Advance(20 * time.Second)
	related := postAlertFixture(t, harness.router, alertFixture{
		Name:        "KubePodNotReady",
		Fingerprint: "fp-convergence-b",
		Severity:    "critical",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-2",
		Summary:     "checkout-api 未就绪",
		StartsAt:    start.Add(50 * time.Second),
	})
	if len(related.Incidents) != 1 || related.Incidents[0] != incidentID {
		t.Fatalf("related webhook incidents = %+v, want %s", related, incidentID)
	}
	detail = fetchIncidentDetail(t, harness.router, incidentID)
	if len(detail.Signals) != 2 {
		t.Fatalf("grouped signals = %d, want 2", len(detail.Signals))
	}
	if detail.Incident.Severity != "critical" {
		t.Fatalf("derived incident severity = %q, want critical", detail.Incident.Severity)
	}
	if detail.Incident.GroupKey != "business/checkout-api" {
		t.Fatalf("group key = %q", detail.Incident.GroupKey)
	}

	harness.redis.FlushAll()
	afterRedisFlush := fetchIncidentDetail(t, harness.router, incidentID)
	if len(afterRedisFlush.Signals) != 2 || afterRedisFlush.Incident.Severity != "critical" {
		t.Fatalf("incident changed after redis flush: %+v", afterRedisFlush)
	}
	fallbackHit := postAlertFixture(t, harness.router, alertA)
	if len(fallbackHit.Incidents) != 1 || fallbackHit.Incidents[0] != incidentID {
		t.Fatalf("post-flush duplicate incidents = %+v, want %s", fallbackHit, incidentID)
	}
	detail = fetchIncidentDetail(t, harness.router, incidentID)
	for _, signal := range detail.Signals {
		if signal.Fingerprint == alertA.Fingerprint && signal.Count != 3 {
			t.Fatalf("post-flush duplicate count = %d, want 3", signal.Count)
		}
	}

	harness.clock.Advance(10*time.Minute + time.Second)
	recurrence := postAlertFixture(t, harness.router, alertFixture{
		Name:        "KubePodCrashLooping",
		Fingerprint: "fp-convergence-c",
		Severity:    "warning",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-3",
		Summary:     "checkout-api 再次重启",
		StartsAt:    start.Add(10*time.Minute + 51*time.Second),
	})
	if len(recurrence.Incidents) != 1 {
		t.Fatalf("recurrence webhook incidents = %+v", recurrence)
	}
	newIncidentID := recurrence.Incidents[0]
	if newIncidentID == incidentID {
		t.Fatalf("recurrence reused sealed incident %s", incidentID)
	}
	newDetail := fetchIncidentDetail(t, harness.router, newIncidentID)
	if len(newDetail.Incident.LinksToPrevious) != 1 || newDetail.Incident.LinksToPrevious[0] != incidentID {
		t.Fatalf("recurrence links = %+v, want [%s]", newDetail.Incident.LinksToPrevious, incidentID)
	}
	sealedDetail := fetchIncidentDetail(t, harness.router, incidentID)
	if sealedDetail.Incident.SealedAt == nil {
		t.Fatal("previous incident was not sealed")
	}
}

func TestConvergenceMatchesDimensionsAcrossMemberSignals(t *testing.T) {
	start := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	harness := newTestHarness(t, time.Hour, start)

	first := postAlertFixture(t, harness.router, alertFixture{
		Name:        "NamespaceOnlyAlert",
		Fingerprint: "fp-dimension-a",
		Severity:    "warning",
		Namespace:   "dimension-test",
		Node:        "worker-a",
		Summary:     "namespace scoped alert",
		StartsAt:    start,
	})
	incidentID := first.Incidents[0]

	harness.clock.Advance(5 * time.Second)
	second := postAlertFixture(t, harness.router, alertFixture{
		Name:        "WorkloadAlert",
		Fingerprint: "fp-dimension-b",
		Severity:    "critical",
		Namespace:   "dimension-test",
		Workload:    "dimension-api",
		Node:        "worker-b",
		Summary:     "workload dimension introduced by a member signal",
		StartsAt:    start.Add(5 * time.Second),
	})
	if second.Incidents[0] != incidentID {
		t.Fatalf("second signal incident = %s, want %s", second.Incidents[0], incidentID)
	}

	harness.clock.Advance(5 * time.Second)
	third := postAlertFixture(t, harness.router, alertFixture{
		Name:        "WorkloadOnlyAlert",
		Fingerprint: "fp-dimension-c",
		Severity:    "warning",
		Workload:    "dimension-api",
		Node:        "worker-c",
		Summary:     "workload-only alert for the same group",
		StartsAt:    start.Add(10 * time.Second),
	})
	if len(third.Incidents) != 1 || third.Incidents[0] != incidentID {
		t.Fatalf("third signal incidents = %+v, want %s", third, incidentID)
	}
	detail := fetchIncidentDetail(t, harness.router, incidentID)
	if len(detail.Signals) != 3 || detail.Incident.Severity != "critical" {
		t.Fatalf("dimension grouping detail = %+v", detail)
	}

	harness.clock.Advance(10*time.Minute + time.Second)
	recurrence := postAlertFixture(t, harness.router, alertFixture{
		Name:        "WorkloadOnlyAlert",
		Fingerprint: "fp-dimension-d",
		Severity:    "warning",
		Workload:    "dimension-api",
		Summary:     "workload-only recurrence",
		StartsAt:    start.Add(10*time.Minute + 11*time.Second),
	})
	newID := recurrence.Incidents[0]
	if newID == incidentID {
		t.Fatal("recurrence reused the previous incident")
	}
	recurrenceDetail := fetchIncidentDetail(t, harness.router, newID)
	if len(recurrenceDetail.Incident.LinksToPrevious) != 1 || recurrenceDetail.Incident.LinksToPrevious[0] != incidentID {
		t.Fatalf("recurrence links = %+v, want [%s]", recurrenceDetail.Incident.LinksToPrevious, incidentID)
	}
}

func TestKubernetesWarningEventGroupsWithAlertAndSyncsCount(t *testing.T) {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	harness := newTestHarness(t, time.Hour, start)

	alert := postAlertFixture(t, harness.router, alertFixture{
		Name:        "KubePodCrashLooping",
		Fingerprint: "fp-event-alert",
		Severity:    "warning",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-1",
		Summary:     "checkout-api 持续重启",
		StartsAt:    start,
	})
	incidentID := alert.Incidents[0]

	event := store.AlertInput{
		Fingerprint: "event:BackOff:business/checkout-api-1",
		Kind:        "event",
		Source:      "kubernetes",
		Count:       2,
		Name:        "BackOff",
		Message:     "Back-off restarting failed container",
		Summary:     "Back-off restarting failed container",
		Severity:    "warning",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-1",
		StartsAt:    start.Add(time.Second),
		LastSeen:    start.Add(2 * time.Second),
		Labels:      map[string]string{"event_reason": "BackOff"},
		Annotations: map[string]string{},
	}
	result, err := harness.converger.IngestEvent(context.Background(), event)
	if err != nil {
		t.Fatalf("ingest event: %v", err)
	}
	if result.Incident == nil || result.Incident.ID != incidentID {
		t.Fatalf("event incident = %+v, want %s", result.Incident, incidentID)
	}
	if result.Signal.Kind != "event" || result.Signal.Count != 2 {
		t.Fatalf("event signal = %+v", result.Signal)
	}

	harness.clock.Advance(10 * time.Second)
	event.Count = 4
	event.LastSeen = harness.clock.Now()
	result, err = harness.converger.IngestEvent(context.Background(), event)
	if err != nil {
		t.Fatalf("update event: %v", err)
	}
	if result.Signal.Count != 4 {
		t.Fatalf("event count = %d, want 4", result.Signal.Count)
	}

	detail := fetchIncidentDetail(t, harness.router, incidentID)
	if len(detail.Signals) != 2 {
		t.Fatalf("incident signals = %d, want alert + event", len(detail.Signals))
	}
	foundEvent := false
	for _, signal := range detail.Signals {
		if signal.Kind == "event" {
			foundEvent = true
			if signal.Count != 4 || signal.Source != "kubernetes" {
				t.Fatalf("unexpected event signal: %+v", signal)
			}
		}
	}
	if !foundEvent {
		t.Fatal("event signal not found in incident detail")
	}
}

func TestIncidentCloseLifecycle(t *testing.T) {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	harness := newTestHarness(t, time.Hour, start)
	router := harness.router
	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	admin := loginToken(t, router, "admin@example.invalid", "correct-password")
	alert := alertFixture{
		Name:        "KubePodCrashLooping",
		Fingerprint: "fp-close-auto",
		Severity:    "critical",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-close",
		Summary:     "checkout-api 自动关闭验证",
		StartsAt:    start,
	}
	created := postAlertFixture(t, router, alert)
	autoID := created.Incidents[0]

	harness.clock.Advance(time.Minute)
	resolved := postAlertFixture(t, router, alertFixture{
		Name:        alert.Name,
		Status:      "resolved",
		Fingerprint: alert.Fingerprint,
		Severity:    alert.Severity,
		Namespace:   alert.Namespace,
		Workload:    alert.Workload,
		Pod:         alert.Pod,
		Summary:     alert.Summary,
		StartsAt:    alert.StartsAt,
		EndsAt:      start.Add(time.Minute),
	})
	if resolved.Resolved != 1 {
		t.Fatalf("resolved response = %+v", resolved)
	}
	harness.clock.Advance(10*time.Minute + time.Second)
	closedIDs, err := harness.converger.CloseResolved(context.Background())
	if err != nil {
		t.Fatalf("close resolved: %v", err)
	}
	if len(closedIDs) != 1 || closedIDs[0] != autoID {
		t.Fatalf("closed IDs = %+v, want %s", closedIDs, autoID)
	}
	autoDetail := fetchIncidentDetail(t, router, autoID)
	if autoDetail.Incident.Status != "closed" || autoDetail.Incident.CloseMethod != "automatic" {
		t.Fatalf("automatic close detail = %+v", autoDetail.Incident)
	}

	manualAlert := alert
	manualAlert.Fingerprint = "fp-close-manual"
	manualAlert.Summary = "checkout-api 手动关闭验证"
	manualCreated := postAlertFixture(t, router, manualAlert)
	manualID := manualCreated.Incidents[0]
	forbidden := performRequest(router, http.MethodPost, "/api/v1/incidents/"+manualID+"/close", viewer, `{"conclusion":"viewer 不能关闭"}`)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("viewer close status = %d", forbidden.Code)
	}
	empty := performRequest(router, http.MethodPost, "/api/v1/incidents/"+manualID+"/close", admin, `{"conclusion":" "}`)
	if empty.Code != http.StatusBadRequest {
		t.Fatalf("empty conclusion status = %d", empty.Code)
	}
	closed := performRequest(router, http.MethodPost, "/api/v1/incidents/"+manualID+"/close", admin, `{"conclusion":"人工确认配置已修复"}`)
	if closed.Code != http.StatusOK {
		t.Fatalf("manual close status = %d, body = %s", closed.Code, closed.Body.String())
	}
	var manualIncident store.Incident
	if err := json.Unmarshal(closed.Body.Bytes(), &manualIncident); err != nil {
		t.Fatalf("decode manual close: %v", err)
	}
	if manualIncident.CloseMethod != "manual" || manualIncident.Resolution != "人工确认配置已修复" {
		t.Fatalf("manual incident = %+v", manualIncident)
	}

	harness.clock.Advance(30 * time.Second)
	recurrence := postAlertFixture(t, router, alertFixture{
		Name:        manualAlert.Name,
		Fingerprint: "fp-close-recurrence",
		Severity:    manualAlert.Severity,
		Namespace:   manualAlert.Namespace,
		Workload:    manualAlert.Workload,
		Pod:         "checkout-api-recurrence",
		Summary:     manualAlert.Summary,
		StartsAt:    start.Add(11 * time.Minute),
	})
	if len(recurrence.Incidents) != 1 || recurrence.Incidents[0] == manualID {
		t.Fatalf("closed recurrence = %+v, previous %s", recurrence, manualID)
	}
	recurrenceDetail := fetchIncidentDetail(t, router, recurrence.Incidents[0])
	if len(recurrenceDetail.Incident.LinksToPrevious) != 1 || recurrenceDetail.Incident.LinksToPrevious[0] != manualID {
		t.Fatalf("recurrence links = %+v, want %s", recurrenceDetail.Incident.LinksToPrevious, manualID)
	}
}

func TestInternalSessionTokenEndpoint(t *testing.T) {
	router, _, _, internalToken, sessionSigner := newTestServer(t, time.Hour)
	payload := `{"conversation_id":"conv-1","user_id":"viewer-1","mode":"diagnose"}`

	missing := performRequest(router, http.MethodPost, "/api/v1/internal/session-tokens", "", payload)
	if missing.Code != http.StatusUnauthorized {
		t.Fatalf("missing internal token status = %d, want 401", missing.Code)
	}
	wrong := performRequest(router, http.MethodPost, "/api/v1/internal/session-tokens", "wrong-token", payload)
	if wrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong internal token status = %d, want 401", wrong.Code)
	}
	invalidMode := performRequest(router, http.MethodPost, "/api/v1/internal/session-tokens", internalToken, `{"conversation_id":"conv-1","user_id":"viewer-1","mode":"write"}`)
	if invalidMode.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode status = %d, want 400", invalidMode.Code)
	}

	response := performRequest(router, http.MethodPost, "/api/v1/internal/session-tokens", internalToken, payload)
	if response.Code != http.StatusOK {
		t.Fatalf("issue session token status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		Token string `json:"token"`
		Mode  string `json:"mode"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode session token response: %v", err)
	}
	identity, err := sessionSigner.Verify(body.Token)
	if err != nil {
		t.Fatalf("verify issued session token: %v", err)
	}
	if identity.ConversationID != "conv-1" || identity.UserID != "viewer-1" || string(identity.Mode) != "diagnose" {
		t.Fatalf("unexpected session identity: %+v", identity)
	}
	if body.Mode != "diagnose" {
		t.Fatalf("response mode = %q", body.Mode)
	}
}

type alertFixture struct {
	Name        string
	Status      string
	Fingerprint string
	Severity    string
	Namespace   string
	Workload    string
	Node        string
	Pod         string
	Summary     string
	StartsAt    time.Time
	EndsAt      time.Time
}

type webhookResponse struct {
	Alerts    int      `json:"alerts"`
	Incidents []string `json:"incidents"`
	Resolved  int      `json:"resolved"`
}

func postAlertFixture(t *testing.T, router http.Handler, alert alertFixture) webhookResponse {
	t.Helper()
	status := alert.Status
	if status == "" {
		status = "firing"
	}
	endsAt := alert.EndsAt
	if endsAt.IsZero() {
		endsAt = time.Time{}
	}
	payload := map[string]any{
		"version":  "4",
		"status":   "firing",
		"receiver": "platform-webhook",
		"groupKey": alert.Name,
		"alerts": []map[string]any{{
			"status": status,
			"labels": map[string]string{
				"alertname": alert.Name,
				"severity":  alert.Severity,
				"namespace": alert.Namespace,
				"workload":  alert.Workload,
				"node":      alert.Node,
				"pod":       alert.Pod,
			},
			"annotations": map[string]string{
				"summary":     alert.Summary,
				"description": alert.Summary,
			},
			"startsAt":    alert.StartsAt.Format(time.RFC3339),
			"endsAt":      endsAt.Format(time.RFC3339),
			"fingerprint": alert.Fingerprint,
		}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal alert payload: %v", err)
	}
	response := performRequest(router, http.MethodPost, "/api/v1/webhooks/alertmanager", "", string(body))
	if response.Code != http.StatusOK {
		t.Fatalf("webhook status = %d, body = %s", response.Code, response.Body.String())
	}
	var decoded webhookResponse
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode webhook response: %v", err)
	}
	return decoded
}

func TestIncidentDetailReturnsRuleDiagnosis(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	now := time.Now().UTC()
	incident := store.Incident{
		ID:              "inc-rules",
		Title:           "checkout-api 持续 CrashLoopBackOff",
		Status:          "diagnosed",
		Severity:        "warning",
		GroupKey:        "business/checkout-api/KubePodCrashLooping",
		Namespace:       "business",
		Workload:        "checkout-api",
		OpenedAt:        now.Add(-time.Minute),
		LastSignalAt:    now,
		RootCauseTags:   []string{},
		LinksToPrevious: []string{},
	}
	harness.repo.incidents = append(harness.repo.incidents, incident)
	harness.repo.signals[incident.ID] = []store.Signal{{
		ID:          "sig-rules",
		IncidentID:  incident.ID,
		Kind:        "alert",
		Source:      "alertmanager",
		Fingerprint: "fp-rules",
		Name:        "KubePodCrashLooping",
		Message:     "Pod 在 10 分钟内重启 12 次",
		Severity:    "warning",
		Status:      "active",
		Count:       1,
		Labels:      map[string]string{"alertname": "KubePodCrashLooping"},
		FirstSeen:   now.Add(-time.Minute),
		LastSeen:    now,
		CreatedAt:   now.Add(-time.Minute),
	}}
	harness.repo.diagnoses[incident.ID] = []store.Diagnosis{{
		ID:         "diag-rules-1",
		IncidentID: incident.ID,
		Source:     "rules",
		Summary:    "应用容器持续崩溃重启",
		RootCauses: []store.RootCauseCandidate{{
			Cause:      "Pod 容器反复退出，触发 CrashLoopBackOff",
			Confidence: 0.82,
			Evidence: []store.RootCauseEvidence{{
				Kind:    "signal",
				Summary: "告警 KubePodCrashLooping",
				Ref:     "sig-rules",
			}},
		}},
		Steps: []store.DiagnosisStep{{
			Order:  1,
			Title:  "查看容器退出码与最后日志",
			Status: "skipped",
		}},
		Remediation: []store.Remediation{{
			Title:            "回滚最近一次工作负载变更",
			Description:      "回滚到上一个稳定 revision",
			RequiresApproval: false,
			Status:           "proposed",
		}},
		KBRefs:    []string{"SOP-CrashLoop"},
		CreatedAt: now,
	}}

	detail := fetchIncidentDetail(t, harness.router, incident.ID)
	if detail.Incident.Status != "diagnosed" {
		t.Fatalf("incident status = %q, want diagnosed", detail.Incident.Status)
	}
	if detail.Incident.DiagnosisCount != 1 {
		t.Fatalf("diagnosis_count = %d, want 1", detail.Incident.DiagnosisCount)
	}
	if len(detail.Diagnoses) != 1 {
		t.Fatalf("diagnoses = %d, want 1", len(detail.Diagnoses))
	}
	diagnosis := detail.Diagnoses[0]
	if diagnosis.Source != "rules" || len(diagnosis.RootCauses) != 1 {
		t.Fatalf("unexpected diagnosis: %+v", diagnosis)
	}
	if diagnosis.RootCauses[0].Confidence != 0.82 {
		t.Fatalf("confidence = %v, want 0.82", diagnosis.RootCauses[0].Confidence)
	}
	if len(diagnosis.Steps) != 1 || diagnosis.Steps[0].Status != "skipped" {
		t.Fatalf("unexpected steps: %+v", diagnosis.Steps)
	}
	if len(diagnosis.KBRefs) != 1 || diagnosis.KBRefs[0] != "SOP-CrashLoop" {
		t.Fatalf("unexpected kb_refs: %+v", diagnosis.KBRefs)
	}
}

func TestRuleDiagnosisFlowsFromWebhookToIncidentDetail(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	ruleService := rules.NewService(harness.repo, harness.repo, harness.repo)
	if _, err := ruleService.Seed(context.Background(), fstest.MapFS{
		"crashloop.yaml": {Data: []byte(`id: app-crashloop
name: 应用 CrashLoop
match:
  alertname: KubePodCrashLooping
cause: Pod 容器反复退出，触发 CrashLoopBackOff
confidence: 0.82
summary: 应用容器持续崩溃重启
steps:
  - title: 查看容器退出码与最后日志
    detail: 关注 exit code 1/137
remediation:
  - title: 回滚最近一次工作负载变更
    description: 回滚到上一个稳定 revision
kb_refs:
  - SOP-CrashLoop
`)},
	}); err != nil {
		t.Fatalf("seed rule: %v", err)
	}

	redisClient := redis.NewClient(&redis.Options{Addr: harness.redis.Addr()})
	t.Cleanup(func() { _ = redisClient.Close() })
	converger := convergence.NewService(
		harness.repo,
		convergence.NewRedisWindowStore(redisClient),
		convergence.DefaultConfig(),
		convergence.WithClock(harness.clock.Now),
		convergence.WithDiagnoser(ruleService),
	)
	router := NewServer(harness.repo, harness.signer, Options{
		Version:       "test",
		InternalToken: harness.internalToken,
		SessionSigner: harness.sessionSigner,
		Converger:     converger,
	})

	response := postAlertFixture(t, router, alertFixture{
		Name:        "KubePodCrashLooping",
		Fingerprint: "fp-rule-diagnosis-flow",
		Severity:    "warning",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-1",
		Summary:     "checkout-api 持续 CrashLoopBackOff",
		StartsAt:    harness.clock.Now(),
	})
	if len(response.Incidents) != 1 {
		t.Fatalf("incidents = %v, want 1", response.Incidents)
	}

	detail := fetchIncidentDetail(t, router, response.Incidents[0])
	if detail.Incident.Status != "diagnosed" {
		t.Fatalf("incident status = %q, want diagnosed", detail.Incident.Status)
	}
	if len(detail.Diagnoses) != 1 || detail.Diagnoses[0].Source != "rules" {
		t.Fatalf("unexpected diagnoses: %+v", detail.Diagnoses)
	}
	diagnosis := detail.Diagnoses[0]
	if len(diagnosis.RootCauses) != 1 ||
		diagnosis.RootCauses[0].Confidence != 0.82 {
		t.Fatalf("unexpected root causes: %+v", diagnosis.RootCauses)
	}
	if len(diagnosis.Steps) != 1 || len(diagnosis.Remediation) != 1 ||
		len(diagnosis.KBRefs) != 1 || diagnosis.KBRefs[0] != "SOP-CrashLoop" {
		t.Fatalf("unexpected diagnosis payload: %+v", diagnosis)
	}
	if detail.Incident.DiagnosisCount != 1 {
		t.Fatalf("diagnosis_count = %d, want 1", detail.Incident.DiagnosisCount)
	}
}

func fetchIncidentDetail(t *testing.T, router http.Handler, incidentID string) store.IncidentDetail {
	t.Helper()
	token := loginToken(t, router.(*gin.Engine), "viewer@example.invalid", "viewer-password")
	response := performRequest(router, http.MethodGet, "/api/v1/incidents/"+incidentID, token, "")
	if response.Code != http.StatusOK {
		t.Fatalf("incident detail status = %d, body = %s", response.Code, response.Body.String())
	}
	var detail store.IncidentDetail
	if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode incident detail: %v", err)
	}
	return detail
}

func TestIncidentObservabilityScopedProxy(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	openedAt := time.Now().UTC().Add(-time.Minute)
	incident, _, err := harness.repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-observability",
		Name:        "KubePodCrashLooping",
		Severity:    "critical",
		Namespace:   "business",
		Workload:    "checkout-api",
		Pod:         "checkout-api-1",
		TargetID:    "tgt-business",
		LastSeen:    openedAt,
	}, "business/checkout-api", nil, openedAt)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	harness.observability.logs = obs.LogsResult{
		Query:     `{namespace="business",app="checkout-api",pod=~"checkout-api-1"}`,
		From:      openedAt.Add(-30 * time.Minute),
		To:        openedAt.Add(30 * time.Minute),
		Limit:     2,
		Truncated: true,
		Entries: []obs.LogEntry{
			{Timestamp: openedAt, Pod: incident.ID, Namespace: "business", Line: "crash"},
		},
		Message: "结果已达日志上限（500 条），已截断。",
	}
	harness.observability.metrics = obs.MetricsResult{
		From: openedAt.Add(-30 * time.Minute),
		To:   openedAt.Add(30 * time.Minute),
		Step: "1m",
		Series: []obs.MetricSeries{{
			Key: "restarts", Label: "重启次数", Unit: "count", Points: []obs.MetricPoint{{Timestamp: openedAt, Value: 1}},
		}},
	}

	logsResponse := performRequest(
		harness.router,
		http.MethodGet,
		"/api/v1/incidents/"+incident.ID+"/logs?limit=2&container=app",
		token,
		"",
	)
	if logsResponse.Code != http.StatusOK {
		t.Fatalf("logs status = %d, body = %s", logsResponse.Code, logsResponse.Body.String())
	}
	var logs obs.LogsResult
	if err := json.Unmarshal(logsResponse.Body.Bytes(), &logs); err != nil {
		t.Fatalf("decode logs: %v", err)
	}
	if !logs.Truncated || len(logs.Entries) != 1 || !strings.Contains(logs.Message, "500") {
		t.Fatalf("unexpected logs: %+v", logs)
	}
	if len(harness.observability.logRequests) != 1 || harness.observability.logRequests[0].Limit != 2 {
		t.Fatalf("unexpected logs request: %+v", harness.observability.logRequests)
	}

	metricsResponse := performRequest(
		harness.router,
		http.MethodGet,
		"/api/v1/incidents/"+incident.ID+"/metrics?step=1m&metric=restarts",
		token,
		"",
	)
	if metricsResponse.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, body = %s", metricsResponse.Code, metricsResponse.Body.String())
	}
	var metrics obs.MetricsResult
	if err := json.Unmarshal(metricsResponse.Body.Bytes(), &metrics); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}
	if len(metrics.Series) != 1 || metrics.Series[0].Key != "restarts" {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}
	if len(harness.observability.metricRequests) != 1 || harness.observability.metricRequests[0].Metrics[0] != "restarts" {
		t.Fatalf("unexpected metrics request: %+v", harness.observability.metricRequests)
	}

	harness.observability.err = obs.InvalidQuery("非法 LogQL")
	invalid := performRequest(harness.router, http.MethodGet, "/api/v1/incidents/"+incident.ID+"/logs", token, "")
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid logs status = %d, body = %s", invalid.Code, invalid.Body.String())
	}
	var errorResponse struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(invalid.Body.Bytes(), &errorResponse); err != nil {
		t.Fatalf("decode invalid logs: %v", err)
	}
	if errorResponse.Error.Message != "非法 LogQL" {
		t.Fatalf("unexpected structured API error: %+v", errorResponse)
	}

	harness.observability.err = obs.Unavailable("Loki 暂不可达")
	unavailable := performRequest(harness.router, http.MethodGet, "/api/v1/incidents/"+incident.ID+"/logs", token, "")
	if unavailable.Code != http.StatusBadGateway {
		t.Fatalf("unavailable logs status = %d, want 502", unavailable.Code)
	}
}

func newTestServer(t *testing.T, tokenTTL time.Duration) (*gin.Engine, *fakeRepository, *auth.Signer, string, *auth.SessionSigner) {
	t.Helper()
	harness := newTestHarness(t, tokenTTL, time.Now().UTC())
	return harness.router, harness.repo, harness.signer, harness.internalToken, harness.sessionSigner
}

type testClock struct {
	now time.Time
}

func (c *testClock) Now() time.Time {
	return c.now
}

func (c *testClock) Advance(delta time.Duration) {
	c.now = c.now.Add(delta)
}

type testHarness struct {
	router        *gin.Engine
	repo          *fakeRepository
	signer        *auth.Signer
	internalToken string
	sessionSigner *auth.SessionSigner
	converger     *convergence.Service
	targetRepo    *fakeTargetRepository
	agentClient   *fakeAgentClient
	observability *fakeIncidentObservability
	redis         *miniredis.Miniredis
	clock         *testClock
}

func newTestHarness(t *testing.T, tokenTTL time.Duration, initialTime time.Time) *testHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)

	repo := &fakeRepository{
		usersByEmail:    map[string]store.User{},
		usersByID:       map[string]store.User{},
		operations:      map[string]store.Operation{},
		incidents:       []store.Incident{},
		signals:         map[string][]store.Signal{},
		diagnoses:       map[string][]store.Diagnosis{},
		settings:        store.AutoExecution{Whitelist: []store.WhitelistRule{}},
		conversations:   map[string]store.Conversation{},
		runs:            map[string]store.AgentRun{},
		eventSeq:        map[string]int64{},
		runEvents:       map[string][]store.StoredRunEvent{},
		operationEvents: make(chan string, 16),
	}
	addUser(t, repo, "admin-1", "admin@example.invalid", "平台管理员", auth.RoleAdmin, "correct-password")
	addUser(t, repo, "approver-1", "approver@example.invalid", "审批者", auth.RoleApprover, "approver-password")
	addUser(t, repo, "viewer-1", "viewer@example.invalid", "只读用户", auth.RoleViewer, "viewer-password")

	repo.operations["op-self"] = store.Operation{
		ID:        "op-self",
		Tool:      "restart_workload",
		Initiator: "user:approver-1",
		Status:    "pending_approval",
	}
	repo.operations["op-agent"] = store.Operation{
		ID:        "op-agent",
		Tool:      "rollback_workload",
		Initiator: "agent:conversation-1",
		Status:    "pending_approval",
	}
	repo.runs["run-agent"] = store.AgentRun{
		ID: "run-agent", ConversationID: "conversation-1", Status: "completed",
	}
	repo.messages = append(repo.messages, store.Message{
		ID: "msg-tool-agent", ConversationID: "conversation-1", RunID: "run-agent", Role: "tool",
		ToolCall: &store.ToolCall{ID: "tc-agent", Tool: "rollback_workload", OperationID: "op-agent", Status: "waiting_approval"},
	})
	repo.operations["op-reject"] = store.Operation{
		ID:        "op-reject",
		Tool:      "scale_workload",
		Initiator: "agent:conversation-2",
		Status:    "pending_approval",
	}

	signer, err := auth.NewSigner(strings.Repeat("s", 32), "k8s-platform-test", tokenTTL)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	internalToken := "internal-test-token"
	redisServer, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	t.Cleanup(func() {
		_ = redisClient.Close()
		redisServer.Close()
	})
	clock := &testClock{now: initialTime.UTC()}
	converger := convergence.NewService(
		repo,
		convergence.NewRedisWindowStore(redisClient),
		convergence.DefaultConfig(),
		convergence.WithClock(clock.Now),
	)
	kubeClient := fake.NewSimpleClientset()
	kubeClient.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.33.0"}
	targetRepo := newFakeTargetRepository()
	targetService := targets.NewService(targetRepo, fixedTargetProvider{client: kubeClient}, nil)
	agentClient := &fakeAgentClient{}
	observability := &fakeIncidentObservability{}
	router := NewServer(repo, signer, Options{
		Version:       "test",
		CORSOrigins:   []string{"http://localhost:5173"},
		InternalToken: internalToken,
		SessionSigner: sessionSigner,
		AgentClient:   agentClient,
		Converger:     converger,
		Targets:       targetService,
		Observability: observability,
		OperationEvents: func() <-chan string {
			return repo.OperationEvents()
		},
		OperationToolCards: func(ctx context.Context, operationID string) ([]store.Message, error) {
			return repo.ListOperationToolCards(ctx, operationID)
		},
	})
	return &testHarness{
		router:        router,
		repo:          repo,
		signer:        signer,
		internalToken: internalToken,
		sessionSigner: sessionSigner,
		converger:     converger,
		targetRepo:    targetRepo,
		agentClient:   agentClient,
		observability: observability,
		redis:         redisServer,
		clock:         clock,
	}
}

func addUser(t *testing.T, repo *fakeRepository, id, email, name string, role auth.Role, password string) {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user := store.User{ID: id, Email: email, DisplayName: name, Role: role, PasswordHash: hash}
	repo.usersByEmail[email] = user
	repo.usersByID[id] = user
}

func loginToken(t *testing.T, router *gin.Engine, email, password string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		t.Fatalf("marshal login: %v", err)
	}
	response := performRequest(router, http.MethodPost, "/api/v1/auth/login", "", string(body))
	if response.Code != http.StatusOK {
		t.Fatalf("login %s status = %d, body = %s", email, response.Code, response.Body.String())
	}
	return tokenFromResponse(t, response)
}

func tokenFromResponse(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	return body.Token
}

func performRequest(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body == "" {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader([]byte(body))
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

type fakeIncidentObservability struct {
	logRequests    []obs.IncidentLogsRequest
	metricRequests []obs.IncidentMetricsRequest
	logs           obs.LogsResult
	metrics        obs.MetricsResult
	err            error
}

func (f *fakeIncidentObservability) QueryIncidentLogs(
	_ context.Context,
	_ string,
	request obs.IncidentLogsRequest,
) (obs.LogsResult, error) {
	f.logRequests = append(f.logRequests, request)
	return f.logs, f.err
}

func (f *fakeIncidentObservability) QueryIncidentMetrics(
	_ context.Context,
	_ string,
	request obs.IncidentMetricsRequest,
) (obs.MetricsResult, error) {
	f.metricRequests = append(f.metricRequests, request)
	return f.metrics, f.err
}

type fakeRepository struct {
	mu              sync.Mutex
	usersByEmail    map[string]store.User
	usersByID       map[string]store.User
	operations      map[string]store.Operation
	incidents       []store.Incident
	signals         map[string][]store.Signal
	diagnoses       map[string][]store.Diagnosis
	rules           []store.RuleRecord
	settings        store.AutoExecution
	messages        []store.Message
	conversations   map[string]store.Conversation
	runEvents       map[string][]store.StoredRunEvent
	runs            map[string]store.AgentRun
	knowledge       map[string]store.KnowledgeEntry
	operationEvents chan string
	eventSeq        map[string]int64
	alertSeq        int
	operationSeq    int
	diagnosisSeq    int
}

func (f *fakeRepository) FindUserByEmail(_ context.Context, email string) (store.User, error) {
	for key, user := range f.usersByEmail {
		if strings.EqualFold(key, email) {
			return user, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (f *fakeRepository) FindUserByID(_ context.Context, id string) (store.User, error) {
	user, ok := f.usersByID[id]
	if !ok {
		return store.User{}, store.ErrNotFound
	}
	return user, nil
}

func (f *fakeRepository) UpsertAdmin(_ context.Context, email, displayName, passwordHash string) (store.User, error) {
	user := store.User{ID: "admin-new", Email: email, DisplayName: displayName, Role: auth.RoleAdmin, PasswordHash: passwordHash}
	f.usersByEmail[email] = user
	f.usersByID[user.ID] = user
	return user, nil
}

func (f *fakeRepository) CreateUser(_ context.Context, input store.RegisterUserInput, role auth.Role) (store.User, error) {
	email := strings.ToLower(input.Email)
	for key := range f.usersByEmail {
		if strings.EqualFold(key, email) {
			return store.User{}, store.ErrEmailTaken
		}
	}
	user := store.User{ID: fmt.Sprintf("usr-%d", len(f.usersByID)+1), Email: email, DisplayName: input.DisplayName, Role: role, PasswordHash: input.PasswordHash}
	f.usersByEmail[user.Email] = user
	f.usersByID[user.ID] = user
	return user, nil
}

func (f *fakeRepository) ListOperations(_ context.Context, filter store.OperationFilter) (store.OperationPage, error) {
	result := make([]store.Operation, 0)
	for _, operation := range f.operations {
		if len(filter.Statuses) == 0 || contains(filter.Statuses, operation.Status) {
			result = append(result, operation)
		}
	}
	page, pageSize := filter.Page, filter.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	return store.OperationPage{Items: result, Total: len(result), Page: page, PageSize: pageSize}, nil
}

func (f *fakeRepository) GetOperation(_ context.Context, id string) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	return operation, nil
}

func (f *fakeRepository) DecideOperation(_ context.Context, decision store.Decision) (store.Operation, error) {
	operation, ok := f.operations[decision.OperationID]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	if operation.Initiator == "user:"+decision.ApproverID {
		return store.Operation{}, store.ErrSelfApproval
	}
	if operation.Status != "pending_approval" {
		return store.Operation{}, store.ErrConflict
	}
	if !decision.Approve && decision.Reason == "" {
		return store.Operation{}, store.ErrReasonNeeded
	}
	if decision.Approve {
		operation.Status = "approved"
	} else {
		operation.Status = "rejected"
	}
	approver := f.usersByID[decision.ApproverID]
	operation.Approval = &store.OperationApproval{
		Decision: operation.Status,
		Approver: &store.UserSummary{ID: approver.ID, Email: approver.Email, DisplayName: approver.DisplayName, Role: approver.Role, CreatedAt: approver.CreatedAt},
		Reason:   decision.Reason,
	}
	f.operations[decision.OperationID] = operation
	return operation, nil
}

func (f *fakeRepository) GetAutoExecution(_ context.Context) (store.AutoExecution, error) {
	return f.settings, nil
}

func (f *fakeRepository) SaveAutoExecution(_ context.Context, settings store.AutoExecution) (store.AutoExecution, error) {
	f.settings = settings
	return settings, nil
}

func (f *fakeRepository) OperationEvents() <-chan string {
	return f.operationEvents
}

func (f *fakeRepository) emitOperationEvent(operationID string) {
	select {
	case f.operationEvents <- operationID:
	default:
	}
}

func (f *fakeRepository) ListOperationToolCards(_ context.Context, operationID string) ([]store.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]store.Message, 0)
	for _, message := range f.messages {
		if message.ToolCall != nil && message.ToolCall.OperationID == operationID {
			result = append(result, message)
		}
	}
	return result, nil
}

func (f *fakeRepository) IngestAlert(_ context.Context, alert store.AlertInput) (store.AlertIngest, error) {
	if alert.Status == "resolved" {
		for incidentID, signals := range f.signals {
			for index := range signals {
				if signals[index].Fingerprint == alert.Fingerprint {
					signals[index].Status = "resolved"
					resolvedAt := time.Now().UTC()
					if !alert.EndsAt.IsZero() {
						resolvedAt = alert.EndsAt.UTC()
					}
					signals[index].ResolvedAt = &resolvedAt
					f.signals[incidentID] = signals
					return store.AlertIngest{Resolved: true, Signal: signals[index]}, nil
				}
			}
		}
		return store.AlertIngest{Resolved: true}, nil
	}

	now := time.Now().UTC()
	incident, signal, err := f.createIncidentWithSignalLocked(alert, alert.GroupKey, nil, now)
	if err != nil {
		return store.AlertIngest{}, err
	}
	return store.AlertIngest{Incident: &incident, Signal: signal}, nil
}

func (f *fakeRepository) FindRecentSignal(_ context.Context, fingerprint string, since time.Time) (store.Signal, error) {
	for incidentID, signals := range f.signals {
		incident, ok := f.incidentByID(incidentID)
		if !ok || incident.SealedAt != nil || incident.ClosedAt != nil {
			continue
		}
		for _, signal := range signals {
			windowStart := signal.LastSeen
			if signal.FingerprintWindowFrom != nil {
				windowStart = *signal.FingerprintWindowFrom
			}
			if signal.Fingerprint == fingerprint && signal.Status == "active" && !windowStart.Before(since) {
				return signal, nil
			}
		}
	}
	return store.Signal{}, store.ErrNotFound
}

func (f *fakeRepository) FindActiveSignal(_ context.Context, fingerprint string) (store.Signal, error) {
	for incidentID, signals := range f.signals {
		incident, ok := f.incidentByID(incidentID)
		if !ok || incident.SealedAt != nil || incident.ClosedAt != nil {
			continue
		}
		for _, signal := range signals {
			if signal.Fingerprint == fingerprint && signal.Status == "active" {
				return signal, nil
			}
		}
	}
	return store.Signal{}, store.ErrNotFound
}

func (f *fakeRepository) GetSignal(_ context.Context, id string) (store.Signal, error) {
	for _, signals := range f.signals {
		for _, signal := range signals {
			if signal.ID == id {
				return signal, nil
			}
		}
	}
	return store.Signal{}, store.ErrNotFound
}

func (f *fakeRepository) RecordEventOccurrence(
	_ context.Context,
	signalID string,
	rawRef string,
	rawCount int,
	lastSeen time.Time,
	message string,
	signalSeverity string,
	incidentSeverity string,
) (store.Signal, store.Incident, error) {
	for incidentID, signals := range f.signals {
		for index := range signals {
			if signals[index].ID != signalID {
				continue
			}
			incidentIndex := f.incidentIndex(incidentID)
			if incidentIndex < 0 {
				return store.Signal{}, store.Incident{}, store.ErrNotFound
			}
			switch {
			case rawRef != "" && signals[index].RawRef != "" && rawRef != signals[index].RawRef:
				signals[index].Count += rawCount
			case rawCount > signals[index].Count:
				signals[index].Count = rawCount
			}
			if rawRef != "" {
				signals[index].RawRef = rawRef
			}
			if lastSeen.After(signals[index].LastSeen) {
				signals[index].LastSeen = lastSeen
			}
			if message != "" {
				signals[index].Message = message
			}
			signals[index].Severity = signalSeverity
			f.signals[incidentID] = signals
			f.incidents[incidentIndex].Severity = incidentSeverity
			if lastSeen.After(f.incidents[incidentIndex].LastSignalAt) {
				f.incidents[incidentIndex].LastSignalAt = lastSeen
			}
			return signals[index], f.incidents[incidentIndex], nil
		}
	}
	return store.Signal{}, store.Incident{}, store.ErrNotFound
}

func (f *fakeRepository) RecordSignalHit(
	_ context.Context,
	signalID string,
	lastSeen, windowStart time.Time,
	signalSeverity, incidentSeverity string,
) (store.Signal, store.Incident, error) {
	for incidentID, signals := range f.signals {
		for index := range signals {
			if signals[index].ID != signalID {
				continue
			}
			incidentIndex := f.incidentIndex(incidentID)
			if incidentIndex < 0 {
				return store.Signal{}, store.Incident{}, store.ErrNotFound
			}
			signals[index].Count++
			if lastSeen.After(signals[index].LastSeen) {
				signals[index].LastSeen = lastSeen
			}
			signals[index].FingerprintWindowFrom = timePointer(windowStart)
			signals[index].Severity = signalSeverity
			f.signals[incidentID] = signals
			f.incidents[incidentIndex].Severity = incidentSeverity
			if lastSeen.After(f.incidents[incidentIndex].LastSignalAt) {
				f.incidents[incidentIndex].LastSignalAt = lastSeen
			}
			return signals[index], f.incidents[incidentIndex], nil
		}
	}
	return store.Signal{}, store.Incident{}, store.ErrNotFound
}

func (f *fakeRepository) FindGroupIncident(_ context.Context, alert store.AlertInput, groupKey string, since time.Time) (store.Incident, error) {
	for _, incident := range f.incidents {
		if incident.Status == "closed" || incident.SealedAt != nil || incident.ClosedAt != nil {
			continue
		}
		if incident.LastSignalAt.Before(since) {
			continue
		}
		if f.incidentSharesGroup(incident, alert, groupKey) {
			return incident, nil
		}
	}
	return store.Incident{}, store.ErrNotFound
}

func (f *fakeRepository) FindPreviousIncident(_ context.Context, alert store.AlertInput, groupKey string) (store.Incident, error) {
	var previous store.Incident
	found := false
	for _, incident := range f.incidents {
		if (incident.SealedAt == nil && incident.ClosedAt == nil) || !f.incidentSharesGroup(incident, alert, groupKey) {
			continue
		}
		if !found || incident.LastSignalAt.After(previous.LastSignalAt) {
			previous = incident
			found = true
		}
	}
	if !found {
		return store.Incident{}, store.ErrNotFound
	}
	return previous, nil
}

func (f *fakeRepository) incidentSharesGroup(incident store.Incident, alert store.AlertInput, groupKey string) bool {
	if groupKey != "" && incident.GroupKey == groupKey {
		return true
	}
	for _, signal := range f.signals[incident.ID] {
		if (alert.Namespace != "" && signal.Namespace == alert.Namespace) ||
			(alert.Workload != "" && signal.Workload == alert.Workload) ||
			(alert.Node != "" && signal.Node == alert.Node) {
			return true
		}
	}
	return false
}

func (f *fakeRepository) SealIdleIncidents(_ context.Context, idleBefore time.Time, sealWindow time.Duration) (int, error) {
	count := 0
	for index := range f.incidents {
		if f.incidents[index].SealedAt != nil || f.incidents[index].ClosedAt != nil {
			continue
		}
		if f.incidents[index].LastSignalAt.Before(idleBefore) {
			sealedAt := f.incidents[index].LastSignalAt.Add(sealWindow)
			f.incidents[index].SealedAt = &sealedAt
			count++
		}
	}
	return count, nil
}

func (f *fakeRepository) CloseResolvedAlertIncidents(_ context.Context, resolvedBefore time.Time) ([]string, error) {
	closedIDs := make([]string, 0)
	for index := range f.incidents {
		incident := &f.incidents[index]
		if incident.ClosedAt != nil {
			continue
		}
		signals := f.signals[incident.ID]
		hasAlert := false
		allResolved := true
		var latestResolved time.Time
		for _, signal := range signals {
			if signal.Status != "resolved" {
				allResolved = false
				break
			}
			if signal.Kind == "alert" {
				hasAlert = true
				if signal.ResolvedAt != nil && signal.ResolvedAt.After(latestResolved) {
					latestResolved = *signal.ResolvedAt
				}
			}
		}
		if !hasAlert || !allResolved || !latestResolved.Before(resolvedBefore) {
			continue
		}
		closedAt := time.Now().UTC()
		incident.Status = "closed"
		incident.ClosedAt = &closedAt
		incident.CloseMethod = "automatic"
		incident.Resolution = "所有告警信号已恢复超过 10 分钟。"
		closedIDs = append(closedIDs, incident.ID)
	}
	return closedIDs, nil
}

func (f *fakeRepository) CloseIncident(_ context.Context, id, resolution string) (store.Incident, error) {
	index := f.incidentIndex(id)
	if index < 0 {
		return store.Incident{}, store.ErrNotFound
	}
	if f.incidents[index].ClosedAt != nil {
		return store.Incident{}, store.ErrConflict
	}
	closedAt := time.Now().UTC()
	f.incidents[index].Status = "closed"
	f.incidents[index].ClosedAt = &closedAt
	f.incidents[index].CloseMethod = "manual"
	f.incidents[index].Resolution = resolution
	return f.incidents[index], nil
}

func (f *fakeRepository) CreateIncidentWithSignal(
	_ context.Context,
	alert store.AlertInput,
	groupKey string,
	linksToPrevious []string,
	observedAt time.Time,
) (store.Incident, store.Signal, error) {
	return f.createIncidentWithSignalLocked(alert, groupKey, linksToPrevious, observedAt)
}

func (f *fakeRepository) AttachSignalToIncident(
	_ context.Context,
	alert store.AlertInput,
	incidentID string,
	observedAt time.Time,
	incidentSeverity string,
) (store.Incident, store.Signal, error) {
	index := f.incidentIndex(incidentID)
	if index < 0 {
		return store.Incident{}, store.Signal{}, store.ErrNotFound
	}
	incident := &f.incidents[index]
	if incident.Status == "closed" || incident.SealedAt != nil || incident.ClosedAt != nil {
		return store.Incident{}, store.Signal{}, store.ErrConflict
	}
	signal := f.newSignal(alert, incidentID, observedAt)
	f.signals[incidentID] = append(f.signals[incidentID], signal)
	incident.Severity = incidentSeverity
	if observedAt.After(incident.LastSignalAt) {
		incident.LastSignalAt = observedAt
	}
	return *incident, signal, nil
}

func (f *fakeRepository) createIncidentWithSignalLocked(
	alert store.AlertInput,
	groupKey string,
	linksToPrevious []string,
	observedAt time.Time,
) (store.Incident, store.Signal, error) {
	openedAt := alert.StartsAt.UTC()
	if openedAt.IsZero() {
		openedAt = observedAt
	}
	f.alertSeq++
	incidentID := fmt.Sprintf("inc-test-%d", f.alertSeq)
	title := alert.Summary
	if title == "" {
		title = alert.Name
	}
	if linksToPrevious == nil {
		linksToPrevious = []string{}
	}
	incident := store.Incident{
		ID:                    incidentID,
		Title:                 title,
		Status:                "open",
		Severity:              alert.Severity,
		GroupKey:              groupKey,
		Namespace:             alert.Namespace,
		Workload:              alert.Workload,
		Node:                  alert.Node,
		TargetID:              alert.TargetID,
		SignalCount:           1,
		SuppressedSignalCount: 0,
		DiagnosisCount:        0,
		OperationCount:        0,
		RootCauseTags:         []string{},
		Summary:               alert.Message,
		OpenedAt:              openedAt,
		LastSignalAt:          observedAt,
		LinksToPrevious:       append([]string{}, linksToPrevious...),
	}
	signal := f.newSignal(alert, incidentID, observedAt)
	f.incidents = append(f.incidents, incident)
	f.signals[incidentID] = append(f.signals[incidentID], signal)
	return incident, signal, nil
}

func (f *fakeRepository) newSignal(alert store.AlertInput, incidentID string, observedAt time.Time) store.Signal {
	firstSeen := alert.StartsAt.UTC()
	if firstSeen.IsZero() {
		firstSeen = observedAt
	}
	lastSeen := observedAt
	if !alert.LastSeen.IsZero() && alert.LastSeen.After(lastSeen) {
		lastSeen = alert.LastSeen.UTC()
	}
	kind := alert.Kind
	if kind == "" {
		kind = "alert"
	}
	source := alert.Source
	if source == "" {
		source = "alertmanager"
	}
	count := alert.Count
	if count < 1 {
		count = 1
	}
	f.alertSeq++
	windowStart := observedAt
	return store.Signal{
		ID:                    fmt.Sprintf("sig-test-%d", f.alertSeq),
		IncidentID:            incidentID,
		Kind:                  kind,
		Source:                source,
		Fingerprint:           alert.Fingerprint,
		Name:                  alert.Name,
		Message:               alert.Message,
		Severity:              alert.Severity,
		Status:                "active",
		Count:                 count,
		FingerprintWindowFrom: &windowStart,
		Labels:                alert.Labels,
		Annotations:           alert.Annotations,
		Namespace:             alert.Namespace,
		Workload:              alert.Workload,
		Node:                  alert.Node,
		Pod:                   alert.Pod,
		TargetID:              alert.TargetID,
		FirstSeen:             firstSeen,
		LastSeen:              lastSeen,
		CreatedAt:             observedAt,
		RawRef:                alert.RawRef,
	}
}

func (f *fakeRepository) incidentIndex(id string) int {
	for index := range f.incidents {
		if f.incidents[index].ID == id {
			return index
		}
	}
	return -1
}

func (f *fakeRepository) incidentByID(id string) (store.Incident, bool) {
	index := f.incidentIndex(id)
	if index < 0 {
		return store.Incident{}, false
	}
	return f.incidents[index], true
}

func timePointer(value time.Time) *time.Time {
	return &value
}

func (f *fakeRepository) ListIncidents(_ context.Context, filter store.IncidentFilter) (store.IncidentPage, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	filtered := make([]store.Incident, 0, len(f.incidents))
	for _, incident := range f.incidents {
		if filter.From != nil && incident.OpenedAt.Before(*filter.From) {
			continue
		}
		if filter.To != nil && incident.OpenedAt.After(*filter.To) {
			continue
		}
		if len(filter.Statuses) > 0 && !contains(filter.Statuses, incident.Status) {
			continue
		}
		if len(filter.Severities) > 0 && !contains(filter.Severities, incident.Severity) {
			continue
		}
		if len(filter.Namespaces) > 0 && !contains(filter.Namespaces, incident.Namespace) {
			continue
		}
		if len(filter.Workloads) > 0 && !contains(filter.Workloads, incident.Workload) {
			continue
		}
		if len(filter.Nodes) > 0 && !contains(filter.Nodes, incident.Node) {
			continue
		}
		if filter.TargetID != "" && incident.TargetID != filter.TargetID {
			continue
		}
		signals := f.signals[incident.ID]
		if len(filter.SignalKinds) > 0 && !signalsMatchKind(signals, filter.SignalKinds) {
			continue
		}
		if len(filter.Sources) > 0 && !signalsMatchSource(signals, filter.Sources) {
			continue
		}
		if filter.Query != "" {
			query := strings.ToLower(filter.Query)
			haystack := strings.ToLower(strings.Join([]string{
				incident.ID, incident.Title, incident.GroupKey, incident.Namespace,
				incident.Workload, incident.Summary,
			}, " "))
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		incident.SignalCount = len(signals)
		filtered = append(filtered, incident)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		switch filter.Sort {
		case "opened_at_asc":
			return filtered[i].OpenedAt.Before(filtered[j].OpenedAt)
		case "severity_desc":
			return severityRank(filtered[i].Severity) > severityRank(filtered[j].Severity)
		case "last_signal_at_desc":
			return filtered[i].LastSignalAt.After(filtered[j].LastSignalAt)
		default:
			return filtered[i].OpenedAt.After(filtered[j].OpenedAt)
		}
	})

	total := len(filtered)
	start := (filter.Page - 1) * filter.PageSize
	if start > total {
		start = total
	}
	end := start + filter.PageSize
	if end > total {
		end = total
	}
	items := append([]store.Incident{}, filtered[start:end]...)
	counts := store.IncidentCounts{Total: len(f.incidents)}
	for _, incident := range f.incidents {
		switch incident.Status {
		case "open":
			counts.Open++
		case "diagnosed":
			counts.Diagnosed++
		case "closed":
			counts.Closed++
		}
		switch incident.Severity {
		case "critical":
			counts.Critical++
		case "warning":
			counts.Warning++
		case "info":
			counts.Info++
		}
	}
	return store.IncidentPage{
		Items:     items,
		Total:     total,
		Page:      filter.Page,
		PageSize:  filter.PageSize,
		Counts:    counts,
		ServerNow: time.Now().UTC(),
	}, nil
}

func (f *fakeRepository) GetIncident(_ context.Context, id string) (store.IncidentDetail, error) {
	for _, incident := range f.incidents {
		if incident.ID != id {
			continue
		}
		signals := append([]store.Signal{}, f.signals[id]...)
		incident.SignalCount = len(signals)
		operations := make([]store.Operation, 0)
		for _, operation := range f.operations {
			if operation.IncidentID != nil && *operation.IncidentID == id {
				operations = append(operations, operation)
			}
		}
		incident.OperationCount = len(operations)
		incident.DiagnosisCount = len(f.diagnoses[id])
		timeline := make([]store.IncidentTimelineEntry, 0, len(signals)+len(operations))
		for _, signal := range signals {
			timeline = append(timeline, store.IncidentTimelineEntry{
				ID:       "tl-" + signal.ID,
				Type:     "signal",
				At:       signal.FirstSeen,
				Title:    signal.Name,
				Detail:   signal.Message,
				Severity: signal.Severity,
				RefID:    signal.ID,
				Status:   signal.Status,
			})
		}
		for _, operation := range operations {
			timeline = append(timeline, store.IncidentTimelineEntry{
				ID:     "tl-" + operation.ID,
				Type:   "operation",
				At:     operation.CreatedAt,
				Title:  "工具调用 " + operation.Tool,
				Detail: operation.Status,
				Actor:  operation.Initiator,
				RefID:  operation.ID,
				Status: operation.Status,
			})
		}
		sort.SliceStable(timeline, func(i, j int) bool {
			return timeline[i].At.Before(timeline[j].At)
		})
		return store.IncidentDetail{
			Incident:   incident,
			Signals:    signals,
			Diagnoses:  append([]store.Diagnosis{}, f.diagnoses[id]...),
			Timeline:   timeline,
			Operations: operations,
		}, nil
	}
	return store.IncidentDetail{}, store.ErrNotFound
}

func (f *fakeRepository) ListRules(context.Context) ([]store.RuleRecord, error) {
	return append([]store.RuleRecord{}, f.rules...), nil
}

func (f *fakeRepository) UpsertRules(_ context.Context, records []store.RuleRecord) (int, error) {
	index := make(map[string]int, len(f.rules))
	for position, record := range f.rules {
		index[record.ID] = position
	}
	for _, record := range records {
		if position, ok := index[record.ID]; ok {
			f.rules[position] = record
			continue
		}
		index[record.ID] = len(f.rules)
		f.rules = append(f.rules, record)
	}
	return len(records), nil
}

func (f *fakeRepository) UpsertDiagnosis(_ context.Context, diagnosis store.Diagnosis) (store.Diagnosis, error) {
	incidentIndex := f.incidentIndex(diagnosis.IncidentID)
	if incidentIndex < 0 {
		return store.Diagnosis{}, store.ErrNotFound
	}
	f.diagnosisSeq++
	if diagnosis.ID == "" {
		diagnosis.ID = fmt.Sprintf("diag-test-%d", f.diagnosisSeq)
	}
	if diagnosis.CreatedAt.IsZero() {
		diagnosis.CreatedAt = time.Now().UTC()
	}
	existing := f.diagnoses[diagnosis.IncidentID]
	replaced := false
	for position := range existing {
		if existing[position].Source == diagnosis.Source {
			existing[position] = diagnosis
			replaced = true
			break
		}
	}
	if !replaced {
		existing = append(existing, diagnosis)
	}
	f.diagnoses[diagnosis.IncidentID] = existing
	if f.incidents[incidentIndex].Status == "open" {
		f.incidents[incidentIndex].Status = "diagnosed"
		diagnosedAt := diagnosis.CreatedAt
		f.incidents[incidentIndex].DiagnosedAt = &diagnosedAt
	}
	return diagnosis, nil
}

func (f *fakeRepository) CreateOperation(_ context.Context, input store.OperationInput) (store.Operation, error) {
	f.operationSeq++
	now := time.Now().UTC()
	operation := store.Operation{
		ID:               fmt.Sprintf("op-test-%d", f.operationSeq),
		Tool:             input.Tool,
		Params:           input.Params,
		Target:           input.Target,
		Initiator:        input.Initiator,
		IncidentID:       input.IncidentID,
		Status:           input.Status,
		Auto:             input.Auto,
		Risk:             input.Risk,
		HighRisk:         input.Risk == "high_risk",
		TargetID:         input.TargetID,
		TargetName:       input.TargetName,
		GuardrailStatus:  input.GuardrailStatus,
		DiagnosisID:      input.DiagnosisID,
		RemediationIndex: input.RemediationIndex,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if operation.Status == "" {
		operation.Status = "executing"
	}
	if operation.Risk == "" {
		operation.Risk = "read"
	}
	if operation.GuardrailStatus == "" {
		operation.GuardrailStatus = "not_checked"
	}
	f.operations[operation.ID] = operation
	return operation, nil
}

func (f *fakeRepository) CompleteOperation(_ context.Context, id, status, result string) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	operation.Status = status
	operation.ResultSummary = &result
	operation.UpdatedAt = time.Now().UTC()
	f.operations[id] = operation
	return operation, nil
}

func (f *fakeRepository) TransitionOperation(
	_ context.Context,
	id string,
	from string,
	to string,
	_ *string,
	_ *store.OperationResult,
) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	if operation.Status != from {
		return store.Operation{}, store.ErrConflict
	}
	operation.Status = to
	now := time.Now().UTC()
	if to == "executing" {
		operation.StartedAt = &now
	}
	operation.UpdatedAt = now
	f.operations[id] = operation
	return operation, nil
}

func (f *fakeRepository) SetOperationResult(_ context.Context, id, status string, result store.OperationResult) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	operation.Status = status
	operation.Result = &result
	summary := result.Summary
	if result.Error != "" {
		summary = result.Error
	}
	operation.ResultSummary = &summary
	now := time.Now().UTC()
	operation.FinishedAt = &now
	operation.UpdatedAt = now
	f.operations[id] = operation
	return operation, nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func signalsMatchKind(signals []store.Signal, kinds []string) bool {
	for _, signal := range signals {
		if contains(kinds, signal.Kind) {
			return true
		}
	}
	return false
}

func signalsMatchSource(signals []store.Signal, sources []string) bool {
	for _, signal := range signals {
		if contains(sources, signal.Source) {
			return true
		}
	}
	return false
}

func severityRank(value string) int {
	switch value {
	case "critical":
		return 3
	case "warning":
		return 2
	default:
		return 1
	}
}
