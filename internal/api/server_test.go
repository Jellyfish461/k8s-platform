package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	"k8s-platform/internal/bootstrap"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/rules"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
	"k8s-platform/internal/teststore"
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
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	repo := harness.repo
	token := loginToken(t, router, "approver@example.invalid", "approver-password")

	self := performRequest(router, http.MethodPost, "/api/v1/operations/"+harness.operationID("self")+"/approve", token, `{}`)
	if self.Code != http.StatusForbidden {
		t.Fatalf("self approval status = %d, want 403; body = %s", self.Code, self.Body.String())
	}

	approved := performRequest(router, http.MethodPost, "/api/v1/operations/"+harness.operationID("agent")+"/approve", token, `{"reason":"已在变更窗口执行"}`)
	if approved.Code != http.StatusOK {
		t.Fatalf("approve status = %d, want 200; body = %s", approved.Code, approved.Body.String())
	}
	approvedOperation, err := repo.GetOperation(context.Background(), harness.operationID("agent"))
	if err != nil || approvedOperation.Status != "approved" {
		t.Fatalf("operation status = %+v, err = %v, want approved", approvedOperation, err)
	}

	missingReason := performRequest(router, http.MethodPost, "/api/v1/operations/"+harness.operationID("reject")+"/reject", token, `{}`)
	if missingReason.Code != http.StatusBadRequest {
		t.Fatalf("missing rejection reason status = %d, want 400", missingReason.Code)
	}

	rejected := performRequest(router, http.MethodPost, "/api/v1/operations/"+harness.operationID("reject")+"/reject", token, `{"reason":"目标版本尚未验证"}`)
	if rejected.Code != http.StatusOK {
		t.Fatalf("reject status = %d, want 200; body = %s", rejected.Code, rejected.Body.String())
	}
	rejectedOperation, err := repo.GetOperation(context.Background(), harness.operationID("reject"))
	if err != nil || rejectedOperation.Status != "rejected" {
		t.Fatalf("operation status = %+v, err = %v, want rejected", rejectedOperation, err)
	}
}

