package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"vintrack-vinted/internal/session"
	"vintrack-vinted/internal/vinted"
)

type Server struct {
	sessions   *session.Manager
	listenAddr string
	httpServer *http.Server
	// Request checkout always runs through the member's proxy. Tests replace
	// the constructor with a synthetic transport; nil means the real one.
	newCheckoutClient func(*session.VintedSession, string) (*vinted.Client, error)
	// Development only: request checkout connects from this host instead of
	// the member's proxy group. Never enabled by default.
	checkoutDevDirect bool
	// Extension sync validates the browser session with this client. Tests
	// replace it with a synthetic transport; nil means the real one.
	newExtensionSyncClient func(*session.VintedSession) (*vinted.Client, error)
}

// AllowDirectCheckoutForDevelopment makes request checkout skip the member's
// proxy group and connect from this host. It exists for a single developer
// whose service runs on the same network as their browser.
func (s *Server) AllowDirectCheckoutForDevelopment() {
	s.checkoutDevDirect = true
}

func NewServer(sessions *session.Manager, addr string) *Server {
	return &Server{sessions: sessions, listenAddr: addr}
}

const browserSyncTTL = 10 * time.Minute
const browserLinkTTL = 180 * 24 * time.Hour
const proactiveRefreshWindow = 15 * time.Minute

// refreshLockTTL must exceed the worst case under the lock (two warmups, the
// refresh request and the durable write) so a second refresh cannot replay the
// same single-use refresh token while the first is still running.
const refreshLockTTL = 2 * time.Minute

// refreshWaitInterval is how long a caller waits between checks while another
// request holds the refresh lock. Tests shorten it.
var refreshWaitInterval = 500 * time.Millisecond

var (
	errRefreshInProgress = errors.New("session refresh is already in progress")
	errSessionChanged    = errors.New("linked session changed during refresh")
)

// maxRequestBodyBytes bounds every JSON request body the service decodes.
const maxRequestBodyBytes = 64 * 1024

func (s *Server) Start() error {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/account/link", s.handleLink)
	mux.HandleFunc("POST /api/account/browser-sync/start", s.handleBrowserSyncStart)
	mux.HandleFunc("GET /api/account/browser-sync/status", s.handleBrowserSyncStatus)
	mux.HandleFunc("POST /api/account/browser-sync/complete", s.handleBrowserSyncComplete)
	mux.HandleFunc("POST /api/account/browser-link/create", s.handleBrowserLinkCreate)
	mux.HandleFunc("POST /api/account/extension-sync/complete", s.handleExtensionSyncComplete)
	mux.HandleFunc("POST /api/account/phone", s.handleUpdatePhoneNumber)
	mux.HandleFunc("POST /api/account/domain", s.handleUpdateDomain)
	mux.HandleFunc("DELETE /api/account/unlink", s.handleUnlink)
	mux.HandleFunc("GET /api/account/status", s.handleStatus)
	mux.HandleFunc("GET /api/account/info", s.handleInfo)

	mux.HandleFunc("POST /api/items/like", s.handleLike)
	mux.HandleFunc("POST /api/items/unlike", s.handleUnlike)
	mux.HandleFunc("POST /api/items/buy", s.handleOneClickBuy)
	mux.HandleFunc("POST /api/items/checkout/prepare", s.handlePrepareCheckout)
	mux.HandleFunc("POST /api/items/buy/warm", s.handleBuyWarm)
	mux.HandleFunc("GET /api/items/checkout-links", s.handleCheckoutLinks)
	mux.HandleFunc("POST /api/items/checkout-links", s.handleStoreCheckoutLink)
	mux.HandleFunc("GET /api/items/liked", s.handleLikedItems)
	mux.HandleFunc("GET /api/items/favorites", s.handleFavorites)
	mux.HandleFunc("GET /api/items/wardrobe", s.handleWardrobe)
	mux.HandleFunc("GET /api/items/relist", s.handleRelistList)
	mux.HandleFunc("POST /api/items/relist", s.handleRelistStart)
	mux.HandleFunc("POST /api/items/relist/{id}/retry", s.handleRelistRetry)
	mux.HandleFunc("DELETE /api/items/relist/{id}", s.handleRelistDiscard)
	mux.HandleFunc("POST /api/items/relist/{id}/browser/claim", s.handleRelistBrowserClaim)
	mux.HandleFunc("POST /api/items/relist/{id}/browser/report", s.handleRelistBrowserReport)
	mux.HandleFunc("GET /api/catalog/brands", s.handleBrandSearch)
	mux.HandleFunc("POST /api/catalog/brands/resolve", s.handleBrandResolve)
	mux.HandleFunc("GET /api/catalog/platforms", s.handlePlatformSearch)

	mux.HandleFunc("GET /api/messages/inbox", s.handleInbox)
	mux.HandleFunc("GET /api/notifications", s.handleNotifications)
	mux.HandleFunc("GET /api/messages/conversations/{id}", s.handleConversationReplies)
	mux.HandleFunc("POST /api/messages/send", s.handleSendMessage)
	mux.HandleFunc("POST /api/messages/reply", s.handleReplyToConversation)
	mux.HandleFunc("POST /api/offers/send", s.handleSendOffer)

	mux.HandleFunc("POST /api/account/refresh", s.handleRefreshToken)

	mux.HandleFunc("POST /api/checkout-agent/pair-code", s.handleAgentPairCode)
	mux.HandleFunc("POST /api/checkout-agent/pair", s.handleAgentPair)
	mux.HandleFunc("GET /api/checkout-agent/status", s.handleAgentStatus)
	mux.HandleFunc("POST /api/checkout-agent/revoke", s.handleAgentRevoke)
	mux.HandleFunc("POST /api/checkout-agent/next", s.handleAgentNext)
	mux.HandleFunc("POST /api/checkout-agent/checkpoint", s.handleAgentCheckpoint)
	mux.HandleFunc("GET /api/checkout-agent/jobs/{id}", s.handleAgentJobStatus)
	mux.HandleFunc("POST /api/items/checkout/agent", s.handleEnqueueAgentCheckout)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok"})
	})

	log.Printf("API server listening on %s", s.listenAddr)
	s.httpServer = &http.Server{
		Addr:              s.listenAddr,
		Handler:           s.withMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if err := s.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown stops accepting requests and lets running ones finish. A checkout
// that already sent a payment request must be able to record its outcome.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.httpServer == nil {
		return nil
	}
	return s.httpServer.Shutdown(ctx)
}

func featureForPath(path string) string {
	switch {
	case path == "/api/account/unlink":
		return ""
	case strings.HasPrefix(path, "/api/account/"), path == "/api/notifications":
		return "vinted_account"
	case path == "/api/items/like" || path == "/api/items/unlike" || path == "/api/items/liked" || path == "/api/items/favorites":
		return "liked_items"
	case path == "/api/items/wardrobe":
		return "your_listings"
	case path == "/api/items/relist" || strings.HasPrefix(path, "/api/items/relist/"):
		return "relist_listings"
	case strings.HasPrefix(path, "/api/messages/"):
		return "chats"
	case strings.HasPrefix(path, "/api/offers/"):
		return "offers"
	case path == "/api/items/buy" || path == "/api/items/buy/warm" || path == "/api/items/checkout-links" || path == "/api/items/checkout/prepare":
		return "checkout_links"
	default:
		return ""
	}
}

func (s *Server) requireFeature(w http.ResponseWriter, userID string, feature string) bool {
	access, err := s.sessions.FeatureAccess(userID, feature)
	if err != nil {
		writeError(w, "feature policy unavailable", http.StatusServiceUnavailable)
		return false
	}
	if access.Allowed {
		return true
	}
	payload := map[string]interface{}{
		"code":    "FEATURE_UNAVAILABLE",
		"feature": feature,
		"reason":  access.Reason,
	}
	if access.Reason == "user_disabled" {
		payload["error"] = "Enable the checkout module in Account before using checkout."
	}
	if access.Dependency != "" {
		payload["dependency"] = access.Dependency
	}
	writeJSON(w, http.StatusForbidden, payload)
	return false
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No CORS headers: only the control center calls this service, server
		// to server. X-User-ID is its sole identity check, so a browser page
		// must never be able to send it cross-origin.
		if userID := getUserID(r); userID != "" {
			allowed, err := s.sessions.UserAllowed(userID)
			if err != nil {
				writeError(w, "member access unavailable", http.StatusServiceUnavailable)
				return
			}
			if !allowed {
				writeError(w, "member access denied", http.StatusForbidden)
				return
			}
		}
		if feature := featureForPath(r.URL.Path); feature != "" {
			if userID := getUserID(r); userID != "" {
				if !s.requireFeature(w, userID, feature) {
					return
				}
				if feature == "checkout_links" && !s.requireCheckoutConsent(w, userID) {
					return
				}
			}
		}
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

func (s *Server) requireCheckoutConsent(w http.ResponseWriter, userID string) bool {
	accepted, err := s.sessions.CheckoutConsentAccepted(userID)
	if err != nil {
		writeError(w, "checkout consent unavailable", http.StatusServiceUnavailable)
		return false
	}
	if !accepted {
		writeJSON(w, http.StatusForbidden, map[string]string{"code": "CHECKOUT_CONSENT_REQUIRED", "error": "Accept the checkout risk warning in Vintrack before using checkout."})
		return false
	}
	return true
}

func getUserID(r *http.Request) string {
	return r.Header.Get("X-User-ID")
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, msg string, status int) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func splitCommaList(raw string) []string {
	parts := strings.Split(raw, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value != "" {
			values = append(values, value)
		}
	}
	return values
}

func queryStringList(values url.Values, keys ...string) []string {
	result := make([]string, 0)
	for _, key := range keys {
		for _, raw := range values[key] {
			result = append(result, splitCommaList(raw)...)
		}
	}
	return result
}

func extractHeaderValue(raw, name string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for _, line := range lines {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), name) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func normalizeCookieHeader(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	if strings.Contains(trimmed, "\n") {
		if cookieHeader := extractHeaderValue(trimmed, "cookie"); cookieHeader != "" {
			return cookieHeader
		}
	}

	if key, value, ok := strings.Cut(trimmed, ":"); ok && strings.EqualFold(strings.TrimSpace(key), "cookie") {
		return strings.TrimSpace(value)
	}

	return trimmed
}

func extractCookieValue(header, name string) string {
	for _, part := range strings.Split(header, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), name) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func normalizeVintedDomain(raw string) string {
	normalized := strings.TrimSpace(strings.ToLower(raw))
	if normalized == "" {
		return ""
	}

	if strings.HasPrefix(normalized, "http://") || strings.HasPrefix(normalized, "https://") {
		if parsed, err := url.Parse(normalized); err == nil && parsed.Host != "" {
			normalized = parsed.Hostname()
		}
	}

	normalized = strings.TrimPrefix(normalized, ".")
	normalized = strings.TrimSuffix(normalized, ".")

	if strings.HasPrefix(normalized, "www.") {
		return normalized
	}

	if normalized == "vinted.co.uk" {
		return "www.vinted.co.uk"
	}

	if strings.HasPrefix(normalized, "vinted.") {
		return "www." + normalized
	}

	return normalized
}

func normalizeBrowserSessionInput(accessToken, refreshToken, cookieHeader, userAgent string) (string, string, string, string, error) {
	normalizedCookieHeader := normalizeCookieHeader(cookieHeader)
	normalizedUserAgent := strings.TrimSpace(userAgent)

	if normalizedUserAgent == "" && strings.Contains(strings.TrimSpace(cookieHeader), "\n") {
		normalizedUserAgent = extractHeaderValue(cookieHeader, "user-agent")
	}

	normalizedAccessToken := strings.TrimSpace(accessToken)
	normalizedRefreshToken := strings.TrimSpace(refreshToken)

	if normalizedCookieHeader != "" {
		if normalizedAccessToken == "" {
			normalizedAccessToken = extractCookieValue(normalizedCookieHeader, "access_token_web")
		}
		if normalizedRefreshToken == "" {
			normalizedRefreshToken = extractCookieValue(normalizedCookieHeader, "refresh_token_web")
		}
	}

	if normalizedAccessToken == "" && normalizedRefreshToken == "" {
		return "", "", "", "", errors.New("access_token or refresh_token is required or must be present in the cookie header")
	}

	return normalizedAccessToken, normalizedRefreshToken, normalizedCookieHeader, normalizedUserAgent, nil
}

func accessTokenExpiresWithin(token string, window time.Duration) bool {
	expiry, ok := accessTokenExpiry(token)
	if !ok {
		return false
	}
	return time.Until(expiry) <= window
}

func accessTokenExpired(token string) bool {
	expiry, ok := accessTokenExpiry(token)
	if !ok {
		return false
	}
	return time.Now().After(expiry)
}

func accessTokenExpiry(token string) (time.Time, bool) {
	claims, ok := accessTokenClaims(token)
	if !ok {
		return time.Time{}, false
	}
	return unixClaim(claims, "exp")
}

// accessTokenClaims decodes the unverified payload of a JWT. The claims are
// only read for timing decisions and diagnostics; they prove nothing.
func accessTokenClaims(token string) (map[string]interface{}, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, false
	}

	payload := parts[1]
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.URLEncoding.DecodeString(payload)
	}
	if err != nil {
		return nil, false
	}

	var claims map[string]interface{}
	if err := json.Unmarshal(decoded, &claims); err != nil || claims == nil {
		return nil, false
	}
	return claims, true
}

