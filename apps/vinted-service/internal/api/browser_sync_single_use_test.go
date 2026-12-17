package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vintrack-vinted/internal/session"
)

func TestBrowserSyncClaimIsExclusive(t *testing.T) {
	m := newSessionTestManager(t)
	if ok, err := m.ClaimBrowserSyncRequest("synthetic-code", time.Minute); err != nil || !ok {
		t.Fatalf("first claim = %v, %v; want true", ok, err)
	}
	if ok, err := m.ClaimBrowserSyncRequest("synthetic-code", time.Minute); err != nil || ok {
		t.Fatalf("second claim = %v, %v; want false", ok, err)
	}
	if err := m.ReleaseBrowserSyncClaim("synthetic-code"); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.ClaimBrowserSyncRequest("synthetic-code", time.Minute); err != nil || !ok {
		t.Fatalf("claim after release = %v, %v; want true", ok, err)
	}
}

func storeSyntheticSyncRequest(t *testing.T, m *session.Manager, status string) session.BrowserSyncRequest {
	t.Helper()
	now := time.Now().UTC()
	req := session.BrowserSyncRequest{
		Code:      "synthetic-sync-code",
		UserID:    "synthetic-member",
		Status:    status,
		CreatedAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(5 * time.Minute).Format(time.RFC3339),
	}
	if err := m.StoreBrowserSyncRequest(req); err != nil {
		t.Fatal(err)
	}
	return req
}

func postBrowserSyncComplete(s *Server, code string) *httptest.ResponseRecorder {
	body := `{"code":"` + code + `","domain":"www.vinted.de","cookie_header":"access_token_web=synthetic-replayed"}`
	req := httptest.NewRequest(http.MethodPost, "/api/browser-sync/complete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleBrowserSyncComplete(rec, req)
	return rec
}

func TestBrowserSyncCompletedCodeCannotBeReplayed(t *testing.T) {
	m := newSessionTestManager(t)
	linked := session.VintedSession{UserID: "synthetic-member", Domain: "www.vinted.de", AccessToken: "synthetic-current", LinkedAt: "2026-01-01T00:00:00Z", Status: "active", BrowserLinked: true}
	if err := m.Store(linked); err != nil {
		t.Fatal(err)
	}
	syncReq := storeSyntheticSyncRequest(t, m, "completed")

	rec := postBrowserSyncComplete(&Server{sessions: m}, syncReq.Code)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	got, err := m.Get("synthetic-member")
	if err != nil || got == nil {
		t.Fatalf("Get = %v, %v", got, err)
	}
	if got.AccessToken != linked.AccessToken || got.Status != "active" {
		t.Fatalf("replayed code changed the linked session: token=%q status=%q", got.AccessToken, got.Status)
	}
}

func TestBrowserSyncConcurrentCompletionIsRejected(t *testing.T) {
	m := newSessionTestManager(t)
	syncReq := storeSyntheticSyncRequest(t, m, "pending")
	if ok, err := m.ClaimBrowserSyncRequest(syncReq.Code, time.Minute); err != nil || !ok {
		t.Fatalf("pre-claim = %v, %v", ok, err)
	}

	rec := postBrowserSyncComplete(&Server{sessions: m}, syncReq.Code)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
}

func TestBrowserSyncClaimReleasedAfterFailedCompletion(t *testing.T) {
	m := newSessionTestManager(t)
	syncReq := storeSyntheticSyncRequest(t, m, "pending")

	// Without a durable store the account feature is disabled, so the
	// completion stops before any client is created.
	rec := postBrowserSyncComplete(&Server{sessions: m}, syncReq.Code)
	if rec.Code == http.StatusOK || rec.Code == http.StatusConflict {
		t.Fatalf("status = %d, want a feature refusal (%s)", rec.Code, rec.Body.String())
	}
	if ok, err := m.ClaimBrowserSyncRequest(syncReq.Code, time.Minute); err != nil || !ok {
		t.Fatalf("claim after failed completion = %v, %v; want the code to be retryable", ok, err)
	}
}
