package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

type VintedSession struct {
	UserID          string `json:"user_id"`
	VintedUserID    int64  `json:"vinted_user_id"`
	VintedName      string `json:"vinted_name"`
	AccessToken     string `json:"access_token"`
	RefreshToken    string `json:"refresh_token,omitempty"`
	CookieHeader    string `json:"cookie_header,omitempty"`
	CsrfToken       string `json:"csrf_token,omitempty"`
	AnonID          string `json:"anon_id,omitempty"`
	WarmedAt        string `json:"warmed_at,omitempty"`
	UserAgent       string `json:"user_agent,omitempty"`
	PhoneNumber     string `json:"phone_number,omitempty"`
	BrowserLinked   bool   `json:"browser_linked,omitempty"`
	LastBrowserSync string `json:"last_browser_sync,omitempty"`
	Domain          string `json:"domain"`
	Status          string `json:"status"`
	LinkedAt        string `json:"linked_at"`
	LastCheck       string `json:"last_check"`
	LastRefreshAt   string `json:"last_refresh_at,omitempty"`
	LastValidAt     string `json:"last_valid_at,omitempty"`
	InvalidReason   string `json:"invalid_reason,omitempty"`
}

type CheckoutLink struct {
	ItemID                int64  `json:"item_id"`
	SellerID              int64  `json:"seller_id"`
	TransactionID         int64  `json:"transaction_id"`
	PurchaseID            string `json:"purchase_id,omitempty"`
	CheckoutURL           string `json:"checkout_url,omitempty"`
	PaymentURL            string `json:"payment_url,omitempty"`
	Domain                string `json:"domain,omitempty"`
	Status                string `json:"status"`
	CreatedAt             string `json:"created_at"`
	PreferencesKey        string `json:"preferences_key,omitempty"`
	AutoCheckoutReason    string `json:"auto_checkout_reason,omitempty"`
	ServerContextRejected bool   `json:"server_context_rejected,omitempty"`
	// RateLimited reports a 429 from Vinted during this run. It is a signal
	// for the caller only and is never stored or returned.
	RateLimited bool `json:"-"`
}

type BrowserSyncRequest struct {
	Code        string `json:"code"`
	UserID      string `json:"user_id"`
	Status      string `json:"status"`
	Domain      string `json:"domain,omitempty"`
	VintedName  string `json:"vinted_name,omitempty"`
	VintedID    int64  `json:"vinted_id,omitempty"`
	Error       string `json:"error,omitempty"`
	CreatedAt   string `json:"created_at"`
	ExpiresAt   string `json:"expires_at"`
	CompletedAt string `json:"completed_at,omitempty"`
}