func unixClaim(claims map[string]interface{}, name string) (time.Time, bool) {
	value, ok := claims[name].(float64)
	if !ok || value <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(value), 0), true
}

// accessTokenDiagnostics describes the timing of an access token for a log
// line after a failed account validation: whether it is a decodable JWT,
// whether it carries exp, whether it has expired, the signed minutes until
// (positive) or since (negative) expiry, and its age when iat is present.
// No claim value other than these derived numbers is ever included.
func accessTokenDiagnostics(token string, now time.Time) string {
	claims, ok := accessTokenClaims(token)
	if !ok {
		return "token_jwt=false"
	}
	parts := []string{"token_jwt=true"}
	expiry, hasExp := unixClaim(claims, "exp")
	parts = append(parts, fmt.Sprintf("token_has_exp=%t", hasExp))
	if hasExp {
		parts = append(parts,
			fmt.Sprintf("token_expired=%t", now.After(expiry)),
			fmt.Sprintf("token_expires_in_min=%d", roundMinutes(expiry.Sub(now))),
		)
	}
	if issued, hasIat := unixClaim(claims, "iat"); hasIat {
		parts = append(parts, fmt.Sprintf("token_age_min=%d", roundMinutes(now.Sub(issued))))
	}
	return strings.Join(parts, " ")
}

func roundMinutes(d time.Duration) int64 {
	return int64(math.Round(d.Minutes()))
}

func serverSideTokenRefreshAllowed(sess *session.VintedSession) bool {
	return sess != nil && !sess.BrowserLinked && strings.TrimSpace(sess.RefreshToken) != ""
}

// sessionKnownDead reports a session whose access token has expired by its own
// claim and that cannot be refreshed server-side. No request can succeed with
// it until the member supplies new credentials.
func sessionKnownDead(sess *session.VintedSession) bool {
	return sess != nil && accessTokenExpired(sess.AccessToken) && !serverSideTokenRefreshAllowed(sess)
}

func sessionForServerSideClient(sess *session.VintedSession) *session.VintedSession {
	if sess == nil || !sess.BrowserLinked || strings.TrimSpace(sess.RefreshToken) == "" {
		return sess
	}

	clientSession := *sess
	clientSession.RefreshToken = ""
	return &clientSession
}

func (s *Server) canonicalizeSessionDomain(sess *session.VintedSession) {
	if sess == nil {
		return
	}

	normalized := normalizeVintedDomain(sess.Domain)
	if normalized == "" || normalized == sess.Domain {
		return
	}

	sess.Domain = normalized
	s.storeSessionUpdate(sess)
}

// storeSessionUpdate writes a status or field change only while the stored
// session is still the one sess was read from. A browser sync or refresh that
// landed in between is kept, and an unlinked account is not re-created. The
// callers never change AccessToken or LinkedAt, the fields StoreIfCurrent
// compares, so sess serves as both the expected and the new record.
func (s *Server) storeSessionUpdate(sess *session.VintedSession) bool {
	if sess == nil {
		return false
	}
	stored, err := s.sessions.StoreIfCurrent(*sess, *sess)
	if err != nil {
		log.Printf("[session] failed to update session for user %s: %v", sess.UserID, err)
		return false
	}
	if !stored {
		log.Printf("[session] session for user %s changed; update discarded", sess.UserID)
	}
	return stored
}

func (s *Server) refreshSessionWithLock(userID string, sess *session.VintedSession) (*session.VintedSession, *vinted.Client, error) {
	if sess == nil {
		return nil, nil, errors.New("no linked Vinted account")
	}
	if sess.BrowserLinked {
		return nil, nil, errors.New("browser-linked sessions are refreshed by the browser extension")
	}
	if strings.TrimSpace(sess.RefreshToken) == "" {
		sess.Status = "missing_refresh_token"
		sess.InvalidReason = "missing_refresh_token"
		s.storeSessionUpdate(sess)
		return nil, nil, errors.New("no refresh token available")
	}

	lockToken, acquired, err := s.sessions.AcquireRefreshLock(userID, refreshLockTTL)
	if err != nil {
		// Without the lock state nothing is known about other refreshes;
		// waiting would only delay the same error.
		return nil, nil, fmt.Errorf("acquire session refresh lock: %w", err)
	}

	if !acquired {
		for attempt := 0; attempt < 10; attempt++ {
			time.Sleep(refreshWaitInterval)
			latest, err := s.sessions.Get(userID)
			if err != nil || latest == nil {
				continue
			}
			if latest.AccessToken != sess.AccessToken && !accessTokenExpiresWithin(latest.AccessToken, proactiveRefreshWindow) {
				client, clientErr := vinted.NewClient(latest)
				if clientErr != nil {
					return nil, nil, clientErr
				}
				if warmErr := client.WarmUp(); warmErr != nil {
					log.Printf("[session] warmup warning after refresh wait for user %s: %v", userID, warmErr)
				}
				return latest, client, nil
			}
		}
		return nil, nil, errRefreshInProgress
	}
	defer func() {
		if err := s.sessions.ReleaseRefreshLock(userID, lockToken); err != nil {
			log.Printf("[session] failed to release refresh lock for user %s: %v", userID, err)
		}
	}()

	latest, err := s.sessions.Get(userID)
	if err != nil {
		return nil, nil, err
	}
	if latest == nil {
		// The account was unlinked meanwhile; nothing may be refreshed or
		// written back.
		return nil, nil, errSessionChanged
	}
	sess = latest
	if sess.BrowserLinked || strings.TrimSpace(sess.RefreshToken) == "" {
		// The session was replaced (for example re-linked through the
		// extension) and is no longer refreshed server-side.
		return nil, nil, errSessionChanged
	}
	if !accessTokenExpiresWithin(sess.AccessToken, proactiveRefreshWindow) && sess.Status == "active" {
		client, err := vinted.NewClient(sess)
		if err == nil {
			if warmErr := client.WarmUp(); warmErr != nil {
				log.Printf("[session] warmup warning for already fresh session %s: %v", userID, warmErr)
			}
		}
		return sess, client, err
	}

	before := *sess
	client, err := vinted.NewClient(sess)
	if err != nil {
		return nil, nil, err
	}
	if err := client.WarmUp(); err != nil {
		// RefreshAccessToken would repeat the same homepage request and get
		// the same answer, so a failed warmup ends this refresh.
		return nil, nil, fmt.Errorf("warmup before refresh: %w", err)
	}

	if err := client.RefreshAccessToken(); err != nil {
		return nil, nil, err
	}

	updated := client.GetSession()
	now := time.Now().UTC().Format(time.RFC3339)
	updated.Status = "active"
	updated.LastCheck = now
	updated.LastRefreshAt = now
	updated.LastValidAt = now
	updated.InvalidReason = ""
	stored, err := s.sessions.StoreIfCurrent(before, *updated)
	if err != nil {
		return nil, nil, err
	}
	if !stored {
		return nil, nil, errSessionChanged
	}

	return updated, client, nil
}