func TestMeAndLogout(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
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
	if meBody.ID != harness.users.viewer.ID || meBody.Role != auth.RoleViewer || meBody.Email == "" {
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
	list := performRequest(router, http.MethodGet, "/api/v1/incidents?status=diagnosed&severity=critical&namespace=business", token, "")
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
	if page.Counts.Critical != 1 || page.Counts.Diagnosed != 1 {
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
	if detail.Signals[0].Kind != "alert" || detail.Signals[0].Fingerprint != "tgt-business:fp-crashloop" {
		t.Fatalf("unexpected signal: %+v", detail.Signals[0])
	}
	if detail.Signals[0].Labels["severity"] != "critical" {
		t.Fatalf("signal labels = %+v", detail.Signals[0].Labels)
	}
	if len(detail.Timeline) == 0 {
		t.Fatal("expected non-empty timeline")
	}
	if detail.Incident.Status != "diagnosed" || len(detail.Diagnoses) != 1 {
		t.Fatalf("rule diagnosis was not applied: status=%s diagnoses=%d", detail.Incident.Status, len(detail.Diagnoses))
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
	if detail.Incident.GroupKey != "tgt-business|business/checkout-api" {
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
		TargetID:    "tgt-business",
		StartsAt:    start.Add(time.Second),
		LastSeen:    start.Add(2 * time.Second),
		Labels:      map[string]string{"event_reason": "BackOff"},
		Annotations: map[string]string{},
	}
	result, err := harness.converger.SubmitSignal(context.Background(), convergence.NewEventSignal(event))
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
	result, err = harness.converger.SubmitSignal(context.Background(), convergence.NewEventSignal(event))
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
	incident := seedIncident(t, harness.repo, "checkout-api 持续 CrashLoopBackOff", "open", "warning")
	_, err := harness.repo.UpsertDiagnosis(context.Background(), store.Diagnosis{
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
		KBRefs: []string{"SOP-CrashLoop"},
	})
	if err != nil {
		t.Fatalf("upsert diagnosis: %v", err)
	}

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
	convergenceAssembly, err := bootstrap.NewConvergence(bootstrap.ConvergenceOptions{
		Repository:  harness.repo,
		Redis:       redisClient,
		KubeClients: fixedTargetProvider{client: fake.NewSimpleClientset()},
		Config:      convergence.DefaultConfig(),
		Clock:       harness.clock.Now,
	})
	if err != nil {
		t.Fatalf("assemble convergence: %v", err)
	}
	converger := convergenceAssembly.Service
	router := NewServer(harness.repo, harness.signer, Options{
		Version:       "test",
		InternalToken: harness.internalToken,
		SessionSigner: harness.sessionSigner,
		Converger:     converger,
		Targets:       targets.NewService(harness.repo, fixedTargetProvider{client: fake.NewSimpleClientset()}, nil),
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

type noNamespaceObservabilityProvider struct {
	detail store.IncidentDetail
}

func (p noNamespaceObservabilityProvider) GetIncident(_ context.Context, _ string) (store.IncidentDetail, error) {
	return p.detail, nil
}

func (p noNamespaceObservabilityProvider) GetTarget(_ context.Context, id string) (store.Target, error) {
	return store.Target{ID: id, Kind: "cluster"}, nil
}

func (p noNamespaceObservabilityProvider) ListTargets(_ context.Context, _ store.TargetFilter) (store.TargetPage, error) {
	return store.TargetPage{Items: []store.Target{{ID: p.detail.Incident.TargetID, Kind: "cluster"}}, Total: 1}, nil
}

func TestIncidentObservabilityWithoutNamespacePreservesInvalidQuery(t *testing.T) {
	now := time.Now().UTC()
	provider := noNamespaceObservabilityProvider{detail: store.IncidentDetail{
		Incident: store.Incident{
			ID:           "inc-no-namespace",
			TargetID:     "tgt-business",
			OpenedAt:     now,
			LastSignalAt: now,
		},
	}}
	harness := newTestHarness(t, time.Hour, now, func(options *Options) {
		options.Observability = obs.NewService(provider, provider)
	})
	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	for _, suffix := range []string{"/logs", "/metrics"} {
		response := performRequest(
			harness.router,
			http.MethodGet,
			"/api/v1/incidents/inc-no-namespace"+suffix,
			token,
			"",
		)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400, body = %s", suffix, response.Code, response.Body.String())
		}
		var failure struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
			t.Fatalf("decode %s error: %v", suffix, err)
		}
		if failure.Error.Code != "invalid_query" || !strings.Contains(failure.Error.Message, "namespace") {
			t.Fatalf("unexpected %s error: %+v", suffix, failure)
		}
	}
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

func newTestServer(t *testing.T, tokenTTL time.Duration) (*gin.Engine, *store.Postgres, *auth.Signer, string, *auth.SessionSigner) {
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
	repo          *store.Postgres
	signer        *auth.Signer
	internalToken string
	sessionSigner *auth.SessionSigner
	converger     *convergence.Service
	users         testUsers
	seedOps       map[string]store.Operation
	seedRun       store.AgentRun
	seedMessage   store.Message
	agentClient   *fakeAgentClient
	observability *fakeIncidentObservability
	redis         *miniredis.Miniredis
	clock         *testClock
}

func (h *testHarness) operationID(key string) string {
	return h.seedOps[key].ID
}

type testUsers struct {
	admin    store.User
	approver store.User
	viewer   store.User
}

func newTestHarness(
	t *testing.T,
	tokenTTL time.Duration,
	initialTime time.Time,
	configure ...func(*Options),
) *testHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)

	repository := teststore.Repository(t)
	repo := repository
	users := testUsers{}
	users.admin = addUser(t, repo, "admin@example.invalid", "平台管理员", auth.RoleAdmin, "correct-password")
	users.approver = addUser(t, repo, "approver@example.invalid", "审批者", auth.RoleApprover, "approver-password")
	users.viewer = addUser(t, repo, "viewer@example.invalid", "只读用户", auth.RoleViewer, "viewer-password")

	seedOps := map[string]store.Operation{}
	var err error
	seedOps["self"], err = repo.CreateOperation(context.Background(), store.OperationInput{
		Tool: "restart_workload", Params: json.RawMessage(`{}`), Target: json.RawMessage(`{}`),
		Initiator: "user:" + users.approver.ID, Status: "pending_approval", Risk: "high_risk", GuardrailStatus: "passed",
	})
	if err != nil {
		t.Fatalf("seed self operation: %v", err)
	}
	conversation, err := repo.CreateConversation(context.Background(), store.ConversationInput{UserID: users.viewer.ID, Mode: "chat", Title: "seeded"})
	if err != nil {
		t.Fatalf("seed conversation: %v", err)
	}
	seedOps["agent"], err = repo.CreateOperation(context.Background(), store.OperationInput{
		Tool: "rollback_workload", Params: json.RawMessage(`{}`), Target: json.RawMessage(`{}`),
		Initiator: "agent:" + conversation.ID, Status: "pending_approval", Risk: "high_risk", GuardrailStatus: "passed",
	})
	if err != nil {
		t.Fatalf("seed agent operation: %v", err)
	}
	run, err := repo.CreateAgentRun(context.Background(), conversation.ID, users.viewer.ID, "chat", "", "seeded")
	if err != nil {
		t.Fatalf("seed run: %v", err)
	}
	run, err = repo.FinishAgentRun(context.Background(), run.ID, "completed", "", "")
	if err != nil {
		t.Fatalf("finish seeded run: %v", err)
	}
	message, err := repo.AppendMessage(context.Background(), store.MessageInput{
		ConversationID: conversation.ID, RunID: run.ID, Role: "tool", Status: "complete",
		ToolCall: &store.ToolCall{ID: "tc-agent", Tool: "rollback_workload", OperationID: seedOps["agent"].ID, Status: "waiting_approval"},
	})
	if err != nil {
		t.Fatalf("seed tool message: %v", err)
	}
	seedOps["reject"], err = repo.CreateOperation(context.Background(), store.OperationInput{
		Tool: "scale_workload", Params: json.RawMessage(`{}`), Target: json.RawMessage(`{}`),
		Initiator: "agent:" + conversation.ID, Status: "pending_approval", Risk: "high_risk", GuardrailStatus: "passed",
	})
	if err != nil {
		t.Fatalf("seed reject operation: %v", err)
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
	kubeClient := fake.NewSimpleClientset()
	kubeClient.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.33.0"}
	clock := &testClock{now: initialTime.UTC()}
	convergenceAssembly, err := bootstrap.NewConvergence(bootstrap.ConvergenceOptions{
		Repository:  repository,
		Redis:       redisClient,
		KubeClients: fixedTargetProvider{client: kubeClient},
		Config:      convergence.DefaultConfig(),
		Clock:       clock.Now,
	})
	if err != nil {
		t.Fatalf("assemble convergence: %v", err)
	}
	converger := convergenceAssembly.Service
	if err := repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/run/secrets/kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	targetService := targets.NewService(repository, fixedTargetProvider{client: kubeClient}, nil)
	agentClient := &fakeAgentClient{}
	observability := &fakeIncidentObservability{}
	options := Options{
		Version:         "test-version",
		Commit:          "test-commit",
		CORSOrigins:     []string{"http://localhost:5173"},
		InternalToken:   internalToken,
		SessionSigner:   sessionSigner,
		AgentClient:     agentClient,
		Converger:       converger,
		Targets:         targetService,
		Knowledge:       knowledge.NewService(repository, nil, time.Second),
		Observability:   observability,
		OperationEvents: repository.OperationEvents,
		OperationToolCards: func(ctx context.Context, operationID string) ([]store.Message, error) {
			return repository.ListOperationToolCards(ctx, operationID)
		},
	}
	for _, apply := range configure {
		apply(&options)
	}
	router := NewServer(repo, signer, options)
	harness := &testHarness{
		router:        router,
		repo:          repo,
		signer:        signer,
		internalToken: internalToken,
		sessionSigner: sessionSigner,
		converger:     converger,
		agentClient:   agentClient,
		observability: observability,
		redis:         redisServer,
		clock:         clock,
	}
	harness.users = users
	harness.seedOps = seedOps
	harness.seedRun = run
	harness.seedMessage = message
	return harness
}

func addUser(t *testing.T, repo *store.Postgres, email, name string, role auth.Role, password string) store.User {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user, err := repo.CreateUser(context.Background(), store.RegisterUserInput{
		Email: email, DisplayName: name, PasswordHash: hash,
	}, role)
	if err != nil {
		t.Fatalf("create %s: %v", email, err)
	}
	return user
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
