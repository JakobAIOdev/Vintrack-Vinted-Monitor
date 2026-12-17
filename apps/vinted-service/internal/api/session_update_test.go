package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vintrack-vinted/internal/session"
)

func updateTestSession(token string) session.VintedSession {
	return session.VintedSession{
		UserID: "synthetic-member", VintedUserID: 42, Domain: "www.vinted.de",
		AccessToken: token, LinkedAt: "2026-01-01T00:00:00Z", Status: "active",
	}
}

func TestSessionUpdateDoesNotOverwriteNewerSession(t *testing.T) {
	m := newSessionTestManager(t)
	stale := updateTestSession("synthetic-t1")
	if err := m.Store(stale); err != nil {
		t.Fatal(err)
	}
	if err := m.Store(updateTestSession("synthetic-t2")); err != nil {
		t.Fatal(err)
	}

	stale.Status = "degraded"
	s := &Server{sessions: m}
	if s.storeSessionUpdate(&stale) {
		t.Fatal("stale update was stored")
	}
	got, err := m.Get(stale.UserID)
	if err != nil || got == nil {
		t.Fatalf("Get = %v, %v", got, err)
	}
	if got.AccessToken != "synthetic-t2" || got.Status != "active" {
		t.Fatalf("newer session overwritten: token=%q status=%q", got.AccessToken, got.Status)
	}
}

func TestSessionUpdateDoesNotRecreateUnlinkedSession(t *testing.T) {
	m := newSessionTestManager(t)
	sess := updateTestSession("synthetic-t1")
	if err := m.Store(sess); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(sess.UserID); err != nil {
		t.Fatal(err)
	}

	sess.Status = "degraded"
	s := &Server{sessions: m}
	if s.storeSessionUpdate(&sess) {
		t.Fatal("update re-created an unlinked session")
	}
	if got, err := m.Get(sess.UserID); err != nil || got != nil {
		t.Fatalf("unlinked session came back: %v, %v", got, err)
	}
}

func TestUpdatePhoneNumberAndDomainStoreOnUnchangedSession(t *testing.T) {
	m := newSessionTestManager(t)
	if err := m.Store(updateTestSession("synthetic-t1")); err != nil {
		t.Fatal(err)
	}
	s := &Server{sessions: m}

	req := httptest.NewRequest(http.MethodPost, "/api/account/phone", strings.NewReader(`{"phone_number":" +490000000 "}`))
	req.Header.Set("X-User-ID", "synthetic-member")
	rec := httptest.NewRecorder()
	s.handleUpdatePhoneNumber(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("phone status = %d (%s)", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/account/domain", strings.NewReader(`{"domain":"www.vinted.fr"}`))
	req.Header.Set("X-User-ID", "synthetic-member")
	rec = httptest.NewRecorder()
	s.handleUpdateDomain(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("domain status = %d (%s)", rec.Code, rec.Body.String())
	}

	got, err := m.Get("synthetic-member")
	if err != nil || got == nil {
		t.Fatalf("Get = %v, %v", got, err)
	}
	if got.PhoneNumber != "+490000000" || got.Domain != "www.vinted.fr" || got.AccessToken != "synthetic-t1" {
		t.Fatalf("fields not stored: domain=%q phone set=%v", got.Domain, got.PhoneNumber != "")
	}
}

func TestBrowserLinkStillValidAfterRevocation(t *testing.T) {
	m := newSessionTestManager(t)
	link, err := m.CreateBrowserLink("synthetic-member", browserLinkTTL)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{sessions: m}
	if !s.browserLinkStillValid(link.Token) {
		t.Fatal("fresh browser link reported as revoked")
	}
	if err := m.DeleteBrowserLink("synthetic-member"); err != nil {
		t.Fatal(err)
	}
	if s.browserLinkStillValid(link.Token) {
		t.Fatal("revoked browser link reported as valid")
	}
}
