package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"vintrack-vinted/internal/session"
)

func syntheticJWT(t *testing.T, claims map[string]interface{}) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(payload) + ".synthetic"
}

func TestSessionKnownDead(t *testing.T) {
	expired := syntheticJWT(t, map[string]interface{}{"exp": time.Now().Add(-time.Hour).Unix()})
	fresh := syntheticJWT(t, map[string]interface{}{"exp": time.Now().Add(time.Hour).Unix()})
	noExp := syntheticJWT(t, map[string]interface{}{"sub": "42"})

	tests := []struct {
		name string
		sess session.VintedSession
		want bool
	}{
		{name: "expired browser-linked", sess: session.VintedSession{AccessToken: expired, BrowserLinked: true, RefreshToken: "synthetic-refresh"}, want: true},
		{name: "expired without refresh token", sess: session.VintedSession{AccessToken: expired}, want: true},
		{name: "expired with server refresh", sess: session.VintedSession{AccessToken: expired, RefreshToken: "synthetic-refresh"}, want: false},
		{name: "unexpired browser-linked", sess: session.VintedSession{AccessToken: fresh, BrowserLinked: true}, want: false},
		{name: "token without exp", sess: session.VintedSession{AccessToken: noExp, BrowserLinked: true}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sessionKnownDead(&tt.sess); got != tt.want {
				t.Fatalf("sessionKnownDead = %v, want %v", got, tt.want)
			}
		})
	}
	if sessionKnownDead(nil) {
		t.Fatal("nil session reported dead")
	}
}

func TestGetSessionAndClientStopsForKnownDeadBrowserSession(t *testing.T) {
	m := newSessionTestManager(t)
	sess := session.VintedSession{
		UserID: "synthetic-member", VintedUserID: 42, Domain: "www.vinted.de",
		AccessToken: syntheticJWT(t, map[string]interface{}{"exp": time.Now().Add(-time.Hour).Unix()}),
		LinkedAt:    "2026-01-01T00:00:00Z", Status: "active", BrowserLinked: true,
	}
	if err := m.Store(sess); err != nil {
		t.Fatal(err)
	}

	s := &Server{sessions: m}
	req := httptest.NewRequest(http.MethodGet, "/api/account/info", nil)
	req.Header.Set("X-User-ID", sess.UserID)
	rec := httptest.NewRecorder()
	_, client, ok := s.getSessionAndClient(req, rec)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if ok || client != nil {
		t.Fatal("a client was created for a known-dead session")
	}
	var body map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "vinted_session_refresh_required" || body["requires_browser_sync"] != true {
		t.Fatalf("body = %v", body)
	}
	got, err := m.Get(sess.UserID)
	if err != nil || got == nil {
		t.Fatalf("Get = %v, %v", got, err)
	}
	if got.Status != "needs_browser_sync" || got.InvalidReason != "browser_session_validation_failed" {
		t.Fatalf("stored status = %q reason = %q", got.Status, got.InvalidReason)
	}
}
