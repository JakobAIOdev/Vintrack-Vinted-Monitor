package api

import (
	"testing"
	"time"

	"vintrack-vinted/internal/session"
)

func degradedSession(browserLinked bool, lastValid time.Time) session.VintedSession {
	sess := keepAliveSession("member")
	sess.Status = "degraded"
	sess.InvalidReason = "keep_alive_validation_failed"
	sess.BrowserLinked = browserLinked
	if !browserLinked {
		sess.RefreshToken = "synthetic-refresh"
	}
	if !lastValid.IsZero() {
		sess.LastValidAt = lastValid.UTC().Format(time.RFC3339)
	}
	return sess
}

func TestKeepAliveStopsCheckingStaleDegradedSessionsWithoutAskingVinted(t *testing.T) {
	tests := []struct {
		name          string
		browserLinked bool
		wantStatus    string
	}{
		{name: "server refreshed", wantStatus: "needs_browser_reauth"},
		{name: "browser linked", browserLinked: true, wantStatus: "needs_browser_sync"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newSessionTestManager(t)
			if err := m.Store(degradedSession(tt.browserLinked, time.Now().Add(-session.KeepAliveStaleAfter-time.Hour))); err != nil {
				t.Fatal(err)
			}
			for round := 1; round <= 2; round++ {
				m.RunKeepAlive(func(*session.VintedSession) session.KeepAliveOutcome {
					t.Fatalf("round %d validated a stale session with Vinted", round)
					return session.KeepAliveValid
				}, time.Millisecond)
			}
			got, err := m.Get("member")
			if err != nil || got == nil {
				t.Fatalf("Get = %v, %v", got, err)
			}
			if got.Status != tt.wantStatus || got.InvalidReason != "keep_alive_stale" || got.LastCheck == "" {
				t.Fatalf("status=%q reason=%q last_check=%q", got.Status, got.InvalidReason, got.LastCheck)
			}
		})
	}
}

func TestKeepAliveStillRetriesRecentlyValidDegradedSessions(t *testing.T) {
	for _, outcome := range []session.KeepAliveOutcome{session.KeepAliveFailed, session.KeepAliveDeferred} {
		m := newSessionTestManager(t)
		if err := m.Store(degradedSession(false, time.Now().Add(-time.Hour))); err != nil {
			t.Fatal(err)
		}
		calls := 0
		for round := 0; round < 2; round++ {
			m.RunKeepAlive(func(*session.VintedSession) session.KeepAliveOutcome {
				calls++
				return outcome
			}, time.Millisecond)
		}
		got, err := m.Get("member")
		if err != nil || got == nil {
			t.Fatalf("Get = %v, %v", got, err)
		}
		if calls != 2 || got.Status != "degraded" || got.InvalidReason != "keep_alive_validation_failed" {
			t.Fatalf("outcome %v: calls=%d status=%q reason=%q", outcome, calls, got.Status, got.InvalidReason)
		}
	}
}

// A rate-limited (deferred) round leaves the session untouched. Once the
// session has been degraded for longer than the cutoff, it is retired
// instead of being deferred again.
func TestKeepAliveDeferredRoundsDoNotKeepAStaleSessionAlive(t *testing.T) {
	m := newSessionTestManager(t)
	fixture := degradedSession(false, time.Now().Add(-session.KeepAliveStaleAfter+time.Minute))
	if err := m.Store(fixture); err != nil {
		t.Fatal(err)
	}
	calls := 0
	m.RunKeepAlive(func(*session.VintedSession) session.KeepAliveOutcome {
		calls++
		return session.KeepAliveDeferred
	}, time.Millisecond)
	if got, _ := m.Get("member"); calls != 1 || got == nil || got.Status != "degraded" {
		t.Fatalf("deferred round before the cutoff: calls=%d session=%+v", calls, got)
	}

	// A day of deferred rounds later.
	fixture.LastValidAt = time.Now().Add(-session.KeepAliveStaleAfter - time.Minute).UTC().Format(time.RFC3339)
	if err := m.Store(fixture); err != nil {
		t.Fatal(err)
	}
	m.RunKeepAlive(func(*session.VintedSession) session.KeepAliveOutcome {
		t.Fatal("a session past the cutoff was validated again")
		return session.KeepAliveDeferred
	}, time.Millisecond)
	if got, _ := m.Get("member"); got == nil || got.Status != "needs_browser_reauth" || got.InvalidReason != "keep_alive_stale" {
		t.Fatalf("session past the cutoff: %+v", got)
	}
}

func TestKeepAliveStalenessFallsBackToOtherSessionTimes(t *testing.T) {
	old := time.Now().Add(-session.KeepAliveStaleAfter - time.Hour).UTC().Format(time.RFC3339)
	recent := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	tests := []struct {
		name       string
		edit       func(*session.VintedSession)
		wantRetire bool
	}{
		{name: "unreadable last valid, old link", edit: func(s *session.VintedSession) { s.LastValidAt = "not-a-time"; s.LinkedAt = old }, wantRetire: true},
		{name: "missing last valid, recent refresh", edit: func(s *session.VintedSession) { s.LastValidAt = ""; s.LinkedAt = old; s.LastRefreshAt = recent }},
		{name: "missing last valid, recent browser sync", edit: func(s *session.VintedSession) { s.LastValidAt = ""; s.LinkedAt = old; s.LastBrowserSync = recent }},
		{name: "no readable time", edit: func(s *session.VintedSession) { s.LastValidAt = ""; s.LinkedAt = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newSessionTestManager(t)
			fixture := degradedSession(false, time.Time{})
			tt.edit(&fixture)
			if err := m.Store(fixture); err != nil {
				t.Fatal(err)
			}
			calls := 0
			m.RunKeepAlive(func(*session.VintedSession) session.KeepAliveOutcome {
				calls++
				return session.KeepAliveFailed
			}, time.Millisecond)
			got, err := m.Get("member")
			if err != nil || got == nil {
				t.Fatalf("Get = %v, %v", got, err)
			}
			retired := got.Status == "needs_browser_reauth" && got.InvalidReason == "keep_alive_stale"
			if retired != tt.wantRetire || (tt.wantRetire && calls != 0) || (!tt.wantRetire && calls != 1) {
				t.Fatalf("calls=%d status=%q reason=%q, want retired=%v", calls, got.Status, got.InvalidReason, tt.wantRetire)
			}
		})
	}
}

func TestKeepAliveDoesNotRetireActiveSessions(t *testing.T) {
	m := newSessionTestManager(t)
	fixture := degradedSession(false, time.Now().Add(-session.KeepAliveStaleAfter-time.Hour))
	fixture.Status = "active"
	if err := m.Store(fixture); err != nil {
		t.Fatal(err)
	}
	calls := 0
	m.RunKeepAlive(func(*session.VintedSession) session.KeepAliveOutcome {
		calls++
		return session.KeepAliveValid
	}, time.Millisecond)
	if got, _ := m.Get("member"); calls != 1 || got == nil || got.Status != "active" {
		t.Fatalf("active session with an old last-valid time: calls=%d session=%+v", calls, got)
	}
}