// ValidateSessionForKeepAlive is the periodic background check of one linked
// session. It follows the same boundaries as the request path: a
// browser-linked session is never refreshed server-side, a refresh runs under
// the shared refresh lock, and rejected credentials are not sent again.
func (s *Server) ValidateSessionForKeepAlive(sess *session.VintedSession) session.KeepAliveOutcome {
	if sess == nil {
		return session.KeepAliveRejected
	}
	expired := accessTokenExpired(sess.AccessToken)
	if expired && !serverSideTokenRefreshAllowed(sess) {
		// The token is known to be dead and only the member's browser can
		// supply a new one, so there is nothing to ask Vinted.
		if sess.BrowserLinked {
			return session.KeepAliveNeedsBrowserSync
		}
		return session.KeepAliveRejected
	}
	if expired {
		return s.refreshForKeepAlive(sess)
	}

	client, err := vinted.NewClient(sessionForServerSideClient(sess))
	if err != nil {
		// A client that cannot be built says nothing about the credentials.
		return session.KeepAliveFailed
	}
	if err := client.WarmUp(); err != nil {
		log.Printf("[keep-alive] warmup warning for user %s: %v", sess.UserID, err)
		if vinted.UpstreamStatus(err) == http.StatusTooManyRequests || vinted.ContextRejected(err) {
			// A denial is not followed by a second, identical request.
			return session.KeepAliveDeferred
		}
		if vinted.IsWarmupRedirectFailure(err) {
			// GetAccountInfo would request the same redirecting page again.
			return session.KeepAliveFailed
		}
	}
	info, err := client.GetAccountInfo()
	if err == nil {
		if info != nil && info.ID > 0 {
			return session.KeepAliveValid
		}
		return session.KeepAliveTransient
	}
	log.Printf("[keep-alive] account validation failed for user %s: %v (%s)", sess.UserID, err, accessTokenDiagnostics(sess.AccessToken, time.Now()))

	status := vinted.UpstreamStatus(err)
	var authErr *vinted.AuthError
	switch {
	case status == http.StatusTooManyRequests:
		return session.KeepAliveDeferred
	case !errors.As(err, &authErr) && vinted.ContextRejected(err):
		// A security challenge or edge denial answers this server's address,
		// not the member's login. It must not invalidate the linked session
		// that request checkout uses through the member's own proxy.
		return session.KeepAliveDeferred
	case status == http.StatusUnauthorized || status == http.StatusForbidden || errors.As(err, &authErr):
		if serverSideTokenRefreshAllowed(sess) {
			return s.refreshForKeepAlive(sess)
		}
		if sess.BrowserLinked {
			return session.KeepAliveNeedsBrowserSync
		}
		return session.KeepAliveRejected
	default:
		return session.KeepAliveTransient
	}
}

// refreshForKeepAlive makes one refresh attempt. A failed refresh can already
// have rotated the credentials on Vinted's side, so it is never repeated.
func (s *Server) refreshForKeepAlive(sess *session.VintedSession) session.KeepAliveOutcome {
	if _, _, err := s.refreshSessionWithLock(sess.UserID, sess); err != nil {
		log.Printf("[keep-alive] token refresh failed for user %s: %v", sess.UserID, err)
		return keepAliveOutcomeForRefreshError(err)
	}
	log.Printf("[keep-alive] token refreshed for user %s", sess.UserID)
	return session.KeepAliveStored
}

// keepAliveOutcomeForRefreshError classifies a failed keep-alive refresh.
// Only a definitive rejection of the credentials is terminal; contention,
// denials and ambiguous failures leave the session for a later round.
func keepAliveOutcomeForRefreshError(err error) session.KeepAliveOutcome {
	if errors.Is(err, errRefreshInProgress) || errors.Is(err, errSessionChanged) {
		return session.KeepAliveDeferred
	}
	status := vinted.UpstreamStatus(err)
	if status == http.StatusTooManyRequests || vinted.ContextRejected(err) {
		return session.KeepAliveDeferred
	}
	var authErr *vinted.AuthError
	if errors.As(err, &authErr) || status == http.StatusBadRequest || status == http.StatusUnauthorized {
		return session.KeepAliveRejected
	}
	// Everything else, including a homepage that kept redirecting with these
	// credentials (vinted.WarmupRedirectError), is not a definitive rejection:
	// the session is degraded rather than invalidated, and RunKeepAlive stops
	// checking it once it has not been valid for session.KeepAliveStaleAfter.
	return session.KeepAliveFailed
}

type accountSessionClient interface {
	GetAccountInfo() (*vinted.AccountInfo, error)
	GetSession() *session.VintedSession
	RefreshAccessToken() error
}

func accountInfoWithRefresh(client accountSessionClient) (*vinted.AccountInfo, error) {
	info, err := client.GetAccountInfo()
	if err == nil {
		return info, nil
	}

	sess := client.GetSession()
	var authErr *vinted.AuthError
	if !serverSideTokenRefreshAllowed(sess) || (vinted.UpstreamStatus(err) != http.StatusUnauthorized && !errors.As(err, &authErr)) {
		return nil, err
	}

	if refreshErr := client.RefreshAccessToken(); refreshErr != nil {
		return nil, fmt.Errorf("account session refresh failed: %w", refreshErr)
	}

	info, retryErr := client.GetAccountInfo()
	if retryErr != nil {
		return nil, retryErr
	}
	return info, nil
}

func (s *Server) getSessionAndClient(r *http.Request, w http.ResponseWriter) (*session.VintedSession, *vinted.Client, bool) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized: missing X-User-ID header", 401)
		return nil, nil, false
	}

	sess, err := s.sessions.Get(userID)
	if err != nil {
		writeError(w, "session fetch error", 500)
		return nil, nil, false
	}
	if sess == nil {
		writeError(w, "no linked Vinted account", 404)
		return nil, nil, false
	}

	s.canonicalizeSessionDomain(sess)

	if sessionKnownDead(sess) {
		// The token's own expiry has passed and only the member can supply a
		// new one; a request to Vinted cannot succeed.
		if sess.BrowserLinked {
			if sess.Status != "needs_browser_sync" {
				sess.Status = "needs_browser_sync"
				sess.InvalidReason = "browser_session_validation_failed"
				s.storeSessionUpdate(sess)
			}
			writeJSON(w, http.StatusForbidden, map[string]interface{}{
				"error":                 "The linked Vinted session needs to be refreshed from your browser.",
				"code":                  "vinted_session_refresh_required",
				"requires_browser_sync": true,
			})
		} else {
			if sess.Status != "needs_browser_reauth" {
				sess.Status = "needs_browser_reauth"
				sess.InvalidReason = "access_token_expired"
				s.storeSessionUpdate(sess)
			}
			writeError(w, "Vinted session needs browser re-authentication", 403)
		}
		return nil, nil, false
	}

	if serverSideTokenRefreshAllowed(sess) && accessTokenExpiresWithin(sess.AccessToken, proactiveRefreshWindow) {
		refreshed, refreshedClient, err := s.refreshSessionWithLock(userID, sess)
		if err != nil {
			log.Printf("[session] proactive token refresh failed for user %s: %v", userID, err)
			if accessTokenExpired(sess.AccessToken) {
				sess.Status = "needs_browser_reauth"
				sess.InvalidReason = "access_token_expired_refresh_failed"
				s.storeSessionUpdate(sess)
				writeError(w, "Vinted session needs browser re-authentication", 403)
				return nil, nil, false
			}
			sess.Status = "degraded"
			sess.InvalidReason = "proactive_refresh_failed"
			s.storeSessionUpdate(sess)
		} else {
			return refreshed, refreshedClient, true
		}
	}

	client, err := vinted.NewClient(sessionForServerSideClient(sess))
	if err != nil {
		writeError(w, "failed to create Vinted client", 500)
		return nil, nil, false
	}

	if err := client.WarmUp(); err != nil {
		log.Printf("[session] warmup failed for user %s: %v", userID, err)
	} else {
		s.persistSessionIfChanged(sess, client.GetSession(), false)
	}

	if sess.Status != "active" {
		log.Printf("[session] session for user %s is %s, attempting recovery...", userID, sess.Status)

		if serverSideTokenRefreshAllowed(sess) {
			log.Printf("[session] attempting token refresh for user %s...", userID)
			updated, updatedClient, err := s.refreshSessionWithLock(userID, sess)
			if err != nil {
				log.Printf("[session] token refresh failed for user %s: %v", userID, err)
			} else {
				log.Printf("[session] token refresh succeeded for user %s", userID)
				return updated, updatedClient, true
			}
		}

		if client.ValidateSession() {
			log.Printf("[session] re-validation succeeded for user %s, reactivating session", userID)
			now := time.Now().UTC().Format(time.RFC3339)
			sess.Status = "active"
			sess.LastCheck = now
			sess.LastValidAt = now
			sess.InvalidReason = ""
			s.storeSessionUpdate(sess)
		} else {
			if sess.BrowserLinked {
				sess.Status = "needs_browser_sync"
				sess.InvalidReason = "browser_session_validation_failed"
				s.storeSessionUpdate(sess)
				writeJSON(w, http.StatusForbidden, map[string]interface{}{
					"error":                 "The linked Vinted session needs to be refreshed from your browser.",
					"code":                  "vinted_session_refresh_required",
					"requires_browser_sync": true,
				})
			} else if sess.Status == "degraded" {
				writeError(w, "Vinted session is temporarily degraded; retry or sync the browser extension", 503)
			} else {
				sess.Status = "needs_browser_reauth"
				sess.InvalidReason = "validation_failed_after_refresh"
				s.storeSessionUpdate(sess)
				writeError(w, "Vinted session needs browser re-authentication", 403)
			}
			return nil, nil, false
		}
	}

	return sess, client, true
}

type linkRequest struct {
	browserLinked bool   // Set only by browser-sync handlers, never from JSON input.
	AccessToken   string `json:"access_token"`
	RefreshToken  string `json:"refresh_token"`
	CookieHeader  string `json:"cookie_header"`
	UserAgent     string `json:"user_agent"`
	PhoneNumber   string `json:"phone_number"`
	Domain        string `json:"domain"`
}

type browserSyncCompleteRequest struct {
	Code         string `json:"code"`
	CookieHeader string `json:"cookie_header"`
	UserAgent    string `json:"user_agent"`
	Domain       string `json:"domain"`
}

type extensionSyncCompleteRequest struct {
	LinkToken          string                  `json:"link_token"`
	AccessToken        string                  `json:"access_token"`
	RefreshToken       string                  `json:"refresh_token"`
	UserAgent          string                  `json:"user_agent"`
	Domain             string                  `json:"domain"`
	AllowAccountSwitch bool                    `json:"allow_account_switch"`
	BrowserVintedID    int64                   `json:"browser_vinted_id"`
	BrowserVintedName  string                  `json:"browser_vinted_name"`
	CheckoutContext    *browserCheckoutContext `json:"checkout_context,omitempty"`
}

// redundantExtensionSyncWindow is how recently a session must have been
// validated for an identical sync to be accepted without asking Vinted again.
// It is longer than the keep-alive interval, so a healthy session is validated
// by the keep-alive alone.
const redundantExtensionSyncWindow = 20 * time.Minute

