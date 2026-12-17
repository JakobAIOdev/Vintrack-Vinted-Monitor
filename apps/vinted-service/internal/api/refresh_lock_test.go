package api

import (
	"errors"
	"testing"
	"time"

	"vintrack-vinted/internal/session"
)

func shortenRefreshWait(t *testing.T) {
	t.Helper()
	previous := refreshWaitInterval
	refreshWaitInterval = time.Millisecond
	t.Cleanup(func() { refreshWaitInterval = previous })
}

func refreshableSession() session.VintedSession {
	return session.VintedSession{
		UserID: "synthetic-member", VintedUserID: 42, Domain: "www.vinted.de",
		AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh",
		LinkedAt: "2026-01-01T00:00:00Z", Status: "degraded",
	}
}

func TestRefreshWaitsForHolderThenReportsInProgress(t *testing.T) {
	shortenRefreshWait(t)
	m := newSessionTestManager(t)
	sess := refreshableSession()
	if err := m.Store(sess); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := m.AcquireRefreshLock(sess.UserID, time.Minute); err != nil || !ok {
		t.Fatalf("holder lock = %v, %v", ok, err)
	}

	s := &Server{sessions: m}
	_, _, err := s.refreshSessionWithLock(sess.UserID, &sess)
	if !errors.Is(err, errRefreshInProgress) {
		t.Fatalf("err = %v, want errRefreshInProgress", err)
	}
}

func TestRefreshDoesNotRecreateUnlinkedSession(t *testing.T) {
	m := newSessionTestManager(t)
	stale := refreshableSession()
	if err := m.Store(stale); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(stale.UserID); err != nil {
		t.Fatal(err)
	}

	s := &Server{sessions: m}
	if _, _, err := s.refreshSessionWithLock(stale.UserID, &stale); !errors.Is(err, errSessionChanged) {
		t.Fatalf("err = %v, want errSessionChanged", err)
	}
	if got, err := m.Get(stale.UserID); err != nil || got != nil {
		t.Fatalf("unlinked session came back: %v, %v", got, err)
	}
}

func TestRefreshLeavesBrowserRelinkedSessionToTheExtension(t *testing.T) {
	m := newSessionTestManager(t)
	stale := refreshableSession()
	relinked := stale
	relinked.AccessToken = "synthetic-browser-access"
	relinked.BrowserLinked = true
	relinked.Status = "active"
	if err := m.Store(relinked); err != nil {
		t.Fatal(err)
	}

	s := &Server{sessions: m}
	if _, _, err := s.refreshSessionWithLock(stale.UserID, &stale); !errors.Is(err, errSessionChanged) {
		t.Fatalf("err = %v, want errSessionChanged", err)
	}
	got, err := m.Get(stale.UserID)
	if err != nil || got == nil {
		t.Fatalf("Get = %v, %v", got, err)
	}
	if got.AccessToken != relinked.AccessToken || !got.BrowserLinked || got.Status != "active" {
		t.Fatalf("browser-linked session was touched: %+v", got.Status)
	}
}

func TestRefreshLockErrorReturnsWithoutPolling(t *testing.T) {
	m := newSessionTestManager(t)
	sess := refreshableSession()
	_ = m.Close()

	s := &Server{sessions: m}
	started := time.Now()
	_, _, err := s.refreshSessionWithLock(sess.UserID, &sess)
	if err == nil || errors.Is(err, errRefreshInProgress) {
		t.Fatalf("err = %v, want the lock error", err)
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("lock error took %v; it must not wait for another holder", elapsed)
	}
}

func TestRefreshFailureMessageIsSanitized(t *testing.T) {
	if got := refreshFailureMessage(errors.New("acquire session refresh lock: dial tcp 10.0.0.1:6379: refused")); got != "token refresh failed" {
		t.Fatalf("message = %q", got)
	}
	if got := refreshFailureMessage(errRefreshInProgress); got != "token refresh failed: "+errRefreshInProgress.Error() {
		t.Fatalf("message = %q", got)
	}
}