type BrowserLink struct {
	Token      string `json:"token"`
	UserID     string `json:"user_id"`
	CreatedAt  string `json:"created_at"`
	ExpiresAt  string `json:"expires_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	Persistent bool   `json:"persistent,omitempty"`
}

type Manager struct {
	redis               *redis.Client
	ctx                 context.Context
	store               *persistentStore
	cipher              *tokenCipher
	checkoutClaimsReady atomic.Bool
}

func NewManager(redisAddr, redisPassword, databaseURL, encryptionKey string) (*Manager, error) {
	client := redis.NewClient(&redis.Options{
		Addr:         redisAddr,
		Password:     redisPassword,
		DB:           0,
		PoolSize:     10,
		MinIdleConns: 2,
		MaxRetries:   3,
		DialTimeout:  5 * time.Second,
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 3 * time.Second,
	})

	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis ping: %w", err)
	}

	log.Printf("Session manager connected to Redis: %s", redisAddr)

	var store *persistentStore
	if databaseURL != "" {
		var err error
		store, err = newPersistentStore(databaseURL, encryptionKey)
		if err != nil {
			_ = client.Close()
			return nil, err
		}
		log.Printf("Session manager connected to PostgreSQL durable session store")
	} else {
		log.Printf("Session manager running without durable PostgreSQL session store")
	}

	manager := &Manager{redis: client, ctx: ctx, store: store}
	// Short-lived Redis handoffs use the same key as durable session rows.
	if store != nil {
		manager.cipher = store.cipher
	} else if encryptionKey != "" {
		manager.cipher, _ = newTokenCipher(encryptionKey)
	}
	if manager.store != nil {
		manager.migrateCachedSessionsToStore()
		if err := manager.migrateCheckoutPaymentClaims(); err != nil {
			log.Printf("[checkout] durable payment migration unavailable; automatic payment disabled")
		}
	}

	return manager, nil
}

func (m *Manager) FeatureAccess(userID string, feature string) (FeatureAccess, error) {
	if m.store == nil {
		return FeatureAccess{Reason: "disabled"}, nil
	}
	return m.store.FeatureAccess(m.ctx, userID, feature)
}

// Check durable membership even when the session or browser token is cached.
func (m *Manager) UserAllowed(userID string) (bool, error) {
	if m.store == nil {
		return true, nil
	}
	return m.store.UserAllowed(m.ctx, userID)
}

func (m *Manager) CheckoutConsentAccepted(userID string) (bool, error) {
	if m.store == nil {
		return false, fmt.Errorf("checkout consent storage unavailable")
	}
	return m.store.CheckoutConsentAccepted(m.ctx, userID)
}

func (m *Manager) Close() error {
	if m.store != nil {
		_ = m.store.Close()
	}
	return m.redis.Close()
}

func (m *Manager) sessionKey(userID string) string {
	return fmt.Sprintf("vinted:session:%s", userID)
}

// migrateCachedSessionsToStore copies sessions that only exist in the legacy
// Redis cache into PostgreSQL. It only inserts: a cache entry can be up to a
// week old, so it must never overwrite a newer durable row, and it skips
// members who are no longer allowed.
func (m *Manager) migrateCachedSessionsToStore() {
	migrated := 0
	var cursor uint64
	for {
		keys, next, err := m.redis.Scan(m.ctx, cursor, "vinted:session:*", 500).Result()
		if err != nil {
			log.Printf("[session] failed to scan Redis sessions for durable migration: %v", err)
			return
		}
		if len(keys) > 0 {
			migrated += m.migrateCachedSessionKeys(keys)
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	if migrated > 0 {
		log.Printf("[session] migrated %d cached Vinted session(s) to PostgreSQL", migrated)
	}
}

func (m *Manager) migrateCachedSessionKeys(keys []string) int {
	values, err := m.redis.MGet(m.ctx, keys...).Result()
	if err != nil {
		log.Printf("[session] failed to read Redis sessions for durable migration: %v", err)
		return 0
	}

	migrated := 0
	for _, val := range values {
		s, ok := val.(string)
		if !ok || s == "" {
			continue
		}

		var sess VintedSession
		if err := json.Unmarshal([]byte(s), &sess); err != nil || sess.UserID == "" || sess.AccessToken == "" {
			continue
		}
		allowed, err := m.store.UserAllowed(m.ctx, sess.UserID)
		if err != nil {
			log.Printf("[session] failed to check member for cached session migration of user %s: %v", sess.UserID, err)
			continue
		}
		if !allowed {
			continue
		}
		inserted, err := m.store.SaveIfAbsent(m.ctx, sess)
		if err != nil {
			log.Printf("[session] failed to migrate cached session for user %s: %v", sess.UserID, err)
			continue
		}
		if inserted {
			migrated++
		}
	}
	return migrated
}

func (m *Manager) Store(sess VintedSession) error {
	allowed, err := m.UserAllowed(sess.UserID)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("member access denied")
	}
	if m.store != nil {
		if err := m.store.Save(m.ctx, sess); err != nil {
			return err
		}
	}

	if err := m.cacheSession(sess); err != nil {
		if m.store != nil {
			// PostgreSQL now holds the new session; drop the stale cache entry
			// so Get falls through to it instead of serving the old one.
			_ = m.redis.Del(m.ctx, m.sessionKey(sess.UserID)).Err()
		}
		return err
	}
	return nil
}

// StoreIfCurrent writes updated only while the stored session is still the one
// the caller started from. A session is written as a whole, so a write based on
// an older read would otherwise undo a token the member synced in the meantime
// or bring back an account they have just unlinked.
//
// The check and the write are separate steps; this narrows the window from the
// duration of the caller's work to the time between them.
func (m *Manager) StoreIfCurrent(before VintedSession, updated VintedSession) (bool, error) {
	latest, err := m.Get(before.UserID)
	if err != nil {
		return false, err
	}
	if latest == nil || latest.AccessToken != before.AccessToken || latest.LinkedAt != before.LinkedAt {
		return false, nil
	}
	return true, m.Store(updated)
}

func (m *Manager) Get(userID string) (*VintedSession, error) {
	allowed, err := m.UserAllowed(userID)
	if err != nil || !allowed {
		return nil, err
	}
	sess, err := m.getCached(userID)
	if err != nil {
		return nil, err
	}
	if sess != nil {
		return sess, nil
	}

	if m.store == nil {
		return nil, nil
	}

	sess, err = m.store.Get(m.ctx, userID)
	if err != nil || sess == nil {
		return sess, err
	}
	if err := m.cacheSession(*sess); err != nil {
		log.Printf("[session] failed to repopulate Redis cache for user %s: %v", userID, err)
	}
	return sess, nil
}

func (m *Manager) getCached(userID string) (*VintedSession, error) {
	data, err := m.redis.Get(m.ctx, m.sessionKey(userID)).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sess VintedSession
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, err
	}
	return &sess, nil
}

func (m *Manager) cacheSession(sess VintedSession) error {
	data, err := json.Marshal(sess)
	if err != nil {
		return fmt.Errorf("marshal session: %w", err)
	}
	return m.redis.Set(m.ctx, m.sessionKey(sess.UserID), data, 7*24*time.Hour).Err()
}

func (m *Manager) refreshLockKey(userID string) string {
	return fmt.Sprintf("vinted:session-refresh-lock:%s", userID)
}

func (m *Manager) AcquireRefreshLock(userID string, ttl time.Duration) (string, bool, error) {
	token, err := m.newBrowserSyncCode()
	if err != nil {
		return "", false, err
	}
	ok, err := m.redis.SetNX(m.ctx, m.refreshLockKey(userID), token, ttl).Result()
	return token, ok, err
}

func (m *Manager) ReleaseRefreshLock(userID, token string) error {
	const script = `
if redis.call("get", KEYS[1]) == ARGV[1] then
  return redis.call("del", KEYS[1])
end
return 0
`
	return m.redis.Eval(m.ctx, script, []string{m.refreshLockKey(userID)}, token).Err()
}

func (m *Manager) extensionSyncBudgetKey(userID string) string {
	return fmt.Sprintf("vinted:extension-sync:validations:%s", userID)
}

func (m *Manager) extensionSyncPauseKey(userID string) string {
	return fmt.Sprintf("vinted:extension-sync:pause:%s", userID)
}

func (m *Manager) extensionSyncStrikesKey(userID string) string {
	return fmt.Sprintf("vinted:extension-sync:strikes:%s", userID)
}

// ClaimExtensionSyncValidation counts one validation of a browser session
// against the member's budget of limit per window. It returns false and the
// time until the window ends once the budget is used up.
func (m *Manager) ClaimExtensionSyncValidation(userID string, limit int64, window time.Duration) (bool, time.Duration, error) {
	const script = `
local used = redis.call("incr", KEYS[1])
local ttl = redis.call("pttl", KEYS[1])
if used == 1 or ttl < 0 then
  redis.call("pexpire", KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {used, ttl}
`
	reply, err := m.redis.Eval(m.ctx, script, []string{m.extensionSyncBudgetKey(userID)}, window.Milliseconds()).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	if len(reply) != 2 {
		return false, 0, fmt.Errorf("unexpected extension sync budget reply")
	}
	return reply[0] <= limit, time.Duration(reply[1]) * time.Millisecond, nil
}

// PauseExtensionSync stops validations for the member after Vinted did not
// answer one, and returns the pause. It starts at base and doubles with every
// further pause until a validation succeeds, up to longest.
func (m *Manager) PauseExtensionSync(userID, reason string, base, longest time.Duration) (time.Duration, error) {
	strikesKey := m.extensionSyncStrikesKey(userID)
	strikes, err := m.redis.Incr(m.ctx, strikesKey).Result()
	if err != nil {
		return 0, err
	}
	if err := m.redis.Expire(m.ctx, strikesKey, 2*longest).Err(); err != nil {
		return 0, err
	}
	pause := base
	for i := int64(1); i < strikes && pause < longest; i++ {
		pause *= 2
	}
	if pause > longest {
		pause = longest
	}
	if err := m.redis.Set(m.ctx, m.extensionSyncPauseKey(userID), reason, pause).Err(); err != nil {
		return 0, err
	}
	return pause, nil
}

// ExtensionSyncPause returns the reason and remaining time of the member's
// current pause. The remaining time is zero when there is none.
func (m *Manager) ExtensionSyncPause(userID string) (string, time.Duration, error) {
	key := m.extensionSyncPauseKey(userID)
	pipe := m.redis.Pipeline()
	reason := pipe.Get(m.ctx, key)
	remaining := pipe.PTTL(m.ctx, key)
	if _, err := pipe.Exec(m.ctx); err != nil && err != redis.Nil {
		return "", 0, err
	}
	if reason.Err() == redis.Nil || remaining.Val() <= 0 {
		return "", 0, nil
	}
	return reason.Val(), remaining.Val(), nil
}

// ClearExtensionSyncPause forgets earlier pauses after Vinted answered.
func (m *Manager) ClearExtensionSyncPause(userID string) error {
	return m.redis.Del(m.ctx, m.extensionSyncPauseKey(userID), m.extensionSyncStrikesKey(userID)).Err()
}

// Delete removes the cached and the durable session. The cache key is removed
// first so a failed Redis call cannot leave a cache entry that outlives the
// durable row, and again afterwards in case a concurrent Get repopulated it
// from PostgreSQL in between.
func (m *Manager) Delete(userID string) error {
	key := m.sessionKey(userID)
	if err := m.redis.Del(m.ctx, key).Err(); err != nil {
		return err
	}
	if m.store != nil {
		if err := m.store.Delete(m.ctx, userID); err != nil {
			return err
		}
	}
	return m.redis.Del(m.ctx, key).Err()
}

func (m *Manager) GetAllSessions() ([]VintedSession, error) {
	if m.store != nil {
		// The list is a snapshot; it is not written back to the cache, where it
		// could overwrite a newer session stored concurrently. Get repopulates
		// the cache on a miss.
		return m.store.List(m.ctx)
	}

	keys, err := m.redis.Keys(m.ctx, "vinted:session:*").Result()
	if err != nil {
		return nil, err
	}

	if len(keys) == 0 {
		return []VintedSession{}, nil
	}

	values, err := m.redis.MGet(m.ctx, keys...).Result()
	if err != nil {
		return nil, err
	}

	sessions := make([]VintedSession, 0, len(values))
	for _, val := range values {
		if val == nil {
			continue
		}

		s, ok := val.(string)
		if !ok {
			continue
		}

		var sess VintedSession
		if err := json.Unmarshal([]byte(s), &sess); err != nil {
			continue
		}
		sessions = append(sessions, sess)
	}
	return sessions, nil
}

func (m *Manager) likesKey(userID string) string {
	return fmt.Sprintf("vinted:likes:%s", userID)
}

func (m *Manager) AddLike(userID string, itemID int64) error {
	return m.redis.SAdd(m.ctx, m.likesKey(userID), itemID).Err()
}

func (m *Manager) RemoveLike(userID string, itemID int64) error {
	return m.redis.SRem(m.ctx, m.likesKey(userID), itemID).Err()
}

func (m *Manager) GetLikes(userID string) ([]int64, error) {
	vals, err := m.redis.SMembers(m.ctx, m.likesKey(userID)).Result()
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(vals))
	for _, v := range vals {
		var id int64
		if _, err := fmt.Sscanf(v, "%d", &id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (m *Manager) DeleteLikes(userID string) error {
	return m.redis.Del(m.ctx, m.likesKey(userID)).Err()
}

func (m *Manager) checkoutLinksKey(userID string) string {
	return fmt.Sprintf("vinted:checkout-links:%s", userID)
}

func (m *Manager) AddCheckoutLink(userID string, link CheckoutLink) error {
	data, err := json.Marshal(link)
	if err != nil {
		return fmt.Errorf("marshal checkout link: %w", err)
	}

	pipe := m.redis.TxPipeline()
	pipe.LPush(m.ctx, m.checkoutLinksKey(userID), data)
	pipe.LTrim(m.ctx, m.checkoutLinksKey(userID), 0, 99)
	_, err = pipe.Exec(m.ctx)
	return err
}

func (m *Manager) GetCheckoutLinks(userID string) ([]CheckoutLink, error) {
	values, err := m.redis.LRange(m.ctx, m.checkoutLinksKey(userID), 0, 99).Result()
	if err != nil {
		return nil, err
	}

	links := make([]CheckoutLink, 0, len(values))
	for _, value := range values {
		var link CheckoutLink
		if err := json.Unmarshal([]byte(value), &link); err != nil {
			continue
		}
		links = append(links, link)
	}
	return links, nil
}

func (m *Manager) DeleteCheckoutLinks(userID string) error {
	return m.redis.Del(m.ctx, m.checkoutLinksKey(userID)).Err()
}

func (m *Manager) browserSyncKey(code string) string {
	return fmt.Sprintf("vinted:browser-sync:%s", code)
}

func (m *Manager) newBrowserSyncCode() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate browser sync code: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func (m *Manager) CreateBrowserSyncRequest(userID string, ttl time.Duration) (*BrowserSyncRequest, error) {
	code, err := m.newBrowserSyncCode()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	req := BrowserSyncRequest{
		Code:      code,
		UserID:    userID,
		Status:    "pending",
		CreatedAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(ttl).Format(time.RFC3339),
	}

	if err := m.StoreBrowserSyncRequest(req); err != nil {
		return nil, err
	}

	return &req, nil
}

func (m *Manager) StoreBrowserSyncRequest(req BrowserSyncRequest) error {
	expiresAt, err := time.Parse(time.RFC3339, req.ExpiresAt)
	if err != nil {
		return fmt.Errorf("parse browser sync expiry: %w", err)
	}

	ttl := time.Until(expiresAt)
	if ttl <= 0 {
		return fmt.Errorf("browser sync request expired")
	}

	data, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal browser sync request: %w", err)
	}

	return m.redis.Set(m.ctx, m.browserSyncKey(req.Code), data, ttl).Err()
}

func (m *Manager) browserSyncClaimKey(code string) string {
	return fmt.Sprintf("vinted:browser-sync-claim:%s", code)
}

// ClaimBrowserSyncRequest reserves a browser-sync code for one completion. It
// returns false when another completion holds or has used the code.
func (m *Manager) ClaimBrowserSyncRequest(code string, ttl time.Duration) (bool, error) {
	return m.redis.SetNX(m.ctx, m.browserSyncClaimKey(code), "1", ttl).Result()
}

// ReleaseBrowserSyncClaim frees a code after a completion that did not link
// the session, so the member can retry with the same code.
func (m *Manager) ReleaseBrowserSyncClaim(code string) error {
	return m.redis.Del(m.ctx, m.browserSyncClaimKey(code)).Err()
}

func (m *Manager) GetBrowserSyncRequest(code string) (*BrowserSyncRequest, error) {
	data, err := m.redis.Get(m.ctx, m.browserSyncKey(code)).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var req BrowserSyncRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, err
	}
	allowed, err := m.UserAllowed(req.UserID)
	if err != nil || !allowed {
		return nil, err
	}

	return &req, nil
}

func (m *Manager) browserLinkTokenKey(token string) string {
	return fmt.Sprintf("vinted:browser-link:token:%s", token)
}

func (m *Manager) browserLinkUserKey(userID string) string {
	return fmt.Sprintf("vinted:browser-link:user:%s", userID)
}

func browserLinkTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) CreateBrowserLink(userID string, ttl time.Duration) (*BrowserLink, error) {
	existingToken, err := m.redis.Get(m.ctx, m.browserLinkUserKey(userID)).Result()
	if err != nil && err != redis.Nil {
		return nil, err
	}
	if existingToken != "" {
		_ = m.redis.Del(m.ctx, m.browserLinkTokenKey(existingToken)).Err()
	}

	token, err := m.newBrowserSyncCode()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	link := BrowserLink{
		Token:      token,
		UserID:     userID,
		CreatedAt:  now.Format(time.RFC3339),
		ExpiresAt:  now.Add(ttl).Format(time.RFC3339),
		Persistent: m.store != nil,
	}

	if err := m.StoreBrowserLink(link); err != nil {
		return nil, err
	}

	return &link, nil
}

func (m *Manager) StoreBrowserLink(link BrowserLink) error {
	if m.store != nil {
		link.Persistent = true
		if err := m.store.SaveBrowserLink(m.ctx, browserLinkTokenHash(link.Token), link); err != nil {
			return err
		}
	}
	return m.cacheBrowserLink(link)
}

func (m *Manager) cacheBrowserLink(link BrowserLink) error {
	expiresAt, err := time.Parse(time.RFC3339, link.ExpiresAt)
	if err != nil {
		return fmt.Errorf("parse browser link expiry: %w", err)
	}

	ttl := time.Until(expiresAt)
	if ttl <= 0 {
		return fmt.Errorf("browser link expired")
	}

	data, err := json.Marshal(link)
	if err != nil {
		return fmt.Errorf("marshal browser link: %w", err)
	}

	pipe := m.redis.TxPipeline()
	pipe.Set(m.ctx, m.browserLinkTokenKey(link.Token), data, ttl)
	pipe.Set(m.ctx, m.browserLinkUserKey(link.UserID), link.Token, ttl)
	_, err = pipe.Exec(m.ctx)
	return err
}

func (m *Manager) GetBrowserLinkByToken(token string) (*BrowserLink, error) {
	// Durable revocation wins over a Redis entry, including after unbanning.
	if m.store != nil {
		link, err := m.store.GetBrowserLinkByTokenHash(m.ctx, browserLinkTokenHash(token))
		if err != nil || link == nil {
			return nil, err
		}
		allowed, err := m.UserAllowed(link.UserID)
		if err != nil || !allowed {
			return nil, err
		}
		link.Token = token
		link.ExpiresAt = time.Now().UTC().Add(180 * 24 * time.Hour).Format(time.RFC3339)
		return link, nil
	}
	data, err := m.redis.Get(m.ctx, m.browserLinkTokenKey(token)).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var link BrowserLink
	if err := json.Unmarshal(data, &link); err != nil {
		return nil, err
	}
	return &link, nil
}

func (m *Manager) TouchBrowserLink(token string) error {
	link, err := m.GetBrowserLinkByToken(token)
	if err != nil || link == nil {
		return err
	}

	now := time.Now().UTC()
	link.LastUsedAt = time.Now().UTC().Format(time.RFC3339)
	link.ExpiresAt = now.Add(180 * 24 * time.Hour).Format(time.RFC3339)
	return m.StoreBrowserLink(*link)
}

func (m *Manager) HasBrowserLink(userID string) (bool, error) {
	if m.store != nil {
		exists, err := m.store.HasBrowserLink(m.ctx, userID)
		if err != nil || exists {
			return exists, err
		}
	}
	exists, err := m.redis.Exists(m.ctx, m.browserLinkUserKey(userID)).Result()
	return exists > 0, err
}

func (m *Manager) DeleteBrowserLink(userID string) error {
	token, err := m.redis.Get(m.ctx, m.browserLinkUserKey(userID)).Result()
	if err != nil && err != redis.Nil {
		return err
	}

	if m.store != nil {
		if err := m.store.DeleteBrowserLink(m.ctx, userID); err != nil {
			return err
		}
	}

	keys := []string{m.browserLinkUserKey(userID)}
	if token != "" {
		keys = append(keys, m.browserLinkTokenKey(token))
	}
	return m.redis.Del(m.ctx, keys...).Err()
}

// KeepAliveOutcome is what one keep-alive validation learned about a session.
type KeepAliveOutcome int

const (
	// KeepAliveValid: Vinted accepted the session.
	KeepAliveValid KeepAliveOutcome = iota
	// KeepAliveStored: the validator replaced the session itself, for example
	// after a token refresh. The stored record must be left alone.
	KeepAliveStored
	// KeepAliveTransient: the check could not be completed and may be retried.
	KeepAliveTransient
	// KeepAliveDeferred: Vinted asked for fewer requests. Nothing is learned
	// about the session and it is not retried in this round.
	KeepAliveDeferred
	// KeepAliveRejected: Vinted rejected the credentials. Retrying the same
	// credentials cannot succeed.
	KeepAliveRejected
	// KeepAliveNeedsBrowserSync: a browser-linked session can only be renewed
	// by the extension.
	KeepAliveNeedsBrowserSync
	// KeepAliveFailed: the check failed in a way that must not be repeated in
	// this round. The session is marked degraded and looked at again next
	// round.
	KeepAliveFailed
)

const keepAliveAttempts = 3

// KeepAliveStaleAfter is how long a degraded session may go without a
// successful validation before keep-alive stops checking it. Past that point
// every round has failed for a day; repeating the attempt only sends more
// requests to Vinted from this server. The member renews the session instead.
const KeepAliveStaleAfter = 24 * time.Hour

// keepAliveStaleReason marks a session that keep-alive stopped checking
// because it stayed degraded for longer than KeepAliveStaleAfter.
const keepAliveStaleReason = "keep_alive_stale"

// keepAliveLastValid is when the session was last known to work: its
// LastValidAt, or, when that is missing or unreadable, the latest of its
// refresh, browser sync and link times.
func keepAliveLastValid(sess *VintedSession) (time.Time, bool) {
	if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(sess.LastValidAt)); err == nil {
		return parsed, true
	}
	var latest time.Time
	found := false
	for _, raw := range []string{sess.LastRefreshAt, sess.LastBrowserSync, sess.LinkedAt} {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		if !found || parsed.After(latest) {
			latest, found = parsed, true
		}
	}
	return latest, found
}

// keepAliveStale reports a degraded session that has not been valid for
// longer than KeepAliveStaleAfter. A session without any readable time is
// not treated as stale.
func keepAliveStale(sess *VintedSession, now time.Time) bool {
	if sess.Status != "degraded" {
		return false
	}
	lastValid, ok := keepAliveLastValid(sess)
	return ok && now.Sub(lastValid) > KeepAliveStaleAfter
}

func (m *Manager) StartKeepAlive(validateFn func(sess *VintedSession) KeepAliveOutcome) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()

	for range ticker.C {
		m.RunKeepAlive(validateFn, 5*time.Second)
	}
}

// RunKeepAlive performs one keep-alive round over every linked session.
func (m *Manager) RunKeepAlive(validateFn func(sess *VintedSession) KeepAliveOutcome, retryDelay time.Duration) {
	sessions, err := m.GetAllSessions()
	if err != nil {
		log.Printf("[keep-alive] error fetching sessions: %v", err)
		return
	}

	checked, retired := 0, 0
	for _, listed := range sessions {
		// The list is a snapshot and earlier sessions can take a long time. By
		// the time this one is reached the member may have synced a new token
		// or unlinked the account, so it is read again before use.
		current, err := m.Get(listed.UserID)
		if err != nil || current == nil {
			continue
		}
		if current.Status != "active" && current.Status != "degraded" {
			continue
		}
		if keepAliveStale(current, time.Now()) {
			// Whatever this round would answer, including a rate limit, the
			// session has not worked for a day. It is moved to the status the
			// member must act on, without another request to Vinted, and is
			// excluded from later rounds.
			m.retireStaleKeepAliveSession(current)
			retired++
			continue
		}
		checked++

		outcome := KeepAliveTransient
		for attempt := 1; attempt <= keepAliveAttempts; attempt++ {
			candidate := *current
			outcome = validateFn(&candidate)
			if outcome != KeepAliveTransient {
				break
			}
			if attempt < keepAliveAttempts {
				log.Printf("[keep-alive] validation attempt %d/%d failed for user %s, retrying...", attempt, keepAliveAttempts, current.UserID)
				time.Sleep(retryDelay)
			}
		}

		updated := *current
		now := time.Now().UTC().Format(time.RFC3339)
		switch outcome {
		case KeepAliveStored, KeepAliveDeferred:
			continue
		case KeepAliveValid:
			updated.LastCheck = now
			updated.LastValidAt = now
			updated.Status = "active"
			updated.InvalidReason = ""
		case KeepAliveRejected:
			// Repeating rejected credentials every round cannot succeed; the
			// member has to renew the session. These statuses are excluded
			// from later rounds.
			updated.LastCheck = now
			if current.BrowserLinked {
				log.Printf("[keep-alive] credentials rejected for browser-linked user %s; needs a browser sync", current.UserID)
				updated.Status = "needs_browser_sync"
				updated.InvalidReason = "browser_session_validation_failed"
			} else {
				log.Printf("[keep-alive] credentials rejected for user %s; needs re-authentication", current.UserID)
				updated.Status = "needs_browser_reauth"
				updated.InvalidReason = "keep_alive_credentials_rejected"
			}
		case KeepAliveNeedsBrowserSync:
			log.Printf("[keep-alive] session for user %s needs a browser sync", current.UserID)
			updated.LastCheck = now
			updated.Status = "needs_browser_sync"
			updated.InvalidReason = "browser_session_validation_failed"
		default:
			log.Printf("[keep-alive] session degraded for user %s (@%s)", current.UserID, current.VintedName)
			updated.LastCheck = now
			updated.Status = "degraded"
			updated.InvalidReason = "keep_alive_validation_failed"
		}
		stored, err := m.StoreIfCurrent(*current, updated)
		if err != nil {
			log.Printf("[keep-alive] failed to update session for %s: %v", current.UserID, err)
		} else if !stored {
			log.Printf("[keep-alive] session for user %s changed during validation; result discarded", current.UserID)
		}
	}

	log.Printf("[keep-alive] checked %d sessions, stopped checking %d stale sessions", checked, retired)
}

func (m *Manager) retireStaleKeepAliveSession(current *VintedSession) {
	updated := *current
	updated.LastCheck = time.Now().UTC().Format(time.RFC3339)
	updated.InvalidReason = keepAliveStaleReason
	if current.BrowserLinked {
		updated.Status = "needs_browser_sync"
	} else {
		updated.Status = "needs_browser_reauth"
	}
	log.Printf("[keep-alive] session for user %s not valid for over %s; stopped checking, status %s", current.UserID, KeepAliveStaleAfter, updated.Status)
	stored, err := m.StoreIfCurrent(*current, updated)
	if err != nil {
		log.Printf("[keep-alive] failed to update session for %s: %v", current.UserID, err)
	} else if !stored {
		log.Printf("[keep-alive] session for user %s changed during the stale check; result discarded", current.UserID)
	}
}