// extensionSyncIsRedundant reports whether a sync carries nothing new: the
// same account, domain, token and browser as the stored, active session that
// was validated within the window. Anything that could change the session,
// including a checkout context or an account switch, is not redundant.
func extensionSyncIsRedundant(existing *session.VintedSession, req extensionSyncCompleteRequest, incomingDomain string, now time.Time) bool {
	if existing == nil || !existing.BrowserLinked || existing.Status != "active" {
		return false
	}
	if req.CheckoutContext != nil || req.AllowAccountSwitch {
		return false
	}
	if req.AccessToken == "" || req.AccessToken != existing.AccessToken || incomingDomain != existing.Domain {
		return false
	}
	if req.RefreshToken != "" && req.RefreshToken != existing.RefreshToken {
		return false
	}
	if req.UserAgent != "" && req.UserAgent != existing.UserAgent {
		return false
	}
	if req.BrowserVintedID > 0 && req.BrowserVintedID != existing.VintedUserID {
		return false
	}
	if existing.VintedUserID <= 0 || accessTokenExpired(existing.AccessToken) {
		return false
	}
	lastValid, err := time.Parse(time.RFC3339, existing.LastValidAt)
	if err != nil {
		return false
	}
	age := now.Sub(lastValid)
	return age >= 0 && age <= redundantExtensionSyncWindow
}

// A validation sends up to three requests to Vinted from this server. The
// budget covers what a member does in a row (link, share the checkout context,
// repeat once after a rejected token) and stops a browser that syncs in a loop.
const (
	extensionSyncValidationLimit  = 3
	extensionSyncValidationWindow = time.Minute
)

// First pause after a validation that Vinted did not decide. Repeated pauses
// double up to the longest one; see session.Manager.PauseExtensionSync.
const (
	extensionSyncRateLimitPause = time.Minute
	extensionSyncDenialPause    = 5 * time.Minute
	extensionSyncTransientPause = 30 * time.Second
	extensionSyncLongestPause   = 15 * time.Minute
)

// extensionSyncPauseFor classifies a failed validation. Only a definitive
// rejection of the credentials says something about the browser token; it
// returns an empty reason. A rate limit, a challenge or denial, and a failed
// or unreadable answer concern this server's request, and return the reason
// and the first pause before the next one.
func extensionSyncPauseFor(err error) (string, time.Duration) {
	status := vinted.UpstreamStatus(err)
	var authErr *vinted.AuthError
	switch {
	case status == http.StatusTooManyRequests:
		pause := vinted.UpstreamRetryAfter(err)
		if pause < extensionSyncRateLimitPause {
			pause = extensionSyncRateLimitPause
		}
		if pause > extensionSyncLongestPause {
			pause = extensionSyncLongestPause
		}
		return "rate_limited", pause
	case errors.As(err, &authErr):
		return "", 0
	case vinted.ContextRejected(err) || status == http.StatusForbidden:
		return "denied", extensionSyncDenialPause
	case status == http.StatusUnauthorized:
		return "", 0
	default:
		return "upstream_error", extensionSyncTransientPause
	}
}

