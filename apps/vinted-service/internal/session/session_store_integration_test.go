package session

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// syntheticSessionStoreKey is a throwaway test key (hashed to 32 bytes), never a real one.
const syntheticSessionStoreKey = "synthetic-session-store-test-key"

func sessionStoreIntegrationManager(t *testing.T) (*Manager, *persistentStore) {
	t.Helper()
	databaseURL := os.Getenv("SESSION_STORE_INTEGRATION_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("SESSION_STORE_INTEGRATION_DATABASE_URL is not set")
	}
	store, err := newPersistentStore(databaseURL, syntheticSessionStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := checkoutTestManager(t)
	m.store = store
	m.cipher = store.cipher
	return m, store
}

func syntheticStoreMember(t *testing.T, store *persistentStore, banned bool) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	userID := fmt.Sprintf("session-store-test-%d", time.Now().UnixNano())
	query := `INSERT INTO "User" (id, role) VALUES ($1, 'free')`
	if banned {
		query = `INSERT INTO "User" (id, role, banned_at) VALUES ($1, 'free', NOW())`
	}
	if _, err := store.db.ExecContext(ctx, query, userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = store.db.Exec(`DELETE FROM vinted_sessions WHERE user_id = $1`, userID)
		_, _ = store.db.Exec(`DELETE FROM "User" WHERE id = $1`, userID)
	})
	return userID
}

func storeTestSession(userID, token string) VintedSession {
	return VintedSession{UserID: userID, VintedUserID: 42, Domain: "www.vinted.de", AccessToken: token, LinkedAt: "2026-01-01T00:00:00Z", Status: "active"}
}

func TestCachedSessionMigrationNeverOverwritesDurableSession(t *testing.T) {
	m, store := sessionStoreIntegrationManager(t)
	ctx := context.Background()
	userID := syntheticStoreMember(t, store, false)
	if err := store.Save(ctx, storeTestSession(userID, "synthetic-new")); err != nil {
		t.Fatal(err)
	}
	if err := m.cacheSession(storeTestSession(userID, "synthetic-old")); err != nil {
		t.Fatal(err)
	}

	m.migrateCachedSessionsToStore()

	got, err := store.Get(ctx, userID)
	if err != nil || got == nil {
		t.Fatalf("Get = %v, %v", got, err)
	}
	if got.AccessToken != "synthetic-new" {
		t.Fatal("stale cache entry overwrote the durable session")
	}
}

func TestCachedSessionMigrationInsertsMissingSession(t *testing.T) {
	m, store := sessionStoreIntegrationManager(t)
	userID := syntheticStoreMember(t, store, false)
	if err := m.cacheSession(storeTestSession(userID, "synthetic-cached")); err != nil {
		t.Fatal(err)
	}

	m.migrateCachedSessionsToStore()

	got, err := store.Get(context.Background(), userID)
	if err != nil || got == nil || got.AccessToken != "synthetic-cached" {
		t.Fatalf("cached session not migrated: present=%v err=%v", got != nil, err)
	}
}

func TestCachedSessionMigrationSkipsDisallowedMember(t *testing.T) {
	m, store := sessionStoreIntegrationManager(t)
	userID := syntheticStoreMember(t, store, true)
	if err := m.cacheSession(storeTestSession(userID, "synthetic-cached")); err != nil {
		t.Fatal(err)
	}

	m.migrateCachedSessionsToStore()

	got, err := store.Get(context.Background(), userID)
	if err != nil || got != nil {
		t.Fatalf("banned member's session migrated: present=%v err=%v", got != nil, err)
	}
}

func TestGetAllSessionsDoesNotWriteCache(t *testing.T) {
	m, store := sessionStoreIntegrationManager(t)
	userID := syntheticStoreMember(t, store, false)
	if err := store.Save(context.Background(), storeTestSession(userID, "synthetic-durable")); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetAllSessions(); err != nil {
		t.Fatal(err)
	}
	exists, err := m.redis.Exists(m.ctx, m.sessionKey(userID)).Result()
	if err != nil || exists != 0 {
		t.Fatalf("GetAllSessions wrote the cache: exists=%d err=%v", exists, err)
	}
}
