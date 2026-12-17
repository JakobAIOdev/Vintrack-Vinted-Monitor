package session

import "testing"

func TestDeleteRemovesCachedSession(t *testing.T) {
	m := checkoutTestManager(t)
	sess := VintedSession{UserID: "synthetic-member", Domain: "www.vinted.de", AccessToken: "synthetic-access", LinkedAt: "2026-01-01T00:00:00Z"}
	if err := m.Store(sess); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(sess.UserID); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Get(sess.UserID); err != nil || got != nil {
		t.Fatalf("Get after Delete = %v, %v", got, err)
	}
	exists, err := m.redis.Exists(m.ctx, m.sessionKey(sess.UserID)).Result()
	if err != nil || exists != 0 {
		t.Fatalf("cache key still present: exists=%d err=%v", exists, err)
	}
}