// writeExtensionSyncDeferred answers a sync that was not validated and that
// the browser cannot repair. The stored session is untouched, and the
// extension must wait instead of renewing its Vinted token. The message is
// fixed; upstream text is never returned.
func writeExtensionSyncDeferred(w http.ResponseWriter, status, reason string, wait time.Duration) {
	seconds := int((wait + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	message := "Vinted did not answer the session check. Vintrack will retry later."
	switch reason {
	case "rate_limited":
		message = "Vinted is rate limiting session checks from Vintrack. Vintrack will retry later."
	case "denied":
		message = "Vinted declined the session check from the Vintrack server. Vintrack will retry later."
	case "throttled":
		message = "This browser session was synced too often. Vintrack will retry shortly."
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{
		"status":              status,
		"reason":              reason,
		"retry_after_seconds": seconds,
		"error":               message,
	})
}

// pauseExtensionSync records that Vinted did not decide this validation and
// answers with the pause before the member's next one.
func (s *Server) pauseExtensionSync(w http.ResponseWriter, userID, reason string, base time.Duration) {
	pause, err := s.sessions.PauseExtensionSync(userID, reason, base, extensionSyncLongestPause)
	if err != nil {
		log.Printf("[extension-sync] failed to record pause for user %s: %v", userID, err)
		pause = base
	}
	log.Printf("[extension-sync] validation paused for user %s: reason=%s pause=%s", userID, reason, pause.Round(time.Second))
	writeExtensionSyncDeferred(w, "vinted_unavailable", reason, pause)
}

func (s *Server) buildLinkedSession(userID string, req linkRequest) (*session.VintedSession, error) {
	accessToken, refreshToken, cookieHeader, userAgent, err := normalizeBrowserSessionInput(
		req.AccessToken,
		req.RefreshToken,
		req.CookieHeader,
		req.UserAgent,
	)
	if err != nil {
		return nil, err
	}

	existingSession, err := s.sessions.Get(userID)
	if err != nil {
		return nil, fmt.Errorf("session fetch error: %w", err)
	}

	phoneNumber := strings.TrimSpace(req.PhoneNumber)
	if phoneNumber == "" && existingSession != nil {
		phoneNumber = existingSession.PhoneNumber
	}

	domain := normalizeVintedDomain(req.Domain)
	if domain == "" {
		return nil, errors.New("domain is required")
	}
	if !vinted.IsSupportedAccountDomain(domain) {
		return nil, errors.New("unsupported Vinted domain")
	}

	sameContext := existingSession != nil && accessToken != "" &&
		accessToken == existingSession.AccessToken && domain == existingSession.Domain &&
		(userAgent == "" || userAgent == existingSession.UserAgent) &&
		(cookieHeader == "" || cookieHeader == existingSession.CookieHeader)
	// The browser renews its access token on its own schedule. A renewed
	// token for the same Vinted account, region and browser keeps the context
	// the member already synced; another account or browser never inherits it.
	if !sameContext && existingSession != nil && req.browserLinked && existingSession.BrowserLinked &&
		accessToken != "" && cookieHeader == "" && domain == existingSession.Domain &&
		(userAgent == "" || userAgent == existingSession.UserAgent) &&
		existingSession.VintedUserID > 0 && vinted.AccessTokenUserID(accessToken) == existingSession.VintedUserID {
		sameContext = true
	}
	if userAgent == "" && sameContext {
		userAgent = strings.TrimSpace(existingSession.UserAgent)
	}

	preservedCookieHeader := cookieHeader
	if preservedCookieHeader == "" && sameContext {
		preservedCookieHeader = strings.TrimSpace(existingSession.CookieHeader)
	}

	preservedCsrfToken := ""
	preservedAnonID := ""
	if sameContext {
		preservedCsrfToken = strings.TrimSpace(existingSession.CsrfToken)
		preservedAnonID = strings.TrimSpace(existingSession.AnonID)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	linkedAt := now
	if existingSession != nil && strings.TrimSpace(existingSession.LinkedAt) != "" {
		linkedAt = existingSession.LinkedAt
	}

	return &session.VintedSession{
		UserID:        userID,
		AccessToken:   accessToken,
		RefreshToken:  refreshToken,
		CookieHeader:  preservedCookieHeader,
		CsrfToken:     preservedCsrfToken,
		AnonID:        preservedAnonID,
		UserAgent:     userAgent,
		PhoneNumber:   phoneNumber,
		BrowserLinked: req.browserLinked,
		LastBrowserSync: firstNonEmpty(func() string {
			if existingSession == nil {
				return ""
			}
			return existingSession.LastBrowserSync
		}()),
		Domain:      domain,
		Status:      "active",
		LinkedAt:    linkedAt,
		LastCheck:   now,
		LastValidAt: now,
		LastRefreshAt: firstNonEmpty(func() string {
			if existingSession == nil {
				return ""
			}
			return existingSession.LastRefreshAt
		}()),
		InvalidReason: "",
	}, nil
}

func (s *Server) handleLink(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	var req linkRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	if req.Domain == "" {
		writeError(w, "domain is required", 400)
		return
	}

	sess, err := s.buildLinkedSession(userID, req)
	if err != nil {
		statusCode := 400
		if strings.Contains(err.Error(), "session fetch error") {
			statusCode = 500
		}
		writeError(w, err.Error(), statusCode)
		return
	}

	client, err := vinted.NewClient(sess)
	if err != nil {
		writeError(w, "failed to create client: "+err.Error(), 500)
		return
	}

	if err := client.WarmUp(); err != nil {
		log.Printf("[link] warmup warning for user %s: %v", userID, err)
	}

	info, err := accountInfoWithRefresh(client)
	if err != nil {
		writeError(w, "invalid token: "+err.Error(), 401)
		return
	}

	linkedSession := client.GetSession()
	linkedSession.VintedUserID = info.ID
	linkedSession.VintedName = info.Login
	linkedSession.Status = "active"
	linkedSession.LastValidAt = time.Now().UTC().Format(time.RFC3339)
	linkedSession.InvalidReason = ""

	if err := s.sessions.Store(*linkedSession); err != nil {
		writeError(w, "failed to save session", 500)
		return
	}

	log.Printf("[account] linked user %s -> @%s (ID: %d) on %s", userID, info.Login, info.ID, req.Domain)

	writeJSON(w, 200, map[string]interface{}{
		"linked":              true,
		"vinted_name":         info.Login,
		"vinted_id":           info.ID,
		"domain":              req.Domain,
		"has_browser_session": linkedSession.CookieHeader != "",
		"browser_linked":      linkedSession.BrowserLinked,
		"last_browser_sync":   linkedSession.LastBrowserSync,
		"has_phone_number":    linkedSession.PhoneNumber != "",
	})
}

func (s *Server) handleBrowserSyncStart(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	req, err := s.sessions.CreateBrowserSyncRequest(userID, browserSyncTTL)
	if err != nil {
		writeError(w, "failed to create browser sync request", 500)
		return
	}

	writeJSON(w, 200, map[string]interface{}{
		"code":       req.Code,
		"status":     req.Status,
		"created_at": req.CreatedAt,
		"expires_at": req.ExpiresAt,
	})
}

func (s *Server) handleBrowserSyncStatus(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeError(w, "code is required", 400)
		return
	}

	req, err := s.sessions.GetBrowserSyncRequest(code)
	if err != nil {
		writeError(w, "browser sync fetch error", 500)
		return
	}
	if req == nil || req.UserID != userID {
		writeError(w, "browser sync request not found", 404)
		return
	}

	writeJSON(w, 200, req)
}

func (s *Server) handleBrowserSyncComplete(w http.ResponseWriter, r *http.Request) {
	var req browserSyncCompleteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	req.Code = strings.TrimSpace(req.Code)
	req.Domain = strings.TrimSpace(req.Domain)
	if req.Code == "" {
		writeError(w, "code is required", 400)
		return
	}
	if req.Domain == "" {
		writeError(w, "domain is required", 400)
		return
	}

	syncReq, err := s.sessions.GetBrowserSyncRequest(req.Code)
	if err != nil {
		writeError(w, "browser sync fetch error", 500)
		return
	}
	if syncReq == nil {
		writeError(w, "browser sync request expired or not found", 404)
		return
	}
	if syncReq.Status == "completed" {
		writeError(w, "browser sync code was already used", 409)
		return
	}
	// A code links one session. The claim stops a replay and a concurrent
	// second completion; it is released when this completion does not link.
	claimed, err := s.sessions.ClaimBrowserSyncRequest(req.Code, browserSyncTTL)
	if err != nil {
		writeError(w, "browser sync fetch error", 500)
		return
	}
	if !claimed {
		writeError(w, "browser sync is already in progress or was already used", 409)
		return
	}
	completed := false
	defer func() {
		if completed {
			return
		}
		if err := s.sessions.ReleaseBrowserSyncClaim(req.Code); err != nil {
			log.Printf("[browser-sync] failed to release claim for user %s: %v", syncReq.UserID, err)
		}
	}()
	if !s.requireFeature(w, syncReq.UserID, "vinted_account") {
		return
	}

	linkReq := linkRequest{browserLinked: true,
		CookieHeader: req.CookieHeader,
		UserAgent:    req.UserAgent,
		Domain:       req.Domain,
	}
	sess, err := s.buildLinkedSession(syncReq.UserID, linkReq)
	if err != nil {
		syncReq.Status = "failed"
		syncReq.Error = err.Error()
		_ = s.sessions.StoreBrowserSyncRequest(*syncReq)
		writeError(w, err.Error(), 400)
		return
	}

	client, err := vinted.NewClient(sess)
	if err != nil {
		writeError(w, "failed to create client: "+err.Error(), 500)
		return
	}

	if err := client.WarmUp(); err != nil {
		log.Printf("[browser-sync] warmup warning for user %s: %v", syncReq.UserID, err)
	}

	info, err := accountInfoWithRefresh(client)
	if err != nil {
		syncReq.Status = "failed"
		syncReq.Domain = req.Domain
		syncReq.Error = "invalid browser session: " + err.Error()
		_ = s.sessions.StoreBrowserSyncRequest(*syncReq)
		writeError(w, syncReq.Error, 401)
		return
	}

	linkedSession := client.GetSession()
	linkedSession.VintedUserID = info.ID
	linkedSession.VintedName = info.Login
	linkedSession.BrowserLinked = true
	linkedSession.Status = "active"
	linkedSession.LastValidAt = time.Now().UTC().Format(time.RFC3339)
	linkedSession.InvalidReason = ""
	linkedSession.LastBrowserSync = linkedSession.LastValidAt

	if err := s.sessions.Store(*linkedSession); err != nil {
		writeError(w, "failed to save session", 500)
		return
	}
	completed = true

	syncReq.Status = "completed"
	syncReq.Domain = linkedSession.Domain
	syncReq.VintedID = linkedSession.VintedUserID
	syncReq.VintedName = linkedSession.VintedName
	syncReq.Error = ""
	syncReq.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	if err := s.sessions.StoreBrowserSyncRequest(*syncReq); err != nil {
		log.Printf("[browser-sync] failed to persist request result for user %s: %v", syncReq.UserID, err)
	}

	writeJSON(w, 200, map[string]interface{}{
		"status":      "completed",
		"vinted_name": linkedSession.VintedName,
		"vinted_id":   linkedSession.VintedUserID,
		"domain":      linkedSession.Domain,
	})
}

func (s *Server) handleBrowserLinkCreate(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	link, err := s.sessions.CreateBrowserLink(userID, browserLinkTTL)
	if err != nil {
		writeError(w, "failed to create browser link", 500)
		return
	}

	var expiresAt interface{} = link.ExpiresAt
	if link.Persistent {
		expiresAt = nil
	}
	writeJSON(w, 200, map[string]interface{}{
		"token":        link.Token,
		"created_at":   link.CreatedAt,
		"expires_at":   expiresAt,
		"last_used_at": link.LastUsedAt,
		"persistent":   link.Persistent,
	})
}

func (s *Server) handleExtensionSyncComplete(w http.ResponseWriter, r *http.Request) {
	var req extensionSyncCompleteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	req.LinkToken = strings.TrimSpace(req.LinkToken)
	req.AccessToken = strings.TrimSpace(req.AccessToken)
	req.RefreshToken = strings.TrimSpace(req.RefreshToken)
	req.UserAgent = strings.TrimSpace(req.UserAgent)
	req.Domain = strings.TrimSpace(req.Domain)

	if req.LinkToken == "" {
		writeError(w, "link_token is required", 400)
		return
	}
	if req.AccessToken == "" {
		writeError(w, "access_token is required", 400)
		return
	}
	if req.Domain == "" {
		writeError(w, "domain is required", 400)
		return
	}

	if err := req.CheckoutContext.validate(req.UserAgent); err != nil {
		writeError(w, err.Error(), http.StatusBadRequest)
		return
	}
	link, err := s.sessions.GetBrowserLinkByToken(req.LinkToken)
	if err != nil {
		writeError(w, "browser link fetch error", 500)
		return
	}
	if link == nil {
		writeError(w, "browser link expired or not found", 404)
		return
	}
	if !s.requireFeature(w, link.UserID, "vinted_account") {
		return
	}
	s.completeExtensionSync(w, link, req)
}

// completeExtensionSync runs a sync for a browser link that was already
// resolved and authorized.
func (s *Server) completeExtensionSync(w http.ResponseWriter, link *session.BrowserLink, req extensionSyncCompleteRequest) {
	incomingDomain := normalizeVintedDomain(req.Domain)
	existingSession, err := s.sessions.Get(link.UserID)
	if err != nil {
		writeError(w, "session fetch error", 500)
		return
	}
	if existingSession != nil {
		s.canonicalizeSessionDomain(existingSession)
		if !req.AllowAccountSwitch && incomingDomain != "" && existingSession.Domain != "" && incomingDomain != existingSession.Domain {
			if err := s.sessions.TouchBrowserLink(req.LinkToken); err != nil {
				log.Printf("[extension-sync] failed to touch browser link for user %s: %v", link.UserID, err)
			}
			writeJSON(w, 200, map[string]interface{}{
				"status":         "ignored_domain",
				"domain":         existingSession.Domain,
				"ignored_domain": incomingDomain,
				"error":          fmt.Sprintf("browser session domain %s does not match linked domain %s", incomingDomain, existingSession.Domain),
			})
			return
		}
	}

	if extensionSyncIsRedundant(existingSession, req, incomingDomain, time.Now()) {
		// The extension repeats its sync on a timer. When it delivers exactly
		// the session that was validated a moment ago there is nothing to
		// learn from Vinted, so the link is kept alive without a request.
		if err := s.sessions.TouchBrowserLink(req.LinkToken); err != nil {
			log.Printf("[extension-sync] failed to touch browser link for user %s: %v", link.UserID, err)
		}
		touched := *existingSession
		touched.LastBrowserSync = time.Now().UTC().Format(time.RFC3339)
		if _, err := s.sessions.StoreIfCurrent(*existingSession, touched); err != nil {
			log.Printf("[extension-sync] failed to record sync time for user %s: %v", link.UserID, err)
		}
		writeJSON(w, 200, map[string]interface{}{
			"status":      "completed",
			"vinted_name": existingSession.VintedName,
			"vinted_id":   existingSession.VintedUserID,
			"domain":      existingSession.Domain,
		})
		return
	}

	sess, err := s.buildLinkedSession(link.UserID, linkRequest{browserLinked: true,
		AccessToken:  req.AccessToken,
		RefreshToken: req.RefreshToken,
		UserAgent:    req.UserAgent,
		Domain:       req.Domain,
	})
	if err != nil {
		writeError(w, err.Error(), 400)
		return
	}

	req.CheckoutContext.apply(sess)

	if accessTokenExpired(sess.AccessToken) {
		// Browser-linked sessions are never refreshed server-side, so Vinted
		// can only refuse a token that has already expired by its own claim.
		// The browser is asked for a new one without a request to Vinted.
		log.Printf("[extension-sync] browser token already expired for user %s (%s %s)", link.UserID,
			accessTokenDiagnostics(sess.AccessToken, time.Now()), extensionSyncDomainDiagnostics(existingSession, incomingDomain))
		s.rejectExtensionSyncToken(w, req, existingSession, incomingDomain, "The browser session token has expired", "access token has expired")
		return
	}

	// From here on the sync would ask Vinted. While the member is paused or
	// over budget it is answered without a client or a request.
	reason, wait, err := s.sessions.ExtensionSyncPause(link.UserID)
	if err != nil {
		writeError(w, "sync throttle unavailable", 500)
		return
	}
	if wait > 0 {
		writeExtensionSyncDeferred(w, "vinted_unavailable", reason, wait)
		return
	}
	allowed, wait, err := s.sessions.ClaimExtensionSyncValidation(link.UserID, extensionSyncValidationLimit, extensionSyncValidationWindow)
	if err != nil {
		writeError(w, "sync throttle unavailable", 500)
		return
	}
	if !allowed {
		writeExtensionSyncDeferred(w, "sync_throttled", "throttled", wait)
		return
	}

	newClient := s.newExtensionSyncClient
	if newClient == nil {
		newClient = vinted.NewClient
	}
	client, err := newClient(sess)
	if err != nil {
		writeError(w, "failed to create client: "+err.Error(), 500)
		return
	}
	defer client.Close()

	if err := client.WarmUp(); err != nil {
		log.Printf("[extension-sync] warmup warning for user %s: %v", link.UserID, err)
		if vinted.UpstreamStatus(err) == http.StatusTooManyRequests || vinted.ContextRejected(err) {
			// A denial is not followed by a second request, and it says
			// nothing about the token the browser sent.
			reason, pause := extensionSyncPauseFor(err)
			s.pauseExtensionSync(w, link.UserID, reason, pause)
			return
		}
		if vinted.IsWarmupRedirectFailure(err) {
			// The account check would request the same redirecting page
			// again. It says nothing about the token, so the sync is paused.
			s.pauseExtensionSync(w, link.UserID, "upstream_error", extensionSyncTransientPause)
			return
		}
	}

	info, err := accountInfoWithRefresh(client)
	if err != nil {
		// The error text carries only the step, HTTP status and Vinted's error
		// enum, never response bodies or tokens. The token is described only
		// by its expiry-derived timing.
		log.Printf("[extension-sync] account validation failed for user %s: %v (%s %s)", link.UserID, err,
			accessTokenDiagnostics(sess.AccessToken, time.Now()), extensionSyncDomainDiagnostics(existingSession, incomingDomain))
		if reason, pause := extensionSyncPauseFor(err); reason != "" {
			// Vinted did not reject the token, so the browser must not be
			// told to renew it, and the stored session stays as it is.
			s.pauseExtensionSync(w, link.UserID, reason, pause)
			return
		}
		s.rejectExtensionSyncToken(w, req, existingSession, incomingDomain, "Vinted rejected the browser session token", err.Error())
		return
	}
	if err := s.sessions.ClearExtensionSyncPause(link.UserID); err != nil {
		log.Printf("[extension-sync] failed to clear pause for user %s: %v", link.UserID, err)
	}

	if req.BrowserVintedID > 0 && info.ID != req.BrowserVintedID {
		writeJSON(w, 409, map[string]interface{}{
			"status":              "browser_account_mismatch",
			"domain":              incomingDomain,
			"browser_vinted_id":   req.BrowserVintedID,
			"resolved_vinted_id":  info.ID,
			"browser_vinted_name": strings.TrimSpace(req.BrowserVintedName),
			"error":               "the server-resolved Vinted account does not match the account open in the selected browser tab",
		})
		return
	}

	if !req.AllowAccountSwitch && existingSession != nil && existingSession.VintedUserID > 0 && info.ID > 0 && existingSession.VintedUserID != info.ID {
		if err := s.sessions.TouchBrowserLink(req.LinkToken); err != nil {
			log.Printf("[extension-sync] failed to touch browser link for user %s: %v", link.UserID, err)
		}
		writeJSON(w, 200, map[string]interface{}{
			"status":            "ignored_account",
			"domain":            existingSession.Domain,
			"ignored_domain":    incomingDomain,
			"ignored_vinted_id": info.ID,
			"error":             "browser is signed in to a different Vinted account",
		})
		return
	}

	linkedSession := client.GetSession()
	linkedSession.VintedUserID = info.ID
	linkedSession.VintedName = info.Login
	linkedSession.BrowserLinked = true
	linkedSession.Status = "active"
	linkedSession.LastValidAt = time.Now().UTC().Format(time.RFC3339)
	linkedSession.InvalidReason = ""
	linkedSession.LastBrowserSync = linkedSession.LastValidAt

	// Validation took network round trips; the member may have unlinked the
	// account meanwhile, and that must not be undone.
	if !s.browserLinkStillValid(req.LinkToken) {
		writeError(w, "browser link was revoked", 401)
		return
	}
	if err := s.sessions.Store(*linkedSession); err != nil {
		writeError(w, "failed to save session", 500)
		return
	}

	if err := s.sessions.TouchBrowserLink(req.LinkToken); err != nil {
		log.Printf("[extension-sync] failed to touch browser link for user %s: %v", link.UserID, err)
	}

	writeJSON(w, 200, map[string]interface{}{
		"status":      "completed",
		"vinted_name": linkedSession.VintedName,
		"vinted_id":   linkedSession.VintedUserID,
		"domain":      linkedSession.Domain,
	})
}

// rejectExtensionSyncToken answers a sync whose browser token cannot be
// used. A member with a working session keeps it and the browser is told its
// token was ignored; otherwise the sync fails. The extension renews its Vinted
// token after either answer.
func (s *Server) rejectExtensionSyncToken(w http.ResponseWriter, req extensionSyncCompleteRequest, existingSession *session.VintedSession, incomingDomain, ignoredMessage, detail string) {
	if existingSession != nil && existingSession.Status == "active" && !accessTokenExpired(existingSession.AccessToken) {
		if err := s.sessions.TouchBrowserLink(req.LinkToken); err != nil {
			log.Printf("[extension-sync] failed to touch browser link for user %s: %v", existingSession.UserID, err)
		}
		writeJSON(w, 200, map[string]interface{}{
			"status":         "ignored_invalid_browser_session",
			"domain":         existingSession.Domain,
			"ignored_domain": incomingDomain,
			"error":          ignoredMessage,
		})
		return
	}
	writeError(w, "invalid browser token sync: "+detail, 401)
}

// extensionSyncDomainDiagnostics reports, for a log line, whether the domain
// the browser synced matches the stored session's domain. The validation
// request itself is always made against the synced domain.
func extensionSyncDomainDiagnostics(existing *session.VintedSession, incomingDomain string) string {
	if existing == nil || strings.TrimSpace(existing.Domain) == "" {
		return "linked_domain_match=none"
	}
	return fmt.Sprintf("linked_domain_match=%t", existing.Domain == incomingDomain)
}

// browserLinkStillValid reports whether the browser link token still resolves
// to a link. A lookup error counts as revoked.
func (s *Server) browserLinkStillValid(token string) bool {
	link, err := s.sessions.GetBrowserLinkByToken(token)
	if err != nil {
		log.Printf("[extension-sync] browser link re-check failed: %v", err)
		return false
	}
	return link != nil
}

// updateSessionField applies change to the stored session and writes it only
// while that session is still current. On a concurrent change it re-reads and
// tries once more. It writes the HTTP error and returns nil on failure.
func (s *Server) updateSessionField(w http.ResponseWriter, userID string, sess *session.VintedSession, change func(*session.VintedSession)) *session.VintedSession {
	change(sess)
	if s.storeSessionUpdate(sess) {
		return sess
	}
	latest, err := s.sessions.Get(userID)
	if err != nil {
		writeError(w, "session fetch error", 500)
		return nil
	}
	if latest == nil {
		writeError(w, "no linked Vinted account", 404)
		return nil
	}
	change(latest)
	if s.storeSessionUpdate(latest) {
		return latest
	}
	writeError(w, "linked session changed, retry", 409)
	return nil
}

type updatePhoneNumberRequest struct {
	PhoneNumber string `json:"phone_number"`
}

type updateDomainRequest struct {
	Domain string `json:"domain"`
}

func (s *Server) handleUpdateDomain(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	var req updateDomainRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	domain := normalizeVintedDomain(req.Domain)
	if domain == "" {
		writeError(w, "domain is required", 400)
		return
	}
	if !vinted.IsSupportedAccountDomain(domain) {
		writeError(w, "unsupported Vinted domain", 400)
		return
	}

	sess, err := s.sessions.Get(userID)
	if err != nil {
		writeError(w, "session fetch error", 500)
		return
	}
	if sess == nil {
		writeError(w, "no linked Vinted account", 404)
		return
	}

	sess = s.updateSessionField(w, userID, sess, func(target *session.VintedSession) {
		target.Domain = domain
		target.LastCheck = time.Now().UTC().Format(time.RFC3339)
	})
	if sess == nil {
		return
	}

	writeJSON(w, 200, map[string]interface{}{
		"domain":     sess.Domain,
		"last_check": sess.LastCheck,
	})
}

func (s *Server) handleUpdatePhoneNumber(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	sess, err := s.sessions.Get(userID)
	if err != nil {
		writeError(w, "session fetch error", 500)
		return
	}
	if sess == nil {
		writeError(w, "no linked Vinted account", 404)
		return
	}

	var req updatePhoneNumberRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	phoneNumber := strings.TrimSpace(req.PhoneNumber)
	sess = s.updateSessionField(w, userID, sess, func(target *session.VintedSession) {
		target.PhoneNumber = phoneNumber
		target.LastCheck = time.Now().UTC().Format(time.RFC3339)
	})
	if sess == nil {
		return
	}

	writeJSON(w, 200, map[string]interface{}{
		"has_phone_number": sess.PhoneNumber != "",
		"last_check":       sess.LastCheck,
	})
}

func (s *Server) handleUnlink(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}
	if err := s.sessions.DeleteBrowserLink(userID); err != nil {
		writeError(w, "failed to revoke browser link", 500)
		return
	}

	if err := s.sessions.Delete(userID); err != nil {
		writeError(w, "failed to unlink", 500)
		return
	}
	_ = s.sessions.DeleteLikes(userID)
	_ = s.sessions.DeleteCheckoutLinks(userID)

	log.Printf("[account] unlinked user %s", userID)
	writeJSON(w, 200, map[string]string{"status": "unlinked"})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	sess, err := s.sessions.Get(userID)
	if err != nil {
		writeError(w, "error fetching session", 500)
		return
	}

	if sess == nil {
		writeJSON(w, 200, map[string]interface{}{"linked": false})
		return
	}

	s.canonicalizeSessionDomain(sess)
	browserSyncRequired := sess.BrowserLinked && (sess.Status == "needs_browser_sync" || sess.Status == "needs_browser_reauth" || sess.Status == "missing_refresh_token")
	status := sess.Status
	if browserSyncRequired {
		status = "needs_browser_sync"
	}

	browserLinkConnected, err := s.sessions.HasBrowserLink(userID)
	if err != nil {
		log.Printf("[account] failed to check browser link for user %s: %v", userID, err)
	}
	writeJSON(w, 200, map[string]interface{}{
		"linked":                  true,
		"status":                  status,
		"vinted_name":             sess.VintedName,
		"vinted_id":               sess.VintedUserID,
		"domain":                  sess.Domain,
		"linked_at":               sess.LinkedAt,
		"last_check":              sess.LastCheck,
		"last_refresh_at":         sess.LastRefreshAt,
		"last_valid_at":           sess.LastValidAt,
		"invalid_reason":          sess.InvalidReason,
		"has_refresh_token":       sess.RefreshToken != "",
		"requires_browser_reauth": !sess.BrowserLinked && (sess.Status == "needs_browser_reauth" || sess.Status == "missing_refresh_token"),
		"requires_browser_sync":   browserSyncRequired,
		"has_browser_session":     sess.CookieHeader != "",
		"server_checkout": map[string]interface{}{
			"state":                       s.checkoutContextState(sess),
			"automatic_payment_available": s.sessions.DurableCheckoutAvailable(),
		},
		"browser_linked":         sess.BrowserLinked,
		"browser_link_connected": browserLinkConnected,
		"last_browser_sync":      sess.LastBrowserSync,
		"has_phone_number":       sess.PhoneNumber != "",
	})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	_, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	info, err := client.GetAccountInfo()
	if err != nil {
		writeError(w, "failed to fetch account: "+err.Error(), 502)
		return
	}

	writeJSON(w, 200, info)
}

// writeLikeError answers a failed like or unlike with a fixed message. Upstream
// response text is never returned to the browser.
func writeLikeError(w http.ResponseWriter, err error, fallback string) {
	var authErr *vinted.AuthError
	switch {
	case errors.As(err, &authErr) || vinted.UpstreamStatus(err) == http.StatusUnauthorized:
		writeError(w, "Vinted session needs to be refreshed", http.StatusForbidden)
	case vinted.UpstreamStatus(err) == http.StatusTooManyRequests:
		writeError(w, "Vinted is rate limiting this action", http.StatusServiceUnavailable)
	case vinted.ContextRejected(err):
		writeError(w, "Vinted declined this request from the server", http.StatusServiceUnavailable)
	default:
		writeError(w, fallback, http.StatusBadGateway)
	}
}

type itemRequest struct {
	ItemID int64 `json:"item_id"`
}

func (s *Server) handleLike(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	var req itemRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil || req.ItemID == 0 {
		writeError(w, "item_id is required", 400)
		return
	}

	if err := client.LikeItem(req.ItemID); err != nil {
		log.Printf("[like] like failed for user %s: %v", sess.UserID, err)
		writeLikeError(w, err, "like failed")
		return
	}

	s.persistIfRefreshed(sess, client)

	userID := getUserID(r)
	_ = s.sessions.AddLike(userID, req.ItemID)

	writeJSON(w, 200, map[string]interface{}{"status": "liked", "item_id": req.ItemID})
}

func (s *Server) handleUnlike(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	var req itemRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil || req.ItemID == 0 {
		writeError(w, "item_id is required", 400)
		return
	}

	if err := client.UnlikeItem(req.ItemID); err != nil {
		log.Printf("[like] unlike failed for user %s: %v", sess.UserID, err)
		writeLikeError(w, err, "unlike failed")
		return
	}

	s.persistIfRefreshed(sess, client)

	userID := getUserID(r)
	_ = s.sessions.RemoveLike(userID, req.ItemID)

	writeJSON(w, 200, map[string]interface{}{"status": "unliked", "item_id": req.ItemID})
}

// Legacy request endpoints cannot bypass Full checkout consent, saved limits,
// proxy selection, or durable payment claims. Use the authorized checkout route.
func (s *Server) handleOneClickBuy(w http.ResponseWriter, r *http.Request) {
	if getUserID(r) == "" {
		writeError(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	writeJSON(w, http.StatusGone, map[string]string{"code": "FULL_CHECKOUT_REQUIRED", "error": "Use a monitored-item buy link with Full checkout enabled in Account. Legacy request checkout is no longer available."})
}

func (s *Server) handleBuyWarm(w http.ResponseWriter, r *http.Request) {
	if getUserID(r) == "" {
		writeError(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	writeJSON(w, http.StatusGone, map[string]string{"code": "FULL_CHECKOUT_REQUIRED", "error": "Request warmup is handled only inside authorized Full checkout."})
}

func (s *Server) handleLikedItems(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	ids, err := s.sessions.GetLikes(userID)
	if err != nil {
		writeError(w, "failed to fetch likes", 500)
		return
	}

	writeJSON(w, 200, map[string]interface{}{"item_ids": ids})
}

func (s *Server) handleCheckoutLinks(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	links, err := s.sessions.GetCheckoutLinks(userID)
	if err != nil {
		writeError(w, "failed to fetch checkout links", 500)
		return
	}

	writeJSON(w, 200, map[string]interface{}{"links": links})
}

type storeCheckoutLinkRequest struct {
	ItemID        int64  `json:"item_id"`
	SellerID      int64  `json:"seller_id"`
	TransactionID int64  `json:"transaction_id"`
	PurchaseID    string `json:"purchase_id"`
	CheckoutURL   string `json:"checkout_url"`
	PaymentURL    string `json:"payment_url"`
	Status        string `json:"status"`
}

func (s *Server) handleStoreCheckoutLink(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	sess, err := s.sessions.Get(userID)
	if err != nil {
		writeError(w, "failed to load session", 500)
		return
	}
	if sess == nil {
		writeError(w, "no linked session", 404)
		return
	}

	var req storeCheckoutLinkRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid json", 400)
		return
	}

	// History keeps only a checkout page of the linked Vinted domain. Provider
	// payment links carry tokens and are never stored here.
	req.PaymentURL = ""
	req.CheckoutURL = strings.TrimSpace(req.CheckoutURL)
	s.canonicalizeSessionDomain(sess)
	if !validAgentCheckoutURL(req.CheckoutURL, sess.Domain) {
		writeError(w, "a checkout_url of the linked Vinted domain is required", 400)
		return
	}

	s.storeCheckoutLink(userID, sess, session.CheckoutLink{
		ItemID:        req.ItemID,
		SellerID:      req.SellerID,
		TransactionID: req.TransactionID,
		PurchaseID:    strings.TrimSpace(req.PurchaseID),
		CheckoutURL:   strings.TrimSpace(req.CheckoutURL),
		PaymentURL:    strings.TrimSpace(req.PaymentURL),
		Status:        firstNonEmpty(strings.TrimSpace(req.Status), "checkout_ready"),
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	})

	writeJSON(w, 200, map[string]interface{}{"status": "stored"})
}

func (s *Server) handleFavorites(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	page := r.URL.Query().Get("page")
	favs, err := client.GetFavourites(sess.VintedUserID, page)
	if err != nil {
		writeError(w, "failed to fetch favorites: "+err.Error(), 502)
		return
	}

	client.EnrichFavorites(favs)

	s.persistIfRefreshed(sess, client)
	writeJSON(w, 200, favs)
}

func (s *Server) handleWardrobe(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	page := 1
	if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			page = parsed
		}
	}

	perPage := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("per_page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 100 {
			perPage = parsed
		}
	}

	order := strings.TrimSpace(r.URL.Query().Get("order"))
	if order == "" {
		order = "relevance"
	}

	wardrobe, err := client.GetWardrobe(sess.VintedUserID, page, perPage, order)
	if err != nil {
		writeError(w, "failed to fetch wardrobe: "+err.Error(), 502)
		return
	}

	s.persistIfRefreshed(sess, client)
	writeJSON(w, 200, wardrobe)
}

func (s *Server) handleBrandSearch(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("X-User-ID")) == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		query = strings.TrimSpace(r.URL.Query().Get("q"))
	}
	if query == "" {
		writeError(w, "query is required", 400)
		return
	}

	catalogIDs := queryStringList(r.URL.Query(), "catalog_ids", "catalog_ids[]", "catalog[]")
	region := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("region")))
	if region == "" {
		region = "de"
	}
	domain, known := vinted.DomainForRegion(region)
	if !known {
		writeError(w, "unsupported Vinted region", 400)
		return
	}

	client, err := vinted.NewClient(&session.VintedSession{Domain: domain})
	if err != nil {
		writeError(w, "failed to create regional Vinted client", 500)
		return
	}

	brands, err := client.SearchBrands(catalogIDs, query)
	if err != nil {
		log.Printf("[server] search brands failed: %v", err)
		writeError(w, "failed to search brands", 502)
		return
	}
	writeJSON(w, 200, map[string]interface{}{"brands": brands})
}

func (s *Server) handleBrandResolve(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("X-User-ID")) == "" {
		writeError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		BrandURL string `json:"brand_url"`
		Region   string `json:"region"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&request); err != nil {
		writeError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	request.BrandURL = strings.TrimSpace(request.BrandURL)
	if request.BrandURL == "" {
		writeError(w, "brand_url is required", http.StatusBadRequest)
		return
	}
	region := strings.ToLower(strings.TrimSpace(request.Region))
	if region == "" {
		region = "de"
	}
	domain, known := vinted.DomainForRegion(region)
	if !known {
		writeError(w, "unsupported Vinted region", http.StatusBadRequest)
		return
	}
	if _, _, err := vinted.ParseVintedBrandURL(request.BrandURL); err != nil {
		writeError(w, err.Error(), http.StatusBadRequest)
		return
	}

	client, err := vinted.NewClient(&session.VintedSession{Domain: domain})
	if err != nil {
		writeError(w, "failed to create regional Vinted client", http.StatusInternalServerError)
		return
	}
	brand, err := client.ResolveBrandPage(request.BrandURL)
	if err != nil {
		log.Printf("[vinted] brand page validation failed for domain=%s: %v", domain, err)
		writeError(w, "Vinted brand page could not be validated", http.StatusUnprocessableEntity)
		return
	}

	writeJSON(w, http.StatusOK, brand)
}

func (s *Server) handlePlatformSearch(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("X-User-ID")) == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		query = strings.TrimSpace(r.URL.Query().Get("q"))
	}
	if query == "" {
		writeError(w, "query is required", 400)
		return
	}

	catalogIDs := queryStringList(r.URL.Query(), "catalog_ids", "catalog_ids[]", "catalog[]")
	if len(catalogIDs) == 0 {
		catalogIDs = []string{"3002"}
	}

	region := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("region")))
	if region == "" {
		region = "de"
	}
	domain, known := vinted.DomainForRegion(region)
	if !known {
		writeError(w, "unsupported Vinted region", 400)
		return
	}

	client, err := vinted.NewClient(&session.VintedSession{Domain: domain})
	if err != nil {
		writeError(w, "failed to create regional Vinted client", 500)
		return
	}

	platforms, err := client.SearchPlatforms(catalogIDs, query)
	if err != nil {
		log.Printf("[server] search platforms failed: %v", err)
		writeError(w, "failed to search platforms", 502)
		return
	}
	writeJSON(w, 200, map[string]interface{}{"platforms": platforms})
}

func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	perPage := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("per_page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 100 {
			perPage = parsed
		}
	}

	cursor := r.URL.Query().Get("cursor")
	if cursor != "" && !vinted.ValidInboxCursor(cursor) {
		writeError(w, "invalid cursor", 400)
		return
	}

	inbox, err := client.GetInbox(perPage, cursor)
	if err != nil {
		writeMessagingError(w, "fetch inbox", err)
		return
	}

	s.persistIfRefreshed(sess, client)
	writeJSON(w, 200, inbox)
}

// writeMessagingError answers a failed messaging request with a fixed,
// sanitized message. It never changes the linked session's status: the
// messaging API host is new and a refusal there is not proof that the
// session itself expired.
func writeMessagingError(w http.ResponseWriter, action string, err error) {
	log.Printf("[server] %s failed: %v", action, err)
	switch {
	case errors.Is(err, vinted.ErrInvalidConversationID):
		writeError(w, "invalid conversation id", http.StatusBadRequest)
	case errors.Is(err, vinted.ErrInvalidInboxCursor):
		writeError(w, "invalid cursor", http.StatusBadRequest)
	case vinted.UpstreamStatus(err) == http.StatusTooManyRequests:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Vinted messaging is temporarily rate limited.",
			"code":  "vinted_rate_limited",
		})
	case vinted.UpstreamStatus(err) == http.StatusNotFound && (action == "fetch conversation" || action == "send reply"):
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": "This Vinted conversation was not found.",
			"code":  "vinted_conversation_not_found",
		})
	case vinted.UpstreamStatus(err) == http.StatusUnauthorized || vinted.UpstreamStatus(err) == http.StatusForbidden:
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": "Vinted refused the messaging request for the linked session.",
			"code":  "vinted_messaging_rejected",
		})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": "Vinted messaging is temporarily unavailable.",
			"code":  "vinted_messaging_unavailable",
		})
	}
}

// writeNotificationsError answers a failed notification request with a
// fixed, sanitized message. Like writeMessagingError it never changes the
// linked session's status: notifications are an auxiliary read on the API
// host, and a refusal there does not prove the session itself expired. The
// account check owns that decision.
func writeNotificationsError(w http.ResponseWriter, err error) {
	log.Printf("[server] fetch notifications failed: %v", err)
	switch status := vinted.UpstreamStatus(err); status {
	case http.StatusTooManyRequests:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Vinted notifications are temporarily rate limited.",
			"code":  "vinted_rate_limited",
		})
	case http.StatusUnauthorized, http.StatusForbidden:
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": "Vinted refused the notification request for the linked session.",
			"code":  "vinted_notifications_rejected",
		})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": "Vinted notifications are temporarily unavailable.",
			"code":  "vinted_notifications_unavailable",
		})
	}
}

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	page := 1
	if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			page = parsed
		}
	}

	perPage := 5
	if raw := strings.TrimSpace(r.URL.Query().Get("per_page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 50 {
			perPage = parsed
		}
	}

	notifications, err := client.GetNotifications(page, perPage)
	if err != nil {
		writeNotificationsError(w, err)
		return
	}

	s.persistIfRefreshed(sess, client)
	writeJSON(w, 200, notifications)
}

func (s *Server) handleConversationReplies(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	conversationID := r.PathValue("id")
	if !vinted.ValidConversationID(conversationID) {
		writeError(w, "invalid conversation id", 400)
		return
	}

	detail, err := client.GetConversation(conversationID)
	if err != nil {
		writeMessagingError(w, "fetch conversation", err)
		return
	}

	detail.CurrentUserID = sess.VintedUserID

	s.persistIfRefreshed(sess, client)
	writeJSON(w, 200, detail)
}

func (s *Server) persistIfRefreshed(original *session.VintedSession, client *vinted.Client) {
	s.persistSessionIfChanged(original, client.GetSession(), true)
}

func (s *Server) persistSessionIfChanged(original *session.VintedSession, updated *session.VintedSession, markHealthy bool) {
	if original == nil || updated == nil {
		return
	}
	tokenChanged := original.AccessToken != updated.AccessToken || original.RefreshToken != updated.RefreshToken
	if !sessionChanged(original, updated) {
		return
	}

	if markHealthy {
		now := time.Now().UTC().Format(time.RFC3339)
		updated.Status = "active"
		updated.LastCheck = now
		updated.LastValidAt = now
		updated.InvalidReason = ""
		if tokenChanged {
			updated.LastRefreshAt = now
		}
	}

	stored, err := s.sessions.StoreIfCurrent(*original, *updated)
	if err != nil {
		log.Printf("[server] failed to persist session for user %s: %v", updated.UserID, err)
		return
	}
	if !stored {
		log.Printf("[server] session for user %s changed during the request; update discarded", updated.UserID)
		return
	}

	log.Printf("[server] persisted session update for user %s", updated.UserID)
}

func sessionChanged(original *session.VintedSession, updated *session.VintedSession) bool {
	return original.AccessToken != updated.AccessToken ||
		original.RefreshToken != updated.RefreshToken ||
		original.CookieHeader != updated.CookieHeader ||
		original.CsrfToken != updated.CsrfToken ||
		original.AnonID != updated.AnonID ||
		original.WarmedAt != updated.WarmedAt ||
		original.Status != updated.Status ||
		original.LastCheck != updated.LastCheck ||
		original.LastRefreshAt != updated.LastRefreshAt ||
		original.LastValidAt != updated.LastValidAt ||
		original.InvalidReason != updated.InvalidReason
}

func (s *Server) storeCheckoutLink(userID string, sess *session.VintedSession, link session.CheckoutLink) {
	if userID == "" || sess == nil {
		return
	}
	if strings.TrimSpace(link.CheckoutURL) == "" && strings.TrimSpace(link.PaymentURL) == "" {
		return
	}
	if link.Domain == "" {
		link.Domain = sess.Domain
	}
	if link.CreatedAt == "" {
		link.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := s.sessions.AddCheckoutLink(userID, link); err != nil {
		log.Printf("[server] failed to store checkout link for user %s: %v", userID, err)
	}
}

type sendMessageRequest struct {
	ItemID   int64  `json:"item_id"`
	SellerID int64  `json:"seller_id"`
	Message  string `json:"message"`
}

type replyToConversationRequest struct {
	ConversationID string `json:"conversation_id"`
	Message        string `json:"message"`
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	var req sendMessageRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	if req.ItemID <= 0 {
		writeError(w, "item_id is required", 400)
		return
	}
	if req.SellerID <= 0 {
		writeError(w, "seller_id is required", 400)
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		writeError(w, "message is required", 400)
		return
	}
	if len(msg) > 2000 {
		writeError(w, "message too long (max 2000 characters)", 400)
		return
	}

	conversationID, err := client.SendMessage(req.ItemID, req.SellerID, msg)
	if err != nil {
		s.persistSessionIfChanged(sess, client.GetSession(), false)
		writeSendMessageError(w, err)
		return
	}

	s.persistIfRefreshed(sess, client)
	writeJSON(w, 200, map[string]interface{}{"status": "sent", "item_id": req.ItemID, "conversation_id": conversationID})
}

// writeSendMessageError keeps a created conversation distinct from a failed
// start: the conversation exists, the text was not sent and is not retried,
// so the member decides whether to send it again.
func writeSendMessageError(w http.ResponseWriter, err error) {
	var created *vinted.ConversationCreatedError
	if errors.As(err, &created) {
		log.Printf("[server] send message: conversation created, first message failed: %v", created.Err)
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error":           "The Vinted conversation was created, but the message was not sent.",
			"code":            "vinted_message_not_sent",
			"conversation_id": created.ConversationID,
		})
		return
	}
	writeMessagingError(w, "send message", err)
}

func (s *Server) handleReplyToConversation(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	var req replyToConversationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	if !vinted.ValidConversationID(req.ConversationID) {
		writeError(w, "conversation_id must be a conversation UUID", 400)
		return
	}

	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		writeError(w, "message is required", 400)
		return
	}
	if len(msg) > 2000 {
		writeError(w, "message too long (max 2000 characters)", 400)
		return
	}

	if err := client.ReplyToConversation(req.ConversationID, msg); err != nil {
		writeMessagingError(w, "send reply", err)
		return
	}

	s.persistIfRefreshed(sess, client)

	writeJSON(w, 200, map[string]interface{}{"status": "sent", "conversation_id": req.ConversationID})
}

type sendOfferRequest struct {
	ItemID   int64  `json:"item_id"`
	SellerID int64  `json:"seller_id"`
	Price    string `json:"price"`
	Currency string `json:"currency"`
}

func (s *Server) handleSendOffer(w http.ResponseWriter, r *http.Request) {
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}

	var req sendOfferRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, "invalid request body", 400)
		return
	}

	if req.ItemID <= 0 {
		writeError(w, "item_id is required", 400)
		return
	}
	if req.SellerID <= 0 {
		writeError(w, "seller_id is required", 400)
		return
	}
	if req.Price == "" {
		writeError(w, "price is required", 400)
		return
	}
	if req.Currency == "" {
		req.Currency = "EUR" // default
	}
	if !vinted.ValidOffer(req.Price, req.Currency) {
		writeError(w, "price must be a decimal with at most two decimal places and currency a three-letter code", 400)
		return
	}

	if err := client.SendOffer(req.ItemID, req.SellerID, req.Price, req.Currency); err != nil {
		s.persistSessionIfChanged(sess, client.GetSession(), false)
		writeSendOfferError(w, err)
		return
	}

	s.persistIfRefreshed(sess, client)

	writeJSON(w, 200, map[string]interface{}{"status": "sent", "item_id": req.ItemID, "price": req.Price})
}

// writeSendOfferError keeps an unconfirmed offer distinct from a failed
// start. The offer request is never retried; only Vinted's error enum is
// passed on, never its free text.
func writeSendOfferError(w http.ResponseWriter, err error) {
	if errors.Is(err, vinted.ErrInvalidOffer) {
		writeError(w, "invalid offer", http.StatusBadRequest)
		return
	}
	var unconfirmed *vinted.OfferNotConfirmedError
	if !errors.As(err, &unconfirmed) {
		writeMessagingError(w, "send offer", err)
		return
	}
	log.Printf("[server] send offer: offer request not confirmed: %v", unconfirmed.Err)
	if vinted.UpstreamStatus(err) == http.StatusTooManyRequests {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Vinted rate limited the offer; no offer was confirmed.",
			"code":  "vinted_rate_limited",
		})
		return
	}
	body := map[string]string{
		"error": "Vinted did not confirm the offer.",
		"code":  "vinted_offer_not_confirmed",
	}
	if unconfirmed.ConversationID != "" {
		body["conversation_id"] = unconfirmed.ConversationID
	}
	var upstream *vinted.UpstreamHTTPError
	if errors.As(err, &upstream) && upstream.MessageCode != "" {
		body["vinted_code"] = upstream.MessageCode
	}
	writeJSON(w, http.StatusBadGateway, body)
}

// refreshFailureMessage returns a message without storage or transport
// details. Typed Vinted errors carry only fixed text and status codes.
func refreshFailureMessage(err error) string {
	switch {
	case errors.Is(err, errRefreshInProgress), errors.Is(err, errSessionChanged):
		return "token refresh failed: " + err.Error()
	case vinted.UpstreamStatus(err) != 0:
		return "token refresh failed: " + err.Error()
	default:
		return "token refresh failed"
	}
}

func (s *Server) handleRefreshToken(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", 401)
		return
	}

	sess, err := s.sessions.Get(userID)
	if err != nil {
		writeError(w, "session fetch error", 500)
		return
	}
	if sess == nil {
		writeError(w, "no linked Vinted account", 404)
		return
	}
	if sess.BrowserLinked {
		writeError(w, "browser-linked Vinted sessions are refreshed by the browser extension", 400)
		return
	}
	if sess.RefreshToken == "" {
		writeError(w, "no refresh token available — please re-link with a refresh token", 400)
		return
	}

	updated, _, err := s.refreshSessionWithLock(userID, sess)
	if err != nil {
		log.Printf("[refresh] token refresh failed for user %s: %v", userID, err)
		writeError(w, refreshFailureMessage(err), 502)
		return
	}

	log.Printf("[refresh] token refreshed for user %s (@%s)", userID, updated.VintedName)

	writeJSON(w, 200, map[string]interface{}{
		"status":      "refreshed",
		"vinted_name": updated.VintedName,
		"vinted_id":   updated.VintedUserID,
		"domain":      updated.Domain,
	})
}
