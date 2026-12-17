package vinted

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"vintrack-vinted/internal/session"

	http "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/cookiejar"
	tls_client "github.com/bogdanfinn/tls-client"
)

const defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36"
const defaultSecChUA = `"Google Chrome";v="152", "Chromium";v="152", "Not_A Brand";v="99"`
const warmupReuseWindow = 10 * time.Minute
const maxWarmupResponseBytes = 2 * 1024 * 1024
const maxFilterSearchResponseBytes = 512 * 1024
const maxBrandPageInspectionBytes = 512 * 1024
const maxBrandPageRedirects = 3
const maxCheckoutSafeID int64 = 1<<53 - 1

type Client struct {
	httpClient      vintedHTTPClient
	session         *session.VintedSession
	csrfToken       string
	anonID          string
	warmedUp        bool
	catalogWarmedUp bool
}

type vintedHTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
	GetCookies(u *url.URL) []*http.Cookie
	SetCookies(u *url.URL, cookies []*http.Cookie)
	GetFollowRedirect() bool
	SetFollowRedirect(followRedirect bool)
}

func NewClient(sess *session.VintedSession) (*Client, error) {
	return newClient(sess, nil)
}

func newClient(sess *session.VintedSession, extra []tls_client.HttpClientOption) (*Client, error) {
	if sess == nil || !IsSupportedAccountDomain(sess.Domain) {
		return nil, errors.New("unsupported Vinted domain")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}

	options := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(15),
		tls_client.WithClientProfile(profileForUserAgent(sess.UserAgent)),
		tls_client.WithCookieJar(jar),
	}
	options = append(options, extra...)

	httpClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), options...)
	if err != nil {
		return nil, fmt.Errorf("create tls client: %w", err)
	}

	sessCopy := *sess
	return &Client{httpClient: httpClient, session: &sessCopy}, nil
}

// Close releases the client's idle connections. A client is built for one
// request; without this its keep-alive connections outlive that request.
func (c *Client) Close() {
	if closer, ok := c.httpClient.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (c *Client) userAgent() string {
	if strings.TrimSpace(c.session.UserAgent) != "" {
		return strings.TrimSpace(c.session.UserAgent)
	}
	return defaultUserAgent
}

func (c *Client) injectStoredCookies() {
	if strings.TrimSpace(c.session.CookieHeader) == "" {
		return
	}
	domainURL, _ := url.Parse(fmt.Sprintf("https://%s/", c.session.Domain))
	cookies := parseCookieHeader(c.session.CookieHeader)
	// The browser holds datadome for the whole regional site, so Vinted's api
	// host receives it too. Every other synced cookie stays on the account host.
	if host := authCookieHost(c.session.Domain); IsSupportedAccountDomain(c.session.Domain) && strings.HasPrefix(host, "www.") {
		for _, cookie := range cookies {
			if cookie.Name == "datadome" {
				cookie.Domain = "." + strings.TrimPrefix(host, "www.")
			}
		}
	}
	c.httpClient.SetCookies(domainURL, cookies)
}

func (c *Client) injectCachedSessionContext() {
	if strings.TrimSpace(c.session.CsrfToken) != "" {
		c.csrfToken = strings.TrimSpace(c.session.CsrfToken)
	}
	if strings.TrimSpace(c.session.AnonID) == "" {
		return
	}

	c.anonID = strings.TrimSpace(c.session.AnonID)
	domainURL, _ := url.Parse(fmt.Sprintf("https://%s/", c.session.Domain))
	c.httpClient.SetCookies(domainURL, []*http.Cookie{{
		Name:  "anon_id",
		Value: c.anonID,
		Path:  "/",
	}})
}

func (c *Client) injectAuthCookie() {
	if strings.TrimSpace(c.session.AccessToken) == "" && strings.TrimSpace(c.session.RefreshToken) == "" {
		return
	}

	authHost := authCookieHost(c.session.Domain)
	domainURL, _ := url.Parse(fmt.Sprintf("https://%s/", authHost))
	cookies := make([]*http.Cookie, 0, 6)
	for _, domain := range authCookieDomains(authHost) {
		cookies = append(cookies,
			authCookie("access_token_web", c.session.AccessToken, domain),
			authCookie("refresh_token_web", c.session.RefreshToken, domain),
		)
	}
	c.httpClient.SetCookies(domainURL, cookies)
}

func authCookieDomains(domain string) []string {
	host := authCookieHost(domain)
	if host == "" {
		return []string{""}
	}

	return []string{"", "." + host, "." + strings.TrimPrefix(host, "www.")}
}

func authCookieHost(domain string) string {
	host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if host == "" || strings.HasPrefix(host, "www.") {
		return host
	}
	return "www." + host
}

func authCookie(name, value, domain string) *http.Cookie {
	cookie := &http.Cookie{
		Name:     name,
		Value:    strings.TrimSpace(value),
		Path:     "/",
		Domain:   domain,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
	if cookie.Value == "" {
		cookie.Expires = time.Unix(1, 0).UTC()
		cookie.MaxAge = -1
	}
	return cookie
}

func (c *Client) apiHeaders() http.Header {
	now := time.Now().UnixMilli()
	h := http.Header{
		"User-Agent":      {c.userAgent()},
		"Accept":          {"application/json, text/plain, */*"},
		"Accept-Language": {"de-DE,de;q=0.9,en-US;q=0.8,en;q=0.7"},
		"Cache-Control":   {"no-cache"},
		"Pragma":          {"no-cache"},
		"Locale":          {c.locale()},
		"X-Platform":      {"web"},
		"X-Portal":        {c.portal()},
		"X-Debug-Info":    {"v4"},
		"X-Local-Time":    {strconv.FormatInt(now, 10)},
		"Origin":          {fmt.Sprintf("https://%s", c.session.Domain)},
		"Referer":         {fmt.Sprintf("https://%s/", c.session.Domain)},
		"Sec-Fetch-Dest":  {"empty"},
		"Sec-Fetch-Mode":  {"cors"},
		"Sec-Fetch-Site":  {"same-origin"},
	}
	c.setClientHints(h)
	if c.csrfToken != "" {
		h.Set("X-Csrf-Token", c.csrfToken)
	}
	if c.anonID != "" {
		h.Set("X-Anon-Id", c.anonID)
	}
	return h
}

func (c *Client) portal() string {
	switch {
	case strings.Contains(c.session.Domain, "vinted.de"):
		return "de"
	case strings.Contains(c.session.Domain, "vinted.fr"):
		return "fr"
	case strings.Contains(c.session.Domain, "vinted.es"):
		return "es"
	case strings.Contains(c.session.Domain, "vinted.it"):
		return "it"
	case strings.Contains(c.session.Domain, "vinted.nl"):
		return "nl"
	case strings.Contains(c.session.Domain, "vinted.pl"):
		return "pl"
	case strings.Contains(c.session.Domain, "vinted.co.uk"):
		return "uk"
	case strings.Contains(c.session.Domain, "vinted.ie"):
		return "ie"
	case strings.Contains(c.session.Domain, "vinted.cz"):
		return "cz"
	case strings.Contains(c.session.Domain, "vinted.com"):
		return "com"
	default:
		return "de"
	}
}

func (c *Client) apiHeadersWithBody() http.Header {
	h := c.apiHeaders()
	h.Set("Content-Type", "application/json")
	return h
}

func (c *Client) locale() string {
	switch {
	case strings.Contains(c.session.Domain, "vinted.de"):
		return "de-DE"
	case strings.Contains(c.session.Domain, "vinted.fr"):
		return "fr-FR"
	case strings.Contains(c.session.Domain, "vinted.es"):
		return "es-ES"
	case strings.Contains(c.session.Domain, "vinted.it"):
		return "it-IT"
	case strings.Contains(c.session.Domain, "vinted.nl"):
		return "nl-NL"
	case strings.Contains(c.session.Domain, "vinted.pl"):
		return "pl-PL"
	case strings.Contains(c.session.Domain, "vinted.co.uk"):
		return "en-GB"
	case strings.Contains(c.session.Domain, "vinted.ie"):
		return "en-IE"
	case strings.Contains(c.session.Domain, "vinted.cz"):
		return "cs-CZ"
	case strings.Contains(c.session.Domain, "vinted.com"):
		return "en-US"
	default:
		return "de-DE"
	}
}

func (c *Client) WarmUp() error {
	return c.warmUpPage("/", false)
}

func (c *Client) ForceWarmUp() error {
	return c.warmUpPage("/", true)
}

func (c *Client) ForceCatalogWarmUp() error {
	return c.warmUpPage("/catalog", true)
}

func (c *Client) warmUpPage(pagePath string, force bool) error {
	isCatalog := pagePath == "/catalog"
	if !force && ((!isCatalog && c.warmedUp) || (isCatalog && c.catalogWarmedUp)) {
		return nil
	}

	if force {
		c.warmedUp = false
		c.catalogWarmedUp = false
		c.csrfToken = ""
		c.anonID = ""
	}

	c.injectStoredCookies()
	c.injectAuthCookie()
	if !force {
		c.injectCachedSessionContext()
	}

	if !force && !isCatalog && c.canReuseWarmup() {
		c.warmedUp = true
		log.Printf("[vinted] reused cached warmup for %s, csrf=%v, anon_id=%v", c.session.Domain, c.csrfToken != "", c.anonID != "")
		return nil
	}

	u := fmt.Sprintf("https://%s%s", c.session.Domain, pagePath)
	req, _ := http.NewRequest("GET", u, nil)
	req.Header = http.Header{
		"User-Agent":      {c.userAgent()},
		"Accept":          {"text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"},
		"Accept-Language": {c.locale() + ",en;q=0.8"},
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("warmup %s: %w", pagePath, err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxWarmupResponseBytes+1))
	resp.Body.Close()
	if readErr != nil {
		return fmt.Errorf("read warmup %s: %w", pagePath, readErr)
	}
	if len(body) > maxWarmupResponseBytes {
		return fmt.Errorf("warmup %s response exceeds %d bytes", pagePath, maxWarmupResponseBytes)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusBadRequest {
		return withRetryAfter(vintedHTTPError("session warmup", resp.StatusCode, string(body)), resp.Header)
	}

	csrfPatterns := []*regexp.Regexp{
		regexp.MustCompile(`CSRF_TOKEN\\?":\s*\\?"([^"\\]+)`),
		regexp.MustCompile(`<meta\s+name="csrf-token"\s+content="([^"]+)"`),
		regexp.MustCompile(`<meta\s+content="([^"]+)"\s+name="csrf-token"`),
		regexp.MustCompile(`"csrfToken"\s*:\s*"([^"]+)"`),
		regexp.MustCompile(`"csrf_token"\s*:\s*"([^"]+)"`),
	}
	for _, re := range csrfPatterns {
		if m := re.FindSubmatch(body); len(m) > 1 {
			c.csrfToken = string(m[1])
			log.Printf("[vinted] extracted CSRF token")
			break
		}
	}
	if c.csrfToken == "" {
		log.Printf("[vinted] WARNING: no CSRF token found in homepage HTML (body length: %d)", len(body))
	}

	domainURL, _ := url.Parse(fmt.Sprintf("https://%s/", c.session.Domain))
	for _, ck := range c.httpClient.GetCookies(domainURL) {
		if ck.Name == "anon_id" {
			c.anonID = ck.Value
			break
		}
	}

	c.injectAuthCookie()
	c.rememberWarmupState()

	c.warmedUp = true
	if isCatalog {
		c.catalogWarmedUp = true
	}
	log.Printf("[vinted] warmup done for %s path=%s csrf=%v anon_id=%v", c.session.Domain, pagePath, c.csrfToken != "", c.anonID != "")
	return nil
}

func hasBrowserCheckoutCookie(header string) bool {
	for _, cookie := range parseCookieHeader(header) {
		if cookie.Name == "datadome" && cookie.Value != "" {
			return true
		}
	}
	return false
}

func (c *Client) canReuseWarmup() bool {
	// A linked browser context is already warmed up. Replacing its CSRF/cookie
	// continuity with a server homepage fetch after ten minutes can invalidate
	// an otherwise valid session. Keep it until Vinted rejects or refreshes it;
	// this does not extend the access token or cookie expiry.
	if c.session.BrowserLinked && c.csrfToken != "" && c.session.UserAgent != "" &&
		hasBrowserCheckoutCookie(c.session.CookieHeader) {
		return true
	}
	warmedAt := strings.TrimSpace(c.session.WarmedAt)
	if warmedAt == "" {
		return false
	}

	parsed, err := time.Parse(time.RFC3339, warmedAt)
	if err != nil {
		return false
	}
	if time.Since(parsed) > warmupReuseWindow {
		return false
	}

	return c.csrfToken != "" || c.anonID != "" || strings.TrimSpace(c.session.CookieHeader) != ""
}

func (c *Client) rememberWarmupState() {
	if c.csrfToken != "" {
		c.session.CsrfToken = c.csrfToken
	}
	if c.anonID != "" {
		c.session.AnonID = c.anonID
	}
	c.session.WarmedAt = time.Now().UTC().Format(time.RFC3339)

	domainURL, _ := url.Parse(fmt.Sprintf("https://%s/", c.session.Domain))
	serialized := serializeCookies(c.httpClient.GetCookies(domainURL))
	if serialized != "" {
		c.session.CookieHeader = serialized
	}
}

func (c *Client) GetAccessToken() string {
	return c.session.AccessToken
}

type AccountInfo struct {
	ID          int64   `json:"id"`
	Login       string  `json:"login"`
	PhotoURL    string  `json:"photo_url"`
	ItemCount   int     `json:"item_count"`
	GivenRating float64 `json:"feedback_reputation"`
	CountryCode string  `json:"country_title"`
}

type SellerInfo struct {
	Location string
	Rating   string
}

type sellerInfoCache struct {
	mu    sync.RWMutex
	cache map[int64]sellerInfoCacheEntry
}

var globalSellerCache = &sellerInfoCache{
	cache: make(map[int64]sellerInfoCacheEntry),
}

const (
	// A seller's rating and location change slowly, but not never.
	sellerInfoCacheTTL        = 6 * time.Hour
	sellerInfoCacheMaxEntries = 5000
	// maxUpstreamBodyBytes bounds every account API response held in memory.
	maxUpstreamBodyBytes = 8 * 1024 * 1024
)

type sellerInfoCacheEntry struct {
	info     SellerInfo
	storedAt time.Time
}

func (c *sellerInfoCache) Get(userID int64) (SellerInfo, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry, ok := c.cache[userID]
	if !ok || time.Since(entry.storedAt) > sellerInfoCacheTTL {
		return SellerInfo{}, false
	}
	return entry.info, true
}

func (c *sellerInfoCache) Set(userID int64, info SellerInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.cache[userID]; !exists && len(c.cache) >= sellerInfoCacheMaxEntries {
		now := time.Now()
		for id, entry := range c.cache {
			if now.Sub(entry.storedAt) > sellerInfoCacheTTL {
				delete(c.cache, id)
			}
		}
		// Still full of live entries: drop an arbitrary tenth rather than
		// growing without limit.
		for id := range c.cache {
			if len(c.cache) < sellerInfoCacheMaxEntries*9/10 {
				break
			}
			delete(c.cache, id)
		}
	}
	c.cache[userID] = sellerInfoCacheEntry{info: info, storedAt: time.Now()}
}

// readUpstreamBody reads an account API response with an upper bound, so a
// misbehaving upstream cannot make the service buffer an arbitrary amount.
func readUpstreamBody(reader io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, maxUpstreamBodyBytes+1))
	if err != nil {
		return body, err
	}
	if len(body) > maxUpstreamBodyBytes {
		return nil, errors.New("Vinted response exceeded size limit")
	}
	return body, nil
}

type VintedPrice struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency_code"`
}

type VintedPhoto struct {
	ID             int64  `json:"id,omitempty"`
	Orientation    int    `json:"orientation,omitempty"`
	ImageNo        int    `json:"image_no,omitempty"`
	Width          int    `json:"width,omitempty"`
	Height         int    `json:"height,omitempty"`
	IsMain         bool   `json:"is_main,omitempty"`
	Url            string `json:"url"`
	FullSizeURL    string `json:"full_size_url,omitempty"`
	HighResolution struct {
		ID          string `json:"id,omitempty"`
		Timestamp   int64  `json:"timestamp,omitempty"`
		Orientation int    `json:"orientation,omitempty"`
	} `json:"high_resolution,omitempty"`
}

type VintedUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

type FavoritesPagination struct {
	CurrentPage   int         `json:"current_page"`
	TotalPages    int         `json:"total_pages"`
	TotalEntries  int         `json:"total_entries"`
	PerPage       int         `json:"per_page"`
	NextPageToken interface{} `json:"next_page_token,omitempty"`
}

type FavoritesItem struct {
	ID             int64         `json:"id"`
	Title          string        `json:"title"`
	Price          VintedPrice   `json:"price"`
	TotalItemPrice *VintedPrice  `json:"total_item_price,omitempty"`
	Url            string        `json:"url"`
	Photo          VintedPhoto   `json:"photo"`
	Photos         []VintedPhoto `json:"photos,omitempty"`
	SizeTitle      string        `json:"size_title"`
	BrandTitle     string        `json:"brand_title,omitempty"`
	Status         string        `json:"status"`
	User           VintedUser    `json:"user"`
	Location       string        `json:"location,omitempty"`
	Rating         string        `json:"rating,omitempty"`
}

type VintedItemDetailResponse struct {
	Item struct {
		ID                    int64           `json:"id"`
		Title                 string          `json:"title"`
		Description           string          `json:"description"`
		BrandID               int64           `json:"brand_id"`
		Brand                 string          `json:"brand"`
		SizeID                int64           `json:"size_id"`
		CatalogID             int64           `json:"catalog_id"`
		ISBN                  *string         `json:"isbn"`
		IsUnisex              bool            `json:"is_unisex"`
		PriceNumeric          *float64        `json:"price_numeric"`
		Price                 VintedPrice     `json:"price"`
		Currency              string          `json:"currency"`
		PackageSizeID         int64           `json:"package_size_id"`
		ShipmentPrices        interface{}     `json:"shipment_prices"`
		ColorIDs              []int64         `json:"color_ids"`
		ItemAttributes        []ItemAttribute `json:"item_attributes"`
		Photos                []VintedPhoto   `json:"photos"`
		TotalItemPrice        *VintedPrice    `json:"total_item_price"`
		MeasurementLength     interface{}     `json:"measurement_length"`
		MeasurementWidth      interface{}     `json:"measurement_width"`
		Manufacturer          interface{}     `json:"manufacturer"`
		ManufacturerLabelling interface{}     `json:"manufacturer_labelling"`
		User                  struct {
			ID                 int64   `json:"id"`
			Login              string  `json:"login"`
			CountryTitle       string  `json:"country_title"`
			CountryCode        string  `json:"country_iso_code"`
			FeedbackCount      int     `json:"feedback_count"`
			FeedbackReputation float64 `json:"feedback_reputation"`
		} `json:"user"`
	} `json:"item"`
}

type FavoritesResponse struct {
	Items      []FavoritesItem     `json:"items"`
	Pagination FavoritesPagination `json:"pagination"`
}

type ItemAttribute struct {
	Code string  `json:"code"`
	IDs  []int64 `json:"ids,omitempty"`
}

type WardrobePagination struct {
	CurrentPage  int `json:"current_page"`
	TotalPages   int `json:"total_pages"`
	TotalEntries int `json:"total_entries"`
	PerPage      int `json:"per_page"`
}

type WardrobePushUp struct {
	NextPushUpTime string `json:"next_push_up_time"`
}

type WardrobeItem struct {
	ID                int64           `json:"id"`
	Title             string          `json:"title"`
	Brand             string          `json:"brand,omitempty"`
	IsDraft           bool            `json:"is_draft"`
	IsClosed          bool            `json:"is_closed"`
	IsReserved        bool            `json:"is_reserved"`
	IsHidden          bool            `json:"is_hidden"`
	Promoted          bool            `json:"promoted"`
	CanPushUp         bool            `json:"can_push_up"`
	CanEdit           bool            `json:"can_edit"`
	StatsVisible      bool            `json:"stats_visible"`
	ViewCount         int             `json:"view_count"`
	FavouriteCount    int             `json:"favourite_count"`
	Status            string          `json:"status"`
	Size              string          `json:"size"`
	URL               string          `json:"url"`
	Path              string          `json:"path"`
	ItemClosingAction *string         `json:"item_closing_action"`
	Price             VintedPrice     `json:"price"`
	ServiceFee        *VintedPrice    `json:"service_fee"`
	TotalItemPrice    *VintedPrice    `json:"total_item_price"`
	PushUp            *WardrobePushUp `json:"push_up"`
	Photos            []VintedPhoto   `json:"photos"`
}

type WardrobeResponse struct {
	Items      []WardrobeItem      `json:"items"`
	Pagination *WardrobePagination `json:"pagination,omitempty"`
}

type InboxUserPhoto struct {
	URL string `json:"url"`
}

type InboxUser struct {
	ID    int64           `json:"id"`
	Login string          `json:"login"`
	Photo *InboxUserPhoto `json:"photo,omitempty"`
}

type InboxItemPhoto struct {
	ID  int64  `json:"id"`
	URL string `json:"url"`
}

type InboxConversation struct {
	ID                   int64            `json:"id"`
	ItemCount            int              `json:"item_count"`
	IsDeletionRestricted bool             `json:"is_deletion_restricted"`
	Description          string           `json:"description"`
	Unread               bool             `json:"unread"`
	UpdatedAt            string           `json:"updated_at"`
	OppositeUser         InboxUser        `json:"opposite_user"`
	ItemPhotos           []InboxItemPhoto `json:"item_photos"`
}

type InboxResponse struct {
	Code            int                 `json:"code,omitempty"`
	Conversations   []InboxConversation `json:"conversations"`
	Pagination      FavoritesPagination `json:"pagination"`
	WebsocketUserID string              `json:"websocket_user_id,omitempty"`
}

type NotificationPhoto struct {
	URL string `json:"url"`
}

type NotificationEntry struct {
	ID            string             `json:"id"`
	Body          string             `json:"body"`
	EntryType     int                `json:"entry_type"`
	IsRead        bool               `json:"is_read"`
	Link          string             `json:"link"`
	URL           string             `json:"url,omitempty"`
	Photo         *NotificationPhoto `json:"photo,omitempty"`
	SmallPhotoURL string             `json:"small_photo_url,omitempty"`
	SubjectID     int64              `json:"subject_id,omitempty"`
	UpdatedAt     string             `json:"updated_at,omitempty"`
	UserID        int64              `json:"user_id,omitempty"`
}

type NotificationsResponse struct {
	Code          int                 `json:"code,omitempty"`
	Notifications []NotificationEntry `json:"notifications"`
	Pagination    FavoritesPagination `json:"pagination"`
}

type FilterOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type BrandPageResolution struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	CanonicalURL string `json:"canonical_url"`
}

type filterSearchError struct {
	Operation  string
	StatusCode int
	Err        error
}

func (e *filterSearchError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s failed: %v", e.Operation, e.Err)
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("%s failed with HTTP %d", e.Operation, e.StatusCode)
	}
	return fmt.Sprintf("%s failed", e.Operation)
}

func (e *filterSearchError) Unwrap() error {
	return e.Err
}

type filterOptionEntry struct {
	ID    interface{} `json:"id"`
	Value interface{} `json:"value"`
	Code  interface{} `json:"code"`
	Title string      `json:"title"`
	Label string      `json:"label"`
	Name  string      `json:"name"`
}

type filterOptionsPayload struct {
	Options []filterOptionEntry `json:"options"`
	Filters []filterOptionEntry `json:"filters"`
	Facets  []filterOptionEntry `json:"facets"`
}

var brandSearchDomains = map[string]string{
	"de": "www.vinted.de",
	"fr": "www.vinted.fr",
	"it": "www.vinted.it",
	"es": "www.vinted.es",
	"nl": "www.vinted.nl",
	"pl": "www.vinted.pl",
	"pt": "www.vinted.pt",
	"be": "www.vinted.be",
	"at": "www.vinted.at",
	"lu": "www.vinted.lu",
	"uk": "www.vinted.co.uk",
	"ie": "www.vinted.ie",
	"cz": "www.vinted.cz",
	"sk": "www.vinted.sk",
	"lt": "www.vinted.lt",
	"se": "www.vinted.se",
	"dk": "www.vinted.dk",
	"ro": "www.vinted.ro",
	"hu": "www.vinted.hu",
	"hr": "www.vinted.hr",
	"fi": "www.vinted.fi",
	"us": "www.vinted.com",
}

// accountOnlyDomains are Vinted marketplaces an account can be linked on that
// have no entry in the brand search map.
var accountOnlyDomains = []string{
	"www.vinted.si",
	"www.vinted.ee",
	"www.vinted.lv",
	"www.vinted.gr",
}

// IsSupportedAccountDomain reports whether domain is a known Vinted
// marketplace host. Session tokens and cookies are attached to whatever host
// the session names, so a client is never built for anything else.
func IsSupportedAccountDomain(domain string) bool {
	host := strings.ToLower(strings.TrimSpace(domain))
	if host == "" {
		return false
	}
	if isSupportedBrandHost(host) {
		return true
	}
	for _, candidate := range accountOnlyDomains {
		if host == candidate || host == strings.TrimPrefix(candidate, "www.") {
			return true
		}
	}
	return false
}

func DomainForRegion(region string) (string, bool) {
	domain, ok := brandSearchDomains[strings.ToLower(strings.TrimSpace(region))]
	return domain, ok
}

func parseUserIDFromJWT(token string) (int64, string) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0, ""
	}
	payload := parts[1]
	switch len(payload) % 4 {
	case 2:
		payload += "=="
	case 3:
		payload += "="
	}
	decoded, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		return 0, ""
	}
	var claims map[string]interface{}
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return 0, ""
	}
	parseClaim := func(value interface{}) int64 {
		switch typed := value.(type) {
		case string:
			parsed, _ := strconv.ParseInt(typed, 10, 64)
			return parsed
		case float64:
			if typed > 0 && typed == float64(int64(typed)) {
				return int64(typed)
			}
		}
		return 0
	}

	var userID int64
	if actor, ok := claims["act"].(map[string]interface{}); ok {
		userID = parseClaim(actor["sub"])
	}
	if userID == 0 {
		userID = parseClaim(claims["sub"])
	}
	if userID == 0 {
		userID = parseClaim(claims["account_id"])
	}
	return userID, fmt.Sprintf("%d", userID)
}

// validateAccountAccess verifies a protected endpoint before profile metadata
// or JWT claims can be treated as evidence of an authenticated session.
// Vinted answers /api/v2/users/current only for a signed-in member (an
// anonymous token gets 403 access_denied). The former /api/v2/inbox check was
// retired by Vinted in December 2026 and now answers 404 for everyone.
// Keep the response in memory and never log response bodies.
func (c *Client) validateAccountAccess() error {
	req, err := http.NewRequest("GET", fmt.Sprintf("https://%s/api/v2/users/current", c.session.Domain), nil)
	if err != nil {
		return fmt.Errorf("create account validation request: %w", err)
	}
	req.Header = c.apiHeaders()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("account validation request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFilterSearchResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read account validation response: %w", err)
	}
	if len(body) > maxFilterSearchResponseBytes {
		return fmt.Errorf("account validation response exceeds limit")
	}
	if resp.StatusCode != http.StatusOK {
		log.Printf("[vinted] account validation response: %s", describeAccountResponse(resp.StatusCode, resp.Header.Get("Content-Type"), body))
		return withRetryAfter(vintedHTTPError("account validation", resp.StatusCode, string(body)), resp.Header)
	}
	var result struct {
		Code int `json:"code"`
		User *struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		} `json:"user"`
	}
	if json.Unmarshal(body, &result) != nil || result.Code != 0 || result.User == nil || result.User.ID <= 0 || strings.TrimSpace(result.User.Login) == "" {
		log.Printf("[vinted] account validation response has an unexpected shape: %s", describeAccountResponse(resp.StatusCode, resp.Header.Get("Content-Type"), body))
		return fmt.Errorf("account validation response is invalid")
	}
	return nil
}

func (c *Client) GetAccountInfo() (*AccountInfo, error) {
	if err := c.WarmUp(); err != nil {
		return nil, fmt.Errorf("account warmup: %w", err)
	}
	if err := c.validateAccountAccess(); err != nil {
		return nil, err
	}

	jwtUserID, _ := parseUserIDFromJWT(c.session.AccessToken)
	if jwtUserID > 0 {
		info, err := c.getAccountProfile(fmt.Sprintf("/api/v2/users/%d", jwtUserID), jwtUserID)
		// Only a missing profile route permits the compatibility fallback. Never
		// follow an access denial, challenge, rate limit or invalid response.
		if UpstreamStatus(err) != http.StatusNotFound {
			return info, err
		}
	}
	return c.getAccountProfile("/api/v2/users/current", jwtUserID)
}

func (c *Client) getAccountProfile(path string, expectedID int64) (*AccountInfo, error) {
	req, err := http.NewRequest("GET", "https://"+c.session.Domain+path, nil)
	if err != nil {
		return nil, fmt.Errorf("create account profile request: %w", err)
	}
	req.Header = c.apiHeaders()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch account profile: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFilterSearchResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read account profile: %w", err)
	}
	if len(body) > maxFilterSearchResponseBytes {
		return nil, fmt.Errorf("account profile response exceeds limit")
	}
	if resp.StatusCode != http.StatusOK {
		log.Printf("[vinted] account profile response: %s", describeAccountResponse(resp.StatusCode, resp.Header.Get("Content-Type"), body))
		return nil, withRetryAfter(vintedHTTPError("account profile", resp.StatusCode, string(body)), resp.Header)
	}

	var wrapper struct {
		Code int         `json:"code"`
		User AccountInfo `json:"user"`
	}
	if err := json.Unmarshal(body, &wrapper); err != nil || wrapper.Code != 0 {
		log.Printf("[vinted] account profile response has an unexpected shape: %s", describeAccountResponse(resp.StatusCode, resp.Header.Get("Content-Type"), body))
		return nil, fmt.Errorf("account profile response is invalid")
	}
	info := wrapper.User
	if info.ID == 0 {
		if err := json.Unmarshal(body, &info); err != nil {
			log.Printf("[vinted] account profile response has an unexpected shape: %s", describeAccountResponse(resp.StatusCode, resp.Header.Get("Content-Type"), body))
			return nil, fmt.Errorf("account profile response is invalid")
		}
	}
	if info.ID <= 0 || strings.TrimSpace(info.Login) == "" {
		log.Printf("[vinted] account profile response is incomplete: %s", describeAccountResponse(resp.StatusCode, resp.Header.Get("Content-Type"), body))
		return nil, fmt.Errorf("account profile response is incomplete")
	}
	if expectedID > 0 && info.ID != expectedID {
		return nil, fmt.Errorf("account profile does not match the authenticated token")
	}
	return &info, nil
}

var accountResponseKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,40}$`)

// describeAccountResponse summarises an account response for diagnostics:
// status, media type, body size and the names of its top-level JSON fields.
// Field values, free text and headers other than the media type are never
// included, so the result is safe to log.
func describeAccountResponse(statusCode int, contentType string, body []byte) string {
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	if mediaType == "" {
		mediaType = "unknown"
	}
	summary := fmt.Sprintf("status=%d type=%s bytes=%d", statusCode, mediaType, len(body))
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return summary + " json=false"
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		if accountResponseKeyPattern.MatchString(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	if len(keys) > 30 {
		keys = keys[:30]
	}
	return summary + " json=true keys=" + strings.Join(keys, ",")
}

func (c *Client) ValidateSession() bool {
	info, err := c.GetAccountInfo()
	if err != nil {
		log.Printf("[validate] session check failed: %v", err)
		return false
	}
	return info.ID > 0
}

func (c *Client) LikeItem(itemID int64) error {
	err := c.doLike(itemID)
	if err != nil && shouldAttemptTokenRefresh(err) && c.session.RefreshToken != "" {
		log.Printf("[vinted] like got 401, attempting token refresh...")
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return err
		}
		return c.doLike(itemID)
	}
	return err
}

func (c *Client) doLike(itemID int64) error {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before like: %v", err)
	}

	toggleURL := fmt.Sprintf("https://%s/api/v2/user_favourites/toggle", c.session.Domain)
	payload := map[string]interface{}{
		"type":            "item",
		"user_favourites": []int64{itemID},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("POST", toggleURL, strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create like request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("like request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)
	bodyStr := strings.TrimSpace(string(respBody))

	log.Printf("[vinted] POST user_favourites/toggle (like) -> %d (%d bytes)", resp.StatusCode, len(bodyStr))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		log.Printf("[vinted] Liked item %d", itemID)
		return nil
	}

	return vintedHTTPError("like", resp.StatusCode, bodyStr)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (c *Client) UnlikeItem(itemID int64) error {
	err := c.doUnlike(itemID)
	if err != nil && shouldAttemptTokenRefresh(err) && c.session.RefreshToken != "" {
		log.Printf("[vinted] unlike got 401, attempting token refresh...")
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return err
		}
		return c.doUnlike(itemID)
	}
	return err
}

func (c *Client) doUnlike(itemID int64) error {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before unlike: %v", err)
	}

	toggleURL := fmt.Sprintf("https://%s/api/v2/user_favourites/toggle", c.session.Domain)
	payload := map[string]interface{}{
		"type":            "item",
		"user_favourites": []int64{itemID},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("POST", toggleURL, strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create unlike request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("unlike request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)
	bodyStr := strings.TrimSpace(string(respBody))

	log.Printf("[vinted] POST user_favourites/toggle (unlike) -> %d (%d bytes)", resp.StatusCode, len(bodyStr))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	return vintedHTTPError("unlike", resp.StatusCode, bodyStr)
}

type BuyResponse struct {
	TransactionID int64  `json:"id"`
	Status        string `json:"status"`
	CheckoutURL   string `json:"checkout_url"`
}

// PrepareCheckout applies explicit delivery and payment preferences. Normal
// Oneclick stops before payment; opted-in auto-checkout may start payment once
// after validating the quote. Checkpoints prevent replay of uncertain mutations.
func (c *Client) PrepareCheckout(itemID, sellerID int64, save func(session.CheckoutLink) error, choices ...CheckoutPreferences) (*session.CheckoutLink, error) {
	preferences := CheckoutPreferences{}
	if len(choices) > 0 {
		preferences = choices[0]
	}
	return c.prepareCheckout(itemID, sellerID, save, preferences, false)
}

// ValidateCheckout runs the same full-checkout quote validation and checkpoints,
// but cannot dispatch a payment request, even with saved auto-checkout enabled.
func (c *Client) ValidateCheckout(itemID, sellerID int64, save func(session.CheckoutLink) error, preferences CheckoutPreferences) (*session.CheckoutLink, error) {
	return c.prepareCheckout(itemID, sellerID, save, preferences, true)
}

func (c *Client) prepareCheckout(itemID, sellerID int64, save func(session.CheckoutLink) error, preferences CheckoutPreferences, stopBeforePayment bool) (*session.CheckoutLink, error) {
	if !preferences.Valid() || (preferences.AutoCheckout != nil && !AutoCheckoutAllowed(c.session.Domain, preferences.Payment)) {
		return nil, fmt.Errorf("invalid checkout preferences")
	}
	if itemID <= 0 || sellerID <= 0 || sellerID == c.session.VintedUserID || save == nil {
		return nil, fmt.Errorf("invalid checkout target")
	}
	// A redirected mutation is a failure class of its own. Following it could
	// replay the body and session headers to another host.
	wasFollowing := c.httpClient.GetFollowRedirect()
	c.httpClient.SetFollowRedirect(false)
	defer c.httpClient.SetFollowRedirect(wasFollowing)
	// Per-step upstream durations in milliseconds, logged once per run so slow
	// checkouts can be attributed to a step. Durations only, never content.
	started := time.Now()
	var steps []string
	timed := func(name string, since time.Time) {
		steps = append(steps, fmt.Sprintf("%s=%d", name, time.Since(since).Milliseconds()))
	}
	defer func() {
		log.Printf("[checkout] timing ms: %s total=%d", strings.Join(steps, " "), time.Since(started).Milliseconds())
	}()
	link := session.CheckoutLink{
		ItemID: itemID, SellerID: sellerID, Domain: c.session.Domain,
		Status: "transaction_creating", CreatedAt: time.Now().UTC().Format(time.RFC3339),
		PreferencesKey: preferences.Key(),
	}
	if err := save(link); err != nil {
		return nil, err
	}
	stepAt := time.Now()
	transactionID, err := c.createBuyTransaction(itemID, sellerID)
	timed("transaction", stepAt)
	if err != nil {
		return &link, err
	}
	link.TransactionID = transactionID
	link.Status = "checkout_building"
	if err := save(link); err != nil {
		return &link, err
	}
	stepAt = time.Now()
	build, err := c.buildPurchaseCheckout(itemID, transactionID, "")
	timed("build", stepAt)
	if err != nil {
		return &link, err
	}
	if build.PurchaseID == "" {
		return &link, fmt.Errorf("checkout build did not return a purchase id")
	}
	link.PurchaseID = build.PurchaseID
	link.CheckoutURL, err = c.validatedCheckoutURL(build.CheckoutURL, build.PurchaseID, transactionID)
	if err != nil {
		return &link, err
	}
	paymentChoice := build.Selection.Methods[preferences.Payment]
	var pickupPoint *checkoutPickupPoint
	if preferences.Shipping == "pickup" {
		pickupPoint = build.Selection.PickupPoint
	}
	updated := build
	var updateErr error
	if !build.matchesReviewPreferences(preferences) {
		link.Status = "checkout_updating"
		if err := save(link); err != nil {
			return &link, err
		}
		stepAt = time.Now()
		updated, updateErr = c.updatePurchaseCheckout(build.PurchaseID, transactionID, checkoutComponents(preferences, paymentChoice, pickupPoint))
		timed("update", stepAt)
	}
	// Switching to pickup can reveal Vinted's saved point. Confirm that exact
	// point once with its current rate; never substitute another point on failure.
	if updateErr == nil {
		selectPayment := paymentChoice == nil && updated.Selection.SelectedPreference != preferences.Payment && updated.Selection.Methods[preferences.Payment] != nil
		selectPickup := preferences.Shipping == "pickup" && pickupPoint == nil && updated.Selection.PickupPoint != nil
		if selectPayment {
			paymentChoice = updated.Selection.Methods[preferences.Payment]
		}
		if selectPickup {
			pickupPoint = updated.Selection.PickupPoint
		}
		if selectPayment || selectPickup {
			link.Status = "checkout_selecting_preferences"
			if err := save(link); err != nil {
				return &link, err
			}
			stepAt = time.Now()
			updated, updateErr = c.updatePurchaseCheckout(build.PurchaseID, transactionID, checkoutComponents(preferences, paymentChoice, pickupPoint))
			timed("update", stepAt)
		}
	}
	if updateErr != nil {
		// The built checkout can be completed by its owner in Vinted. Do not
		// recreate the transaction or retry the update on auth/challenge errors.
		link.Status = "checkout_review_required"
		link.ServerContextRejected = ContextRejected(updateErr)
		link.RateLimited = UpstreamStatus(updateErr) == http.StatusTooManyRequests
	} else {
		if updated.CheckoutURL != "" {
			link.CheckoutURL, err = c.validatedCheckoutURL(updated.CheckoutURL, build.PurchaseID, transactionID)
			if err != nil {
				return &link, err
			}
		}
		link.Status = "checkout_review_required"
		if updated.Selection.matchesDelivery(preferences, pickupPoint) && preferences.Payment != "wallet" && (preferences.Payment == "" || preferences.Payment == "vinted" || updated.Selection.SelectedPreference == preferences.Payment) {
			link.Status = "checkout_prepared"
		}
	}
	if preferences.AutoCheckout != nil {
		link.AutoCheckoutReason = "Review the checkout: payment method, delivery or price could not be verified. No automatic payment was started."
		if updateErr == nil && updated.Selection.AutoCurrency != preferences.AutoCheckout.Currency {
			link.AutoCheckoutReason = fmt.Sprintf("The checkout currency does not match your %s spending limit. No automatic payment was started.", preferences.AutoCheckout.Currency)
		} else if updateErr == nil && preferences.Shipping == "pickup" && !updated.Selection.matchesPickupPoint(pickupPoint) {
			link.AutoCheckoutReason = "Vinted could not confirm your saved pickup point and its shipping rate. Select a pickup point in Vinted and finish manually. No automatic payment was started."
		}
		if link.Status == "checkout_prepared" && updated.Selection.AddressVerified && updated.Selection.AutoAmountsVerified &&
			updated.Selection.AutoCurrency == preferences.AutoCheckout.Currency &&
			updated.Selection.AutoTotalMinor <= preferences.AutoCheckout.MaxTotalMinor &&
			updated.Selection.Methods[preferences.Payment] != nil && updated.Checksum != "" &&
			(preferences.Payment != "card" || (updated.Selection.CardVerified && !updated.Selection.CardSignalsRequired &&
				(paymentChoice == nil || fmt.Sprint(paymentChoice["card_id"]) == fmt.Sprint(updated.Selection.Methods["card"]["card_id"])))) {
			if stopBeforePayment {
				link.Status = "payment_ready"
				link.AutoCheckoutReason = "Checkout validated. No payment request was sent."
				if err := save(link); err != nil {
					return &link, err
				}
				return &link, nil
			}
			link.Status = "payment_starting"
			link.AutoCheckoutReason = "A payment was started. Check Vinted before trying again."
			if err := save(link); err != nil {
				return &link, err
			}
			stepAt = time.Now()
			outcome, paymentErr := c.startCheckoutPayment(preferences.Payment, link.PurchaseID, link.TransactionID, updated.Checksum)
			timed("payment", stepAt)
			link.Status = "payment_outcome_unknown"
			link.AutoCheckoutReason = "A payment request was sent but its outcome could not be verified. Check Vinted; do not start it again."
			if paymentErr == nil {
				link.Status = outcome.Status
				link.AutoCheckoutReason = outcome.Reason
			} else {
				// Only an authentication, rate-limit or edge denial is a
				// definite refusal. Any other answer stays "unknown": Vinted
				// may be processing a payment. Nothing is ever sent again.
				status := UpstreamStatus(paymentErr)
				link.ServerContextRejected = ContextRejected(paymentErr)
				link.RateLimited = status == http.StatusTooManyRequests
				if !paymentMayBeProcessing(paymentErr) && (status == http.StatusUnauthorized || status == http.StatusTooManyRequests || link.ServerContextRejected) {
					link.AutoCheckoutReason = fmt.Sprintf("Vinted refused the payment request (HTTP %d), so no payment was accepted. Review the checkout in Vinted; it will not be retried automatically.", status)
				}
			}
			if preferences.Payment == "card" {
				resume, _ := url.Parse(link.CheckoutURL)
				query := resume.Query()
				query.Set("after_payment_redirect", "true")
				resume.RawQuery = query.Encode()
				link.CheckoutURL = resume.String()
			}
			// Redirects can contain payment tokens. Persist only the checkpoint.
			// The caller still receives the redirect when the checkpoint fails:
			// the payment was started and the member must be able to finish it.
			err := save(link)
			link.PaymentURL = outcome.PaymentURL
			return &link, err
		}
		link.Status = "checkout_review_required"
	}
	if err := save(link); err != nil {
		return &link, err
	}
	return &link, nil
}

func (c *Client) validatedCheckoutURL(raw, purchaseID string, transactionID int64) (string, error) {
	if raw == "" {
		raw = fmt.Sprintf("https://%s/checkout?purchase_id=%s&order_id=%d&order_type=transaction", c.session.Domain, url.QueryEscape(purchaseID), transactionID)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host != c.session.Domain || parsed.User != nil || parsed.Path != "/checkout" || parsed.Fragment != "" {
		return "", fmt.Errorf("Vinted returned an invalid checkout URL")
	}
	return parsed.String(), nil
}

type BrowserInfo struct {
	Language       string `json:"language"`
	ColorDepth     int    `json:"color_depth"`
	JavaEnabled    bool   `json:"java_enabled"`
	ScreenHeight   int    `json:"screen_height"`
	ScreenWidth    int    `json:"screen_width"`
	TimezoneOffset int    `json:"timezone_offset"`
}

type OneClickBuyOptions struct {
	SellerID             int64
	IncogniaRequestToken string
	PickupType           int
	BrowserInfo          BrowserInfo
	PaymentMethod        map[string]interface{}
	PhoneNumber          string
}

type OneClickBuyResponse struct {
	Status          string `json:"status"`
	ItemID          int64  `json:"item_id"`
	SellerID        int64  `json:"seller_id"`
	TransactionID   int64  `json:"transaction_id"`
	PurchaseID      string `json:"purchase_id"`
	Checksum        string `json:"checksum,omitempty"`
	CheckoutURL     string `json:"checkout_url,omitempty"`
	ShippingOrderID int64  `json:"shipping_order_id,omitempty"`
	PaymentURL      string `json:"payment_url,omitempty"`
	PaymentRaw      string `json:"payment_raw,omitempty"`
}

func (c *Client) BuyItem(itemID int64) (*BuyResponse, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before buy: %v", err)
	}

	buyURL := fmt.Sprintf("https://%s/api/v2/transactions", c.session.Domain)

	payload := map[string]interface{}{
		"item_id": itemID,
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("POST", buyURL, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("create buy request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("buy request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var result BuyResponse
		json.Unmarshal(respBody, &result)
		return &result, nil
	}

	return nil, fmt.Errorf("buy failed (HTTP %d): %s", resp.StatusCode, truncate(string(respBody), 200))
}

func (c *Client) OneClickBuy(itemID int64, opts OneClickBuyOptions) (*OneClickBuyResponse, error) {
	result, err := c.doOneClickBuy(itemID, opts)
	if err != nil && shouldAttemptTokenRefresh(err) && c.session.RefreshToken != "" {
		log.Printf("[vinted] one-click buy got auth error, attempting token refresh...")
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return nil, fmt.Errorf("%w (auto-refresh failed: %v)", err, refreshErr)
		}
		return c.doOneClickBuy(itemID, opts)
	}
	return result, err
}

func (c *Client) doOneClickBuy(itemID int64, opts OneClickBuyOptions) (*OneClickBuyResponse, error) {
	if itemID == 0 {
		return nil, fmt.Errorf("item id is required")
	}
	if opts.SellerID == 0 {
		return nil, fmt.Errorf("seller id is required")
	}
	if opts.PickupType == 0 {
		opts.PickupType = 1
	}
	opts.BrowserInfo = defaultBrowserInfo(opts.BrowserInfo)
	opts.PaymentMethod = defaultPaymentMethod(opts.PaymentMethod)
	opts.PhoneNumber = strings.TrimSpace(opts.PhoneNumber)
	if opts.PhoneNumber == "" {
		opts.PhoneNumber = strings.TrimSpace(c.session.PhoneNumber)
	}

	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before one-click buy: %v", err)
	}

	transactionID, err := c.createBuyTransaction(itemID, opts.SellerID)
	if err != nil {
		return nil, err
	}

	build, err := c.buildPurchaseCheckout(itemID, transactionID, opts.IncogniaRequestToken)
	if err != nil {
		return nil, err
	}
	if build.PurchaseID == "" {
		return nil, fmt.Errorf("checkout build did not return a purchase id")
	}

	paymentUpdate, err := c.updatePurchaseCheckout(build.PurchaseID, transactionID, map[string]interface{}{
		"additional_service":      map[string]interface{}{},
		"payment_method":          opts.PaymentMethod,
		"shipping_address":        map[string]interface{}{},
		"shipping_pickup_options": map[string]interface{}{"pickup_type": opts.PickupType},
		"shipping_pickup_details": map[string]interface{}{},
	})
	if err != nil {
		return nil, err
	}
	mergeCheckoutBuildResult(build, paymentUpdate)

	if opts.PhoneNumber != "" {
		if build.ShippingOrderID == 0 {
			log.Printf("[vinted] checkout update returned no shipping_order_id for purchase %s, retrying shipping bootstrap", build.PurchaseID)
			shippingUpdate, err := c.updatePurchaseCheckout(build.PurchaseID, transactionID, map[string]interface{}{
				"additional_service":      map[string]interface{}{},
				"payment_method":          map[string]interface{}{},
				"shipping_address":        map[string]interface{}{},
				"shipping_pickup_options": map[string]interface{}{"pickup_type": opts.PickupType},
				"shipping_pickup_details": map[string]interface{}{},
			})
			if err != nil {
				return nil, err
			}
			mergeCheckoutBuildResult(build, shippingUpdate)
		}

		if build.ShippingOrderID > 0 {
			contactUpdate, err := c.updateShippingContact(build.PurchaseID, transactionID, build.ShippingOrderID, opts.PhoneNumber)
			if err != nil {
				return nil, err
			}
			mergeCheckoutBuildResult(build, contactUpdate)
		} else {
			log.Printf("[vinted] phone number provided but checkout state did not expose shipping_order_id for purchase %s", build.PurchaseID)
		}
	}

	payment, err := c.createPurchasePayment(build.PurchaseID, transactionID, build.Checksum, opts)
	if err != nil {
		return nil, err
	}

	checkoutURL := build.CheckoutURL
	if checkoutURL == "" {
		checkoutURL = fmt.Sprintf("https://%s/checkout?purchase_id=%s&order_id=%d&order_type=transaction", c.session.Domain, url.QueryEscape(build.PurchaseID), transactionID)
	}
	if payment.URL == "" {
		return nil, &PaymentURLMissingError{
			TransactionID: transactionID,
			PurchaseID:    build.PurchaseID,
			CheckoutURL:   checkoutURL,
			Raw:           payment.Raw,
		}
	}

	return &OneClickBuyResponse{
		Status:          "payment_url_created",
		ItemID:          itemID,
		SellerID:        opts.SellerID,
		TransactionID:   transactionID,
		PurchaseID:      build.PurchaseID,
		Checksum:        build.Checksum,
		CheckoutURL:     checkoutURL,
		ShippingOrderID: build.ShippingOrderID,
		PaymentURL:      payment.URL,
		PaymentRaw:      payment.Raw,
	}, nil
}

func defaultBrowserInfo(info BrowserInfo) BrowserInfo {
	if info.Language == "" {
		info.Language = "en-DE"
	}
	if info.ColorDepth == 0 {
		info.ColorDepth = 32
	}
	if info.ScreenHeight == 0 {
		info.ScreenHeight = 1080
	}
	if info.ScreenWidth == 0 {
		info.ScreenWidth = 1920
	}
	return info
}

func defaultPaymentMethod(paymentMethod map[string]interface{}) map[string]interface{} {
	if len(paymentMethod) > 0 {
		return paymentMethod
	}
	return map[string]interface{}{
		"card_id":          nil,
		"pay_in_method_id": "10",
	}
}

func readCheckoutResponse(reader io.Reader) ([]byte, error) {
	const limit = 2 * 1024 * 1024
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, fmt.Errorf("could not read Vinted checkout response")
	}
	if len(body) > limit {
		return nil, fmt.Errorf("Vinted checkout response exceeded size limit")
	}
	return body, nil
}

// createBuyTransaction opens (or returns the already open) purchase
// transaction for an item. Vinted serves this from its messaging service on
// the region's api host. A region that answers 404 there created nothing, so
// only then is the earlier conversation endpoint used.
func (c *Client) createBuyTransaction(itemID, sellerID int64) (int64, error) {
	if itemID <= 0 || sellerID <= 0 || itemID > maxCheckoutSafeID || sellerID > maxCheckoutSafeID {
		return 0, fmt.Errorf("invalid buy conversation target")
	}
	itemURL := fmt.Sprintf("https://%s/items/%d", c.session.Domain, itemID)
	if host := messagingHost(c.session.Domain); host != "" {
		txID, err := c.postBuyTransaction(fmt.Sprintf("https://%s/messaging/main/inquiries", host), map[string]interface{}{
			"item_ids":    []string{strconv.FormatInt(itemID, 10)},
			"receiver_id": strconv.FormatInt(sellerID, 10),
		}, itemURL)
		if err == nil || UpstreamStatus(err) != http.StatusNotFound {
			return txID, err
		}
	}
	return c.postBuyTransaction(fmt.Sprintf("https://%s/api/v2/conversations", c.session.Domain), map[string]interface{}{
		"initiator":        "buy",
		"item_id":          itemID,
		"opposite_user_id": sellerID,
	}, itemURL)
}

// messagingHost derives the region's api host from an already validated
// account domain: www.vinted.de -> api.vinted.de.
func messagingHost(domain string) string {
	host := authCookieHost(domain)
	if !IsSupportedAccountDomain(domain) || !strings.HasPrefix(host, "www.") {
		return ""
	}
	return "api." + strings.TrimPrefix(host, "www.")
}

func (c *Client) postBuyTransaction(endpoint string, payload map[string]interface{}, referer string) (int64, error) {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", endpoint, strings.NewReader(string(body)))
	if err != nil {
		return 0, fmt.Errorf("create buy conversation request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", referer)
	if req.URL.Host != c.session.Domain {
		// The api host is another origin of the same site.
		req.Header.Set("Sec-Fetch-Site", "same-site")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, newTransportError("buy conversation", err)
	}
	defer resp.Body.Close()

	respBody, err := readCheckoutResponse(resp.Body)
	if err != nil {
		return 0, err
	}
	bodyStr := strings.TrimSpace(string(respBody))
	log.Printf("[vinted] POST %s (buy) -> %d", req.URL.Path, resp.StatusCode)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, vintedHTTPError("buy conversation", resp.StatusCode, bodyStr)
	}

	var convoResp struct {
		TransactionID json.RawMessage `json:"transaction_id"`
		Conversation  struct {
			Transaction struct {
				ID json.RawMessage `json:"id"`
			} `json:"transaction"`
		} `json:"conversation"`
		Transaction struct {
			ID json.RawMessage `json:"id"`
		} `json:"transaction"`
	}
	if err := json.Unmarshal(respBody, &convoResp); err != nil {
		return 0, fmt.Errorf("invalid buy conversation response")
	}
	// Only explicit transaction fields may select the checkout build.
	id := convoResp.TransactionID
	if len(id) == 0 || string(id) == "null" {
		id = convoResp.Conversation.Transaction.ID
	}
	if len(id) == 0 || string(id) == "null" {
		id = convoResp.Transaction.ID
	}
	value := string(id)
	if strings.HasPrefix(value, "\"") {
		if err := json.Unmarshal(id, &value); err != nil {
			return 0, fmt.Errorf("invalid transaction ID in buy conversation response")
		}
	}
	txID, err := strconv.ParseInt(value, 10, 64)
	if err != nil || txID <= 0 || txID > maxCheckoutSafeID || strconv.FormatInt(txID, 10) != value {
		return 0, fmt.Errorf("invalid transaction ID in buy conversation response")
	}
	return txID, nil
}

type checkoutBuildResult struct {
	PurchaseID      string
	Checksum        string
	CheckoutURL     string
	ShippingOrderID int64
	Selection       checkoutSelection
}

func (c *Client) buildPurchaseCheckout(itemID, transactionID int64, incogniaRequestToken string) (*checkoutBuildResult, error) {
	buildURL := fmt.Sprintf("https://%s/api/v2/purchases/checkout/build", c.session.Domain)
	payload := map[string]interface{}{
		"purchase_items": []map[string]interface{}{
			{"id": transactionID, "type": "transaction"},
		},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("POST", buildURL, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("create checkout build request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/items/%d", c.session.Domain, itemID))
	if incogniaRequestToken != "" {
		req.Header.Set("X-Incognia-Request-Token", incogniaRequestToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, newTransportError("checkout build", err)
	}
	defer resp.Body.Close()

	respBody, err := readCheckoutResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	bodyStr := strings.TrimSpace(string(respBody))
	log.Printf("[vinted] POST /api/v2/purchases/checkout/build -> %d", resp.StatusCode)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, vintedHTTPError("checkout build", resp.StatusCode, bodyStr)
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(respBody, &raw); err != nil {
		return nil, fmt.Errorf("parse checkout build response: %w", err)
	}

	result := &checkoutBuildResult{
		Selection:       readCheckoutSelection(raw),
		PurchaseID:      firstStringPath(raw, []string{"purchase", "id"}, []string{"purchase", "uid"}, []string{"checkout", "purchase_id"}, []string{"checkout", "id"}, []string{"purchase_id"}),
		Checksum:        firstStringPath(raw, []string{"checksum"}, []string{"checkout", "checksum"}, []string{"payment", "checksum"}),
		CheckoutURL:     firstStringPath(raw, []string{"checkout_url"}, []string{"checkout", "url"}),
		ShippingOrderID: firstInt64Path(raw, []string{"shipping_order_id"}, []string{"shippingOrderId"}, []string{"shipping_order", "id"}, []string{"shippingOrder", "id"}, []string{"checkout", "shipping_order_id"}, []string{"checkout", "shipping_order", "id"}),
	}
	if result.PurchaseID == "" {
		result.PurchaseID = findLikelyPurchaseID(raw)
	}
	if result.Checksum == "" {
		result.Checksum, _ = findStringByKey(raw, "checksum")
	}
	if result.CheckoutURL == "" {
		result.CheckoutURL, _ = findURLContaining(raw, "/checkout")
	}
	if result.ShippingOrderID == 0 {
		result.ShippingOrderID, _ = findInt64ByAnyKey(raw, "shipping_order_id", "shippingOrderId")
	}

	return result, nil
}

func (c *Client) updatePurchaseCheckout(purchaseID string, transactionID int64, components map[string]interface{}) (*checkoutBuildResult, error) {
	checkoutURL := fmt.Sprintf("https://%s/api/v2/purchases/%s/checkout", c.session.Domain, url.PathEscape(purchaseID))
	payload := map[string]interface{}{
		"components": components,
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("PUT", checkoutURL, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("create checkout update request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/checkout?purchase_id=%s&order_id=%d&order_type=transaction", c.session.Domain, url.QueryEscape(purchaseID), transactionID))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, newTransportError("checkout update", err)
	}
	defer resp.Body.Close()

	respBody, err := readCheckoutResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	bodyStr := strings.TrimSpace(string(respBody))
	log.Printf("[vinted] PUT checkout -> %d", resp.StatusCode)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, vintedHTTPError("checkout update", resp.StatusCode, bodyStr)
	}

	result := &checkoutBuildResult{}
	var raw map[string]interface{}
	if err := json.Unmarshal(respBody, &raw); err != nil {
		return nil, fmt.Errorf("invalid Vinted checkout update response")
	}
	result.Selection = readCheckoutSelection(raw)
	result.PurchaseID = firstStringPath(raw, []string{"purchase", "id"}, []string{"purchase_id"})
	result.Checksum = firstStringPath(raw, []string{"checksum"}, []string{"checkout", "checksum"}, []string{"payment", "checksum"})
	result.CheckoutURL = firstStringPath(raw, []string{"checkout_url"}, []string{"checkout", "url"})
	result.ShippingOrderID = firstInt64Path(raw, []string{"shipping_order_id"}, []string{"shippingOrderId"}, []string{"shipping_order", "id"}, []string{"shippingOrder", "id"}, []string{"checkout", "shipping_order_id"}, []string{"checkout", "shipping_order", "id"})
	if result.Checksum == "" {
		result.Checksum, _ = findStringByKey(raw, "checksum")
	}
	if result.CheckoutURL == "" {
		result.CheckoutURL, _ = findURLContaining(raw, "/checkout")
	}
	if result.ShippingOrderID == 0 {
		result.ShippingOrderID, _ = findInt64ByAnyKey(raw, "shipping_order_id", "shippingOrderId")
	}
	return result, nil
}

func mergeCheckoutBuildResult(target, source *checkoutBuildResult) {
	if target == nil || source == nil {
		return
	}
	if source.PurchaseID != "" {
		target.PurchaseID = source.PurchaseID
	}
	if source.Checksum != "" {
		target.Checksum = source.Checksum
	}
	if source.CheckoutURL != "" {
		target.CheckoutURL = source.CheckoutURL
	}
	if source.ShippingOrderID > 0 {
		target.ShippingOrderID = source.ShippingOrderID
	}
}

func (c *Client) updateShippingContact(purchaseID string, transactionID, shippingOrderID int64, phoneNumber string) (*checkoutBuildResult, error) {
	contactURL := fmt.Sprintf("https://%s/api/v2/shipping_orders/%d/shipping_contact", c.session.Domain, shippingOrderID)
	payload := map[string]interface{}{
		"save_for_later":        true,
		"receiver_phone_number": strings.TrimSpace(phoneNumber),
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("POST", contactURL, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("create shipping contact request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/checkout?purchase_id=%s&order_id=%d&order_type=transaction", c.session.Domain, url.QueryEscape(purchaseID), transactionID))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("shipping contact request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)
	bodyStr := strings.TrimSpace(string(respBody))
	log.Printf("[vinted] POST /api/v2/shipping_orders/%d/shipping_contact -> %d (%d bytes)", shippingOrderID, resp.StatusCode, len(bodyStr))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, vintedHTTPError("shipping contact", resp.StatusCode, bodyStr)
	}

	result := &checkoutBuildResult{ShippingOrderID: shippingOrderID}
	var raw map[string]interface{}
	if err := json.Unmarshal(respBody, &raw); err == nil {
		result.PurchaseID = firstStringPath(raw, []string{"purchase", "id"}, []string{"purchase_id"})
		result.Checksum = firstStringPath(raw, []string{"checksum"}, []string{"checkout", "checksum"}, []string{"payment", "checksum"})
		result.CheckoutURL = firstStringPath(raw, []string{"checkout_url"}, []string{"checkout", "url"})
		if result.Checksum == "" {
			result.Checksum, _ = findStringByKey(raw, "checksum")
		}
		if result.CheckoutURL == "" {
			result.CheckoutURL, _ = findURLContaining(raw, "/checkout")
		}
		if parsedShippingOrderID, ok := findInt64ByAnyKey(raw, "shipping_order_id", "shippingOrderId"); ok && parsedShippingOrderID > 0 {
			result.ShippingOrderID = parsedShippingOrderID
		}
	}
	return result, nil
}

type paymentResult struct {
	URL string
	Raw string
}

func (c *Client) createPurchasePayment(purchaseID string, transactionID int64, checksum string, opts OneClickBuyOptions) (*paymentResult, error) {
	if checksum == "" {
		return nil, fmt.Errorf("checkout build response did not include checksum")
	}

	paymentURL := fmt.Sprintf("https://%s/api/v2/purchases/%s/checkout/payment", c.session.Domain, url.PathEscape(purchaseID))
	payload := map[string]interface{}{
		"checksum": checksum,
		"payment_options": map[string]interface{}{
			"browser_info": opts.BrowserInfo,
		},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("POST", paymentURL, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("create checkout payment request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/checkout?purchase_id=%s&order_id=%d&order_type=transaction", c.session.Domain, url.QueryEscape(purchaseID), transactionID))
	if opts.IncogniaRequestToken != "" {
		req.Header.Set("X-Incognia-Request-Token", opts.IncogniaRequestToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("checkout payment request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)
	bodyStr := strings.TrimSpace(string(respBody))
	log.Printf("[vinted] POST /api/v2/purchases/%s/checkout/payment -> %d (%d bytes)", purchaseID, resp.StatusCode, len(bodyStr))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, vintedHTTPError("checkout payment", resp.StatusCode, bodyStr)
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(respBody, &raw); err != nil {
		return nil, fmt.Errorf("parse checkout payment response: %w", err)
	}
	result := &paymentResult{Raw: truncate(bodyStr, 2000)}
	if u, ok := findURLContaining(raw, "paypal"); ok {
		result.URL = u
		return result, nil
	}
	if u := firstStringPath(
		raw,
		[]string{"payment_url"},
		[]string{"redirect_url"},
		[]string{"url"},
		[]string{"payment", "url"},
		[]string{"payment", "redirect_url"},
		[]string{"action", "parameters", "url"},
	); u != "" {
		result.URL = u
		return result, nil
	}
	return result, nil
}

func int64AtPath(raw map[string]interface{}, path ...string) (int64, bool) {
	var current interface{} = raw
	for _, part := range path {
		obj, ok := current.(map[string]interface{})
		if !ok {
			return 0, false
		}
		current, ok = obj[part]
		if !ok {
			return 0, false
		}
	}
	return interfaceToInt64(current)
}

func firstStringPath(raw map[string]interface{}, paths ...[]string) string {
	for _, path := range paths {
		if val, ok := stringAtPath(raw, path...); ok && val != "" {
			return val
		}
	}
	return ""
}

func firstInt64Path(raw map[string]interface{}, paths ...[]string) int64 {
	for _, path := range paths {
		if val, ok := int64AtPath(raw, path...); ok && val > 0 {
			return val
		}
	}
	return 0
}

func stringAtPath(raw map[string]interface{}, path ...string) (string, bool) {
	var current interface{} = raw
	for _, part := range path {
		obj, ok := current.(map[string]interface{})
		if !ok {
			return "", false
		}
		current, ok = obj[part]
		if !ok {
			return "", false
		}
	}
	val, ok := current.(string)
	return val, ok
}

func findLikelyPurchaseID(v interface{}) string {
	if s, ok := v.(string); ok {
		if strings.Contains(s, "purchase_id=") {
			if parsed, err := url.Parse(s); err == nil {
				return parsed.Query().Get("purchase_id")
			}
		}
		return ""
	}
	switch typed := v.(type) {
	case map[string]interface{}:
		for key, child := range typed {
			if val, ok := child.(string); ok && strings.Contains(val, "purchase_id=") {
				if parsed, err := url.Parse(val); err == nil {
					if purchaseID := parsed.Query().Get("purchase_id"); purchaseID != "" {
						return purchaseID
					}
				}
			}
			lowerKey := strings.ToLower(key)
			if strings.Contains(lowerKey, "purchase") {
				if val, ok := child.(string); ok && len(val) >= 12 && !isDigitsOnly(val) && !strings.Contains(val, "http") && !strings.Contains(val, "|") {
					return val
				}
			}
		}
		for _, key := range []string{"purchase_id", "purchaseId"} {
			if val, ok := typed[key].(string); ok && val != "" {
				return val
			}
		}
		for _, child := range typed {
			if found := findLikelyPurchaseID(child); found != "" {
				return found
			}
		}
	case []interface{}:
		for _, child := range typed {
			if found := findLikelyPurchaseID(child); found != "" {
				return found
			}
		}
	}
	return ""
}

func findInt64ByAnyKey(v interface{}, keys ...string) (int64, bool) {
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		keySet[strings.ToLower(key)] = struct{}{}
	}
	return findInt64ByKeySet(v, keySet)
}

func findInt64ByKeySet(v interface{}, keys map[string]struct{}) (int64, bool) {
	switch typed := v.(type) {
	case map[string]interface{}:
		for key, child := range typed {
			if _, ok := keys[strings.ToLower(key)]; ok {
				if val, converted := interfaceToInt64(child); converted && val > 0 {
					return val, true
				}
			}
		}
		for _, child := range typed {
			if val, ok := findInt64ByKeySet(child, keys); ok {
				return val, true
			}
		}
	case []interface{}:
		for _, child := range typed {
			if val, ok := findInt64ByKeySet(child, keys); ok {
				return val, true
			}
		}
	}
	return 0, false
}

func findStringByKey(v interface{}, key string) (string, bool) {
	switch typed := v.(type) {
	case map[string]interface{}:
		if val, ok := typed[key].(string); ok {
			return val, true
		}
		for _, child := range typed {
			if val, ok := findStringByKey(child, key); ok {
				return val, true
			}
		}
	case []interface{}:
		for _, child := range typed {
			if val, ok := findStringByKey(child, key); ok {
				return val, true
			}
		}
	}
	return "", false
}

func findURLContaining(v interface{}, needle string) (string, bool) {
	switch typed := v.(type) {
	case string:
		lower := strings.ToLower(typed)
		if (strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")) && strings.Contains(lower, strings.ToLower(needle)) {
			return typed, true
		}
	case map[string]interface{}:
		for _, child := range typed {
			if val, ok := findURLContaining(child, needle); ok {
				return val, true
			}
		}
	case []interface{}:
		for _, child := range typed {
			if val, ok := findURLContaining(child, needle); ok {
				return val, true
			}
		}
	}
	return "", false
}

func interfaceToInt64(v interface{}) (int64, bool) {
	switch typed := v.(type) {
	case float64:
		return int64(typed), true
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseInt(typed, 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type DataDomeChallengeError struct {
	Step       string
	StatusCode int
	CaptchaURL string
}

func (e *DataDomeChallengeError) Error() string {
	return fmt.Sprintf("datadome challenge at %s (HTTP %d)", e.Step, e.StatusCode)
}

type PaymentURLMissingError struct {
	TransactionID int64
	PurchaseID    string
	CheckoutURL   string
	Raw           string
}

func (e *PaymentURLMissingError) Error() string {
	return fmt.Sprintf("checkout payment did not return a PayPal/payment URL for purchase %s", e.PurchaseID)
}

type AuthError struct {
	Step       string
	StatusCode int
	VintedCode int
	Message    string
}

func (e *AuthError) Error() string {
	return fmt.Sprintf("invalid authentication token at %s (HTTP %d)", e.Step, e.StatusCode)
}

type UpstreamHTTPError struct {
	Operation  string
	StatusCode int
	Code       string
	Message    string
	BodyIsHTML bool
	// APIError means Vinted's application answered with its JSON error
	// envelope. The request passed the edge; the refusal concerns this item.
	APIError bool
	// MessageCode is Vinted's error enum from that envelope, never free text.
	MessageCode string
	// RetryAfter is the wait Vinted asked for with a rate limit, when the
	// call site read it. Zero means that none was given.
	RetryAfter time.Duration
}

// TransportError means no HTTP answer arrived: the proxy or the network
// failed. The underlying text can name proxy hosts and is never kept.
type TransportError struct {
	Step string
	// BeforeSend is set when the connection to the proxy, or the tunnel
	// through it, could not be established. No byte reached Vinted.
	BeforeSend bool
	// Kind is a fixed diagnostic class, never upstream or proxy text.
	Kind string
}

func (e *TransportError) Error() string {
	return e.Step + " request got no answer"
}

var proxyConnectStatus = regexp.MustCompile(`^Proxy responded with non 200 code: (\d{3})`)

func newTransportError(step string, err error) *TransportError {
	transport := &TransportError{Step: step, Kind: "no_answer"}
	if err == nil {
		return transport
	}
	// Classify by the innermost error only. Text quoted further out (for
	// example debug data a peer attached to an HTTP/2 error) proves nothing.
	inner := err
	for next := errors.Unwrap(inner); next != nil; next = errors.Unwrap(inner) {
		inner = next
	}
	text := inner.Error()
	var op *net.OpError
	var timeout interface{ Timeout() bool }
	switch {
	case strings.HasSuffix(text, "checkout proxy must resolve to a public address"):
		transport.Kind, transport.BeforeSend = "proxy_address_not_public", true
	case strings.HasPrefix(text, "Proxy responded with non 200 code"):
		transport.Kind, transport.BeforeSend = "proxy_refused", true
		if match := proxyConnectStatus.FindStringSubmatch(text); len(match) == 2 {
			transport.Kind = "proxy_refused_" + match[1]
		}
	case errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect" || op.Op == "socks connect"):
		transport.Kind, transport.BeforeSend = "proxy_unreachable", true
	case errors.As(err, &timeout) && timeout.Timeout():
		transport.Kind = "timeout"
	}
	// The cause can name proxy hosts and credentials; only its class is kept.
	log.Printf("[vinted] %s got no answer (%s)", step, transport.Kind)
	return transport
}

// AccessTokenUserID reads the account id a Vinted web token was issued for.
// It is a consistency hint only; Vinted remains the authority on validity.
func AccessTokenUserID(token string) int64 {
	id, _ := parseUserIDFromJWT(token)
	return id
}

// ContextRejected reports a denial of the session context itself (a security
// challenge or an edge 403), as opposed to an API refusal of one item.
func ContextRejected(err error) bool {
	var challenge *DataDomeChallengeError
	if errors.As(err, &challenge) {
		return true
	}
	var upstream *UpstreamHTTPError
	return errors.As(err, &upstream) && upstream.StatusCode == http.StatusForbidden && !upstream.APIError
}

func paymentMayBeProcessing(err error) bool {
	var payment *PaymentStateError
	return errors.As(err, &payment) && payment.Code == "payment_already_processing"
}

func (e *UpstreamHTTPError) Error() string {
	operation := strings.TrimSpace(e.Operation)
	if operation == "" {
		operation = "Vinted request"
	}
	if e.Code != "" {
		return fmt.Sprintf("%s failed (HTTP %d, code %s)", operation, e.StatusCode, e.Code)
	}
	return fmt.Sprintf("%s failed (HTTP %d)", operation, e.StatusCode)
}

func UpstreamStatus(err error) int {
	var upstreamErr *UpstreamHTTPError
	if errors.As(err, &upstreamErr) {
		return upstreamErr.StatusCode
	}
	var authErr *AuthError
	if errors.As(err, &authErr) {
		return authErr.StatusCode
	}
	var challenge *DataDomeChallengeError
	if errors.As(err, &challenge) {
		return challenge.StatusCode
	}
	var payment *PaymentStateError
	if errors.As(err, &payment) {
		return payment.StatusCode
	}
	return 0
}

// UpstreamRetryAfter returns the wait Vinted asked for with a rate limit, or
// zero. Callers bound it themselves.
func UpstreamRetryAfter(err error) time.Duration {
	var upstreamErr *UpstreamHTTPError
	if errors.As(err, &upstreamErr) {
		return upstreamErr.RetryAfter
	}
	return 0
}

// withRetryAfter records the Retry-After header of a rate-limited response on
// its error. Other errors pass through unchanged.
func withRetryAfter(err error, header http.Header) error {
	var upstreamErr *UpstreamHTTPError
	if errors.As(err, &upstreamErr) && upstreamErr.StatusCode == http.StatusTooManyRequests {
		upstreamErr.RetryAfter = parseRetryAfter(header.Get("Retry-After"), time.Now())
	}
	return err
}

// parseRetryAfter reads delay seconds or an HTTP date. Anything else is zero.
func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// CheckoutFailureStep returns only fixed diagnostic labels, never upstream text.
func CheckoutFailureStep(err error) string {
	var step string
	var upstream *UpstreamHTTPError
	var auth *AuthError
	var challenge *DataDomeChallengeError
	var payment *PaymentStateError
	var transport *TransportError
	switch {
	case errors.As(err, &transport):
		step = transport.Step
	case errors.As(err, &upstream):
		step = upstream.Operation
	case errors.As(err, &auth):
		step = auth.Step
	case errors.As(err, &challenge):
		step = challenge.Step
	case errors.As(err, &payment):
		step = payment.Step
	}
	switch step {
	case "buy conversation":
		return "transaction"
	case "checkout build":
		return "build"
	case "checkout update":
		return "update"
	case "checkout payment":
		return "payment"
	default:
		return "unknown"
	}
}

func newUpstreamHTTPError(operation string, statusCode int, contentType string, body []byte) error {
	trimmed := strings.TrimSpace(string(body))
	upstreamErr := &UpstreamHTTPError{
		Operation:  operation,
		StatusCode: statusCode,
		BodyIsHTML: strings.Contains(strings.ToLower(contentType), "text/html") ||
			strings.HasPrefix(strings.ToLower(trimmed), "<!doctype html") ||
			strings.HasPrefix(strings.ToLower(trimmed), "<html"),
	}

	if !upstreamErr.BodyIsHTML && strings.Contains(strings.ToLower(contentType), "json") {
		var payload struct {
			Code    interface{} `json:"code"`
			Message string      `json:"message"`
			Error   string      `json:"error"`
		}
		if json.Unmarshal(body, &payload) == nil {
			upstreamErr.Code = strings.TrimSpace(fmt.Sprint(payload.Code))
			if upstreamErr.Code == "<nil>" {
				upstreamErr.Code = ""
			}
			upstreamErr.Message = firstNonEmptyString(payload.Message, payload.Error)
		}
	}

	return upstreamErr
}

type PaymentStateError struct {
	Step       string
	StatusCode int
	Code       string
	VintedCode int
	Message    string
	Raw        string
}

func (e *PaymentStateError) Error() string {
	return fmt.Sprintf("%s at %s (HTTP %d)", e.Code, e.Step, e.StatusCode)
}

func vintedHTTPError(step string, statusCode int, body string) error {
	if isInvalidAuthToken(body) {
		authErr := &AuthError{Step: step, StatusCode: statusCode}
		var raw struct {
			Code        int    `json:"code"`
			Message     string `json:"message"`
			MessageCode string `json:"message_code"`
		}
		if err := json.Unmarshal([]byte(body), &raw); err == nil {
			authErr.VintedCode = raw.Code
			authErr.Message = raw.Message
			if authErr.Message == "" {
				authErr.Message = raw.MessageCode
			}
		}
		return authErr
	}
	if isPaymentAlreadyProcessing(body) {
		return paymentStateError(step, statusCode, "payment_already_processing", body)
	}
	if isPaymentMethodInvalid(body) {
		return paymentStateError(step, statusCode, "payment_method_invalid", body)
	}
	if isPhoneRequired(body) {
		return paymentStateError(step, statusCode, "phone_required", body)
	}
	if isDataDomeChallenge(statusCode, body) {
		return &DataDomeChallengeError{
			Step:       step,
			StatusCode: statusCode,
			CaptchaURL: extractCaptchaURL(body),
		}
	}
	upstream := &UpstreamHTTPError{Operation: step, StatusCode: statusCode, APIError: isVintedAPIError(body)}
	if upstream.APIError {
		// Vinted's own error enum, e.g. a numeric code and "access_denied".
		// Free text and field values are never kept or logged.
		upstream.Code, upstream.MessageCode = vintedAPIErrorCode(body)
		log.Printf("[vinted] %s refused by Vinted: HTTP %d code=%s message_code=%s", step, statusCode, upstream.Code, upstream.MessageCode)
	}
	return upstream
}

var vintedMessageCode = regexp.MustCompile(`^[a-z0-9_.-]{1,64}$`)

func vintedAPIErrorCode(body string) (string, string) {
	var envelope struct {
		Code        json.Number `json:"code"`
		MessageCode string      `json:"message_code"`
	}
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&envelope) != nil {
		return "", ""
	}
	code := envelope.Code.String()
	if _, err := strconv.Atoi(code); err != nil {
		code = ""
	}
	messageCode := strings.ToLower(strings.TrimSpace(envelope.MessageCode))
	if !vintedMessageCode.MatchString(messageCode) {
		messageCode = ""
	}
	return code, messageCode
}

// Vinted's application errors are JSON objects carrying a numeric code and a
// message_code. Edge and security denials are HTML or a bare captcha URL.
func isVintedAPIError(body string) bool {
	var envelope struct {
		Code        *json.Number `json:"code"`
		MessageCode string       `json:"message_code"`
	}
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	return decoder.Decode(&envelope) == nil && envelope.Code != nil && envelope.MessageCode != ""
}

func paymentStateError(step string, statusCode int, code string, body string) *PaymentStateError {
	err := &PaymentStateError{
		Step:       step,
		StatusCode: statusCode,
		Code:       code,
		Raw:        truncate(body, 2000),
	}
	var raw struct {
		Code        int    `json:"code"`
		Message     string `json:"message"`
		MessageCode string `json:"message_code"`
		Errors      []struct {
			Field string `json:"field"`
			Value string `json:"value"`
		} `json:"errors"`
	}
	if jsonErr := json.Unmarshal([]byte(body), &raw); jsonErr == nil {
		err.VintedCode = raw.Code
		err.Message = raw.Message
		for _, fieldErr := range raw.Errors {
			if fieldErr.Value != "" {
				err.Message = fieldErr.Value
				break
			}
		}
		if err.Message == "" {
			err.Message = raw.MessageCode
		}
	}
	return err
}

func isInvalidAuthToken(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "invalid_authentication_token") || strings.Contains(lower, "jeton d'authentification invalide")
}

func isPaymentAlreadyProcessing(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "bezahlungsvorgang") &&
		(strings.Contains(lower, "abgeschlossen") || strings.Contains(lower, "bearbeitet"))
}

func isPaymentMethodInvalid(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "checkout_error") &&
		(strings.Contains(lower, "purchase card is not valid") || strings.Contains(lower, "andere zahlungsmethode"))
}

func isPhoneRequired(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "telefonnummer") && strings.Contains(lower, "erforderlich")
}

// A challenge names the captcha delivery host. Ordinary Vinted error pages
// also load the DataDome script, so the bare word only counts on a 403.
func isDataDomeChallenge(statusCode int, body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "captcha-delivery.com") ||
		(statusCode == http.StatusForbidden && strings.Contains(lower, "datadome"))
}

func extractCaptchaURL(body string) string {
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(body), &raw); err == nil {
		if u, ok := raw["url"].(string); ok && strings.Contains(strings.ToLower(u), "captcha-delivery.com") {
			return u
		}
	}
	re := regexp.MustCompile(`https://[^"'\s]+captcha-delivery\.com[^"'\s]+`)
	if match := re.FindString(body); match != "" {
		return match
	}
	return ""
}

func parseCookieHeader(header string) []*http.Cookie {
	parts := strings.Split(header, ";")
	cookies := make([]*http.Cookie, 0, len(parts))
	for _, part := range parts {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		cookies = append(cookies, &http.Cookie{
			Name:  strings.TrimSpace(name),
			Value: strings.TrimSpace(value),
			Path:  "/",
		})
	}
	return cookies
}

func serializeCookies(cookies []*http.Cookie) string {
	if len(cookies) == 0 {
		return ""
	}

	order := make([]string, 0, len(cookies))
	values := make(map[string]string, len(cookies))
	for _, cookie := range cookies {
		if cookie == nil {
			continue
		}

		name := strings.TrimSpace(cookie.Name)
		value := strings.TrimSpace(cookie.Value)
		if name == "" || value == "" {
			continue
		}
		if name == "access_token_web" || name == "refresh_token_web" {
			continue
		}
		if _, exists := values[name]; !exists {
			order = append(order, name)
		}
		values[name] = value
	}

	parts := make([]string, 0, len(order))
	for _, name := range order {
		if value := values[name]; value != "" {
			parts = append(parts, fmt.Sprintf("%s=%s", name, value))
		}
	}
	return strings.Join(parts, "; ")
}

func truncate(s string, maxLen int) string {
	if len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
}

func (c *Client) GetDomain() string {
	return c.session.Domain
}

func (c *Client) GetSession() *session.VintedSession {
	return c.session
}

func (c *Client) RefreshAccessToken() error {
	if c.session.RefreshToken == "" {
		return fmt.Errorf("no refresh token available")
	}

	domainURL, _ := url.Parse(fmt.Sprintf("https://%s/", c.session.Domain))

	c.httpClient.SetCookies(domainURL, []*http.Cookie{
		{Name: "access_token_web", Value: c.session.AccessToken, Path: "/"},
		{Name: "refresh_token_web", Value: c.session.RefreshToken, Path: "/"},
	})

	c.warmedUp = false
	if err := c.WarmUp(); err != nil {
		return fmt.Errorf("warmup before refresh: %w", err)
	}

	c.httpClient.SetCookies(domainURL, []*http.Cookie{
		{Name: "refresh_token_web", Value: c.session.RefreshToken, Path: "/"},
	})

	// A failed refresh can have rotated server credentials before the response
	// was lost. Do not replay it, including after a challenge or rate limit.
	if _, err := c.executeRefreshRequest(); err != nil {
		return err
	}

	var newAccessToken, newRefreshToken string
	for _, cookie := range c.httpClient.GetCookies(domainURL) {
		switch cookie.Name {
		case "access_token_web":
			newAccessToken = cookie.Value
		case "refresh_token_web":
			newRefreshToken = cookie.Value
		}
	}

	if newAccessToken == "" || newAccessToken == c.session.AccessToken {
		return fmt.Errorf("refresh response did not contain a changed access token")
	}

	c.session.AccessToken = newAccessToken
	if newRefreshToken != "" {
		c.session.RefreshToken = newRefreshToken
	}

	c.injectAuthCookie()
	c.rememberWarmupState()
	c.warmedUp = false

	log.Printf("[vinted] token refresh successful")
	return nil
}

func (c *Client) executeRefreshRequest() ([]byte, error) {
	refreshURL := fmt.Sprintf("https://%s/web/api/auth/refresh", c.session.Domain)

	req, err := http.NewRequest("POST", refreshURL, strings.NewReader(""))
	if err != nil {
		return nil, fmt.Errorf("create refresh request: %w", err)
	}
	req.Header = http.Header{
		"User-Agent":      {c.userAgent()},
		"Accept":          {"application/json, text/plain, */*"},
		"Accept-Language": {c.locale()},
		"Cache-Control":   {"no-cache"},
		"Pragma":          {"no-cache"},
		"Origin":          {fmt.Sprintf("https://%s", c.session.Domain)},
		"Referer":         {fmt.Sprintf("https://%s/session-refresh?ref_url=%%2F", c.session.Domain)},
		"Sec-Fetch-Dest":  {"empty"},
		"Sec-Fetch-Mode":  {"cors"},
		"Sec-Fetch-Site":  {"same-origin"},
	}
	c.setClientHints(req.Header)
	if c.csrfToken != "" {
		req.Header.Set("X-Csrf-Token", c.csrfToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("refresh request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFilterSearchResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read session refresh response: %w", err)
	}
	if len(body) > maxFilterSearchResponseBytes {
		return nil, fmt.Errorf("session refresh response exceeds limit")
	}
	log.Printf("[vinted] POST /web/api/auth/refresh -> %d", resp.StatusCode)

	if resp.StatusCode != 200 {
		return nil, vintedHTTPError("session refresh", resp.StatusCode, string(body))
	}

	return body, nil
}

// shouldAttemptTokenRefresh reports whether a failed request may be followed by
// one token refresh and one repeat. Only a definitive authentication failure
// qualifies; a 403 or a security challenge is a denial and is never answered
// with more requests.
func shouldAttemptTokenRefresh(err error) bool {
	if err == nil || ContextRejected(err) {
		return false
	}

	var authErr *AuthError
	if errors.As(err, &authErr) {
		return true
	}
	if status := UpstreamStatus(err); status != 0 {
		return status == http.StatusUnauthorized
	}

	return strings.Contains(err.Error(), "HTTP 401")
}

func (c *Client) GetFavourites(vintedUserID int64, page string) (*FavoritesResponse, error) {
	favs, err := c.doGetFavourites(vintedUserID, page)
	if err != nil && shouldAttemptTokenRefresh(err) && c.session.RefreshToken != "" {
		log.Printf("[vinted] get favorites got %v, attempting token refresh...", err)
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return nil, err
		}
		return c.doGetFavourites(vintedUserID, page)
	}
	return favs, err
}

func (c *Client) GetWardrobe(vintedUserID int64, page, perPage int, order string) (*WardrobeResponse, error) {
	wardrobe, err := c.doGetWardrobe(vintedUserID, page, perPage, order)
	if err != nil && shouldAttemptTokenRefresh(err) && c.session.RefreshToken != "" {
		log.Printf("[vinted] get wardrobe got %v, attempting token refresh...", err)
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return nil, err
		}
		return c.doGetWardrobe(vintedUserID, page, perPage, order)
	}
	return wardrobe, err
}

func (c *Client) doGetFavourites(vintedUserID int64, page string) (*FavoritesResponse, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed: %v", err)
	}

	u := fmt.Sprintf("https://%s/api/v2/users/%d/items/favourites", c.session.Domain, vintedUserID)
	if page != "" {
		u += "?page=" + url.QueryEscape(page)
	}

	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create favorites request: %w", err)
	}

	req.Header = c.apiHeaders()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do favorites request: %w", err)
	}
	defer resp.Body.Close()

	body, _ := readUpstreamBody(resp.Body)
	log.Printf("[vinted] GET /api/v2/users/%d/items/favourites -> %d (%d bytes)", vintedUserID, resp.StatusCode, len(body))

	if resp.StatusCode != 200 {
		// The upstream body is not passed on: it is returned to the caller
		// and can be an arbitrary error page.
		return nil, fmt.Errorf("vinted error: %d", resp.StatusCode)
	}

	var favs FavoritesResponse
	if err := json.Unmarshal(body, &favs); err != nil {
		return nil, fmt.Errorf("unmarshal favorites: %w", err)
	}

	return &favs, nil
}

func (c *Client) doGetWardrobe(vintedUserID int64, page, perPage int, order string) (*WardrobeResponse, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before get wardrobe: %v", err)
	}

	if page <= 0 {
		page = 1
	}
	if perPage <= 0 {
		perPage = 20
	}
	if order == "" {
		order = "relevance"
	}

	u := fmt.Sprintf(
		"https://%s/api/v2/wardrobe/%d/items?page=%d&per_page=%d&order=%s",
		c.session.Domain,
		vintedUserID,
		page,
		perPage,
		url.QueryEscape(order),
	)

	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create wardrobe request: %w", err)
	}

	req.Header = c.apiHeaders()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/member/%d", c.session.Domain, vintedUserID))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wardrobe request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := readUpstreamBody(resp.Body)
	log.Printf("[vinted] GET /api/v2/wardrobe/%d/items?page=%d&per_page=%d&order=%s -> %d (%d bytes)", vintedUserID, page, perPage, order, resp.StatusCode, len(body))

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}

	var wardrobe WardrobeResponse
	if err := json.Unmarshal(body, &wardrobe); err != nil {
		return nil, fmt.Errorf("unmarshal wardrobe: %w", err)
	}

	return &wardrobe, nil
}

func (c *Client) SearchBrands(catalogIDs []string, query string) ([]FilterOption, error) {
	normalizedCatalogIDs := normalizeCatalogIDs(catalogIDs)
	options, err := c.searchCatalogFilterOptions(
		normalizedCatalogIDs,
		query,
		"brand",
	)
	if err == nil {
		return options, nil
	}

	if filterSearchStatus(err) == http.StatusUnauthorized || filterSearchStatus(err) == http.StatusForbidden {
		if warmErr := c.ForceWarmUp(); warmErr != nil {
			log.Printf("[vinted] warmup retry failed for domain=%s: %v", c.session.Domain, warmErr)
		} else {
			options, err = c.searchCatalogFilterOptions(normalizedCatalogIDs, query, "brand")
			if err == nil {
				return options, nil
			}
		}
	}

	log.Printf("[vinted] catalog brand search unavailable for domain=%s, using gateway fallback: %v", c.session.Domain, err)
	fallbackOptions, fallbackErr := c.searchGatewayFilterOptions(normalizedCatalogIDs, query, "brand")
	if fallbackErr != nil {
		return nil, fmt.Errorf("catalog brand search failed: %v; gateway fallback failed: %w", err, fallbackErr)
	}
	return fallbackOptions, nil
}

func filterSearchStatus(err error) int {
	var searchErr *filterSearchError
	if errors.As(err, &searchErr) {
		return searchErr.StatusCode
	}
	return 0
}

func (c *Client) SearchPlatforms(catalogIDs []string, query string) ([]FilterOption, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before platform facets request: %v", err)
	}
	c.shareSessionWithFilterService()

	normalizedQuery := strings.TrimSpace(query)
	if normalizedQuery == "" {
		return nil, errors.New("query is required")
	}

	normalizedCatalogIDs := normalizeCatalogIDs(catalogIDs)
	if len(normalizedCatalogIDs) == 0 {
		normalizedCatalogIDs = []string{"3002"}
	}

	params := url.Values{
		"filter_code":            {"video_game_platform"},
		"attribute_ids[catalog]": {strings.Join(normalizedCatalogIDs, ",")},
	}
	u := fmt.Sprintf(
		"https://%s/svc-filters/filters/facets?%s",
		filterServiceHost(c.session.Domain),
		params.Encode(),
	)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create platform facets request: %w", err)
	}

	req.Header = c.filterServiceHeaders()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("platform facets request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := readUpstreamBody(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}

	var payload filterOptionsPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal platform facets: %w", err)
	}

	options := normalizeFilterOptionsPayload(payload)
	matches := make([]FilterOption, 0, len(options))
	for _, option := range options {
		if platformOptionMatches(option.Label, normalizedQuery) {
			matches = append(matches, option)
		}
	}
	return matches, nil
}

var (
	nonAlphaNumeric      = regexp.MustCompile(`[^a-z0-9]+`)
	platformSearchTokens = regexp.MustCompile(`[A-Za-z0-9]+`)
)

func normalizePlatformSearch(value string) string {
	return nonAlphaNumeric.ReplaceAllString(strings.ToLower(strings.TrimSpace(value)), "")
}

func platformOptionMatches(label, query string) bool {
	normalizedQuery := normalizePlatformSearch(query)
	if normalizedQuery == "" {
		return false
	}

	normalizedLabel := normalizePlatformSearch(label)
	if strings.Contains(normalizedLabel, normalizedQuery) {
		return true
	}

	aliases := []string{
		strings.ReplaceAll(normalizedLabel, "playstation", "ps"),
		strings.ReplaceAll(normalizedLabel, "nintendo", "n"),
	}
	words := platformSearchTokens.FindAllString(label, -1)
	if len(words) > 1 {
		var initials strings.Builder
		for _, word := range words {
			initials.WriteByte(strings.ToLower(word)[0])
		}
		aliases = append(aliases, initials.String())
	}

	for _, alias := range aliases {
		if strings.Contains(alias, normalizedQuery) {
			return true
		}
	}
	return false
}

func (c *Client) searchCatalogFilterOptions(catalogIDs []string, query string, filterCode string) ([]FilterOption, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before %s catalog search: %v", filterCode, err)
	}
	c.shareSessionWithFilterService()

	normalizedQuery := strings.TrimSpace(query)
	if normalizedQuery == "" {
		return nil, errors.New("query is required")
	}

	normalizedCatalogIDs := normalizeCatalogIDs(catalogIDs)
	u := buildCatalogFilterSearchURL(c.session.Domain, normalizedCatalogIDs, normalizedQuery, filterCode)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, &filterSearchError{Operation: "create catalog filter search request", Err: err}
	}

	req.Header = c.filterServiceHeaders()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &filterSearchError{Operation: "catalog filter search request", Err: err}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFilterSearchResponseBytes+1))
	if err != nil {
		return nil, &filterSearchError{Operation: "read catalog filter search response", Err: err}
	}
	if len(body) > maxFilterSearchResponseBytes {
		return nil, &filterSearchError{Operation: "catalog filter search response", Err: fmt.Errorf("response exceeds %d bytes", maxFilterSearchResponseBytes)}
	}
	log.Printf("[vinted] GET %s/svc-filters/filters/search code=%s query=%q catalogs=%s -> %d", filterServiceHost(c.session.Domain), filterCode, normalizedQuery, strings.Join(normalizedCatalogIDs, ","), resp.StatusCode)

	if resp.StatusCode != http.StatusOK {
		return nil, &filterSearchError{Operation: "catalog filter search", StatusCode: resp.StatusCode}
	}

	var payload filterOptionsPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &filterSearchError{Operation: "decode catalog filter search", StatusCode: resp.StatusCode, Err: err}
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, &filterSearchError{Operation: "decode catalog filter search schema", StatusCode: resp.StatusCode, Err: err}
	}
	if _, hasOptions := envelope["options"]; !hasOptions {
		if _, hasFilters := envelope["filters"]; !hasFilters {
			if _, hasFacets := envelope["facets"]; !hasFacets {
				return nil, &filterSearchError{Operation: "decode catalog filter search schema", StatusCode: resp.StatusCode, Err: errors.New("missing filter options")}
			}
		}
	}

	return normalizeFilterOptionsPayload(payload), nil
}

func buildCatalogFilterSearchURL(domain string, catalogIDs []string, query string, filterCode string) string {
	params := url.Values{
		"filter_search_code": {filterCode},
		"filter_search_text": {strings.TrimSpace(query)},
	}
	if ids := normalizeCatalogIDs(catalogIDs); len(ids) > 0 {
		params.Set("attribute_ids[catalog]", strings.Join(ids, ","))
	}
	return fmt.Sprintf("https://%s/svc-filters/filters/search?%s", filterServiceHost(domain), params.Encode())
}

// filterServiceHost is the host Vinted's web app sends catalogue filter
// requests to. Markets use api.<domain>; the US site keeps its www label.
func filterServiceHost(domain string) string {
	base := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(domain)), "www.")
	if base == "vinted.com" {
		return "api.www.vinted.com"
	}
	return "api." + base
}

// filterServiceHeaders describes the request as the marketplace page calling
// its API host, which is a different origin on the same site.
func (c *Client) filterServiceHeaders() http.Header {
	headers := c.apiHeaders()
	headers.Set("Platform", "web")
	headers.Set("X-Next-App", "marketplace-web")
	headers.Set("Sec-Fetch-Site", "same-site")
	return headers
}

// shareSessionWithFilterService hands the anonymous session cookies from the
// marketplace host to the filter API host. Vinted sets them for the
// marketplace host only, and the API host answers 403 without them.
func (c *Client) shareSessionWithFilterService() {
	marketplaceURL, err := url.Parse(fmt.Sprintf("https://%s/", c.session.Domain))
	if err != nil {
		return
	}
	filterURL, err := url.Parse(fmt.Sprintf("https://%s/", filterServiceHost(c.session.Domain)))
	if err != nil {
		return
	}
	if cookies := c.httpClient.GetCookies(marketplaceURL); len(cookies) > 0 {
		c.httpClient.SetCookies(filterURL, cookies)
	}
}

func (c *Client) searchGatewayFilterOptions(catalogIDs []string, query string, filterCode string) ([]FilterOption, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before %s gateway search: %v", filterCode, err)
	}

	normalizedQuery := strings.TrimSpace(query)
	if normalizedQuery == "" {
		return nil, errors.New("query is required")
	}

	normalizedCatalogIDs := normalizeCatalogIDs(catalogIDs)
	u := buildGatewayFilterSearchURL(
		c.session.Domain,
		normalizedCatalogIDs,
		normalizedQuery,
		filterCode,
	)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create %s gateway search request: %w", filterCode, err)
	}

	req.Header = c.apiHeaders()
	req.Header.Set("Platform", "web")
	req.Header.Set("X-Next-App", "marketplace-web")
	req.Header.Set("Referer", fmt.Sprintf("https://%s/catalog?search_text=%s", c.session.Domain, url.QueryEscape(normalizedQuery)))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s gateway search request failed: %w", filterCode, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFilterSearchResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s gateway search response: %w", filterCode, err)
	}
	if len(body) > maxFilterSearchResponseBytes {
		return nil, fmt.Errorf("%s gateway search response exceeds %d bytes", filterCode, maxFilterSearchResponseBytes)
	}
	log.Printf("[vinted] GET /web/gateway/svc-filters/filters/search code=%s query=%q catalogs=%s -> %d", filterCode, normalizedQuery, strings.Join(normalizedCatalogIDs, ","), resp.StatusCode)

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}

	var payload filterOptionsPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal %s gateway search: %w", filterCode, err)
	}

	return normalizeFilterOptionsPayload(payload), nil
}

func buildGatewayFilterSearchURL(
	domain string,
	catalogIDs []string,
	query string,
	filterCode string,
) string {
	params := url.Values{
		"filter_search_code": {filterCode},
		"filter_search_text": {query},
	}
	if len(catalogIDs) > 0 {
		params.Set("attribute_ids[catalog]", strings.Join(catalogIDs, ","))
	}
	return fmt.Sprintf(
		"https://%s/web/gateway/svc-filters/filters/search?%s",
		domain,
		params.Encode(),
	)
}

func normalizeCatalogIDs(catalogIDs []string) []string {
	seen := make(map[string]struct{}, len(catalogIDs))
	normalized := make([]string, 0, len(catalogIDs))
	for _, raw := range catalogIDs {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			if _, ok := seen[value]; ok {
				continue
			}
			seen[value] = struct{}{}
			normalized = append(normalized, value)
		}
	}
	return normalized
}

func normalizeFilterOptionsPayload(payload filterOptionsPayload) []FilterOption {
	entries := payload.Options
	if len(entries) == 0 {
		entries = payload.Filters
	}
	if len(entries) == 0 {
		entries = payload.Facets
	}

	options := make([]FilterOption, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		id := optionIDString(firstNonNil(entry.ID, entry.Value, entry.Code))
		label := strings.TrimSpace(firstNonEmptyString(entry.Title, entry.Label, entry.Name))
		if id == "" || label == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		options = append(options, FilterOption{ID: id, Label: label})
	}
	return options
}

func firstNonNil(values ...interface{}) interface{} {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func optionIDString(value interface{}) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case json.Number:
		return typed.String()
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

var brandPathPattern = regexp.MustCompile(`(?:^|/)brand/(\d+)-([a-z0-9][a-z0-9-]*)/?$`)
var htmlTitlePattern = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
var htmlH1Pattern = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
var htmlLinkPattern = regexp.MustCompile(`(?is)<link\b[^>]*>`)
var htmlAttributePattern = regexp.MustCompile(`(?is)([a-zA-Z][a-zA-Z0-9:_-]*)\s*=\s*["']([^"']*)["']`)
var htmlTagPattern = regexp.MustCompile(`(?is)<[^>]+>`)

func ParseVintedBrandURL(rawURL string) (int64, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return 0, "", errors.New("invalid Vinted brand URL")
	}
	if parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" {
		return 0, "", errors.New("brand URL must be an HTTPS Vinted URL")
	}
	host := strings.ToLower(parsed.Hostname())
	if !isSupportedBrandHost(host) {
		return 0, "", errors.New("unsupported Vinted brand domain")
	}

	matches := brandPathPattern.FindStringSubmatch(strings.TrimSuffix(parsed.EscapedPath(), "/"))
	if len(matches) != 3 {
		return 0, "", errors.New("URL must point to a Vinted brand page")
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	if !strings.HasPrefix(path, "/brand/") && !strings.HasPrefix(path, "/catalog/") {
		return 0, "", errors.New("URL must point to a Vinted brand page")
	}

	brandID, err := strconv.ParseInt(matches[1], 10, 64)
	if err != nil || brandID <= 0 {
		return 0, "", errors.New("invalid Vinted brand ID")
	}
	return brandID, matches[2], nil
}

func isSupportedBrandHost(host string) bool {
	for _, domain := range brandSearchDomains {
		if host == domain || host == strings.TrimPrefix(domain, "www.") {
			return true
		}
	}
	return false
}

func (c *Client) ResolveBrandPage(rawURL string) (*BrandPageResolution, error) {
	brandID, slug, err := ParseVintedBrandURL(rawURL)
	if err != nil {
		return nil, err
	}
	if !isSupportedBrandHost(strings.ToLower(c.session.Domain)) {
		return nil, errors.New("unsupported regional Vinted domain")
	}

	if err := c.ForceCatalogWarmUp(); err != nil {
		log.Printf("[vinted] catalog warmup failed before brand page validation for domain=%s: %v", c.session.Domain, err)
	}

	currentURL := fmt.Sprintf("https://%s/brand/%d-%s", c.session.Domain, brandID, slug)
	wasFollowingRedirects := c.httpClient.GetFollowRedirect()
	c.httpClient.SetFollowRedirect(false)
	defer c.httpClient.SetFollowRedirect(wasFollowingRedirects)

	for redirectCount := 0; redirectCount <= maxBrandPageRedirects; redirectCount++ {
		req, err := http.NewRequest("GET", currentURL, nil)
		if err != nil {
			return nil, fmt.Errorf("create brand page request: %w", err)
		}
		req.Header = http.Header{
			"User-Agent":      {c.userAgent()},
			"Accept":          {"text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"},
			"Accept-Language": {c.locale() + ",en;q=0.8"},
			"Referer":         {fmt.Sprintf("https://%s/catalog", c.session.Domain)},
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("brand page request failed: %w", err)
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			resp.Body.Close()
			location := strings.TrimSpace(resp.Header.Get("Location"))
			if location == "" || redirectCount == maxBrandPageRedirects {
				return nil, errors.New("invalid Vinted brand page redirect")
			}
			nextURL, err := req.URL.Parse(location)
			if err != nil || nextURL.Scheme != "https" || !strings.EqualFold(nextURL.Hostname(), c.session.Domain) || nextURL.Port() != "" {
				return nil, errors.New("Vinted brand page redirected outside the selected region")
			}
			currentURL = nextURL.String()
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBrandPageInspectionBytes))
		resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read brand page response: %w", readErr)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("brand page returned HTTP %d", resp.StatusCode)
		}
		if contentType := strings.ToLower(resp.Header.Get("Content-Type")); contentType != "" && !strings.Contains(contentType, "text/html") {
			return nil, errors.New("brand page did not return HTML")
		}

		resolution, err := validateBrandPageHTML(body, c.session.Domain, brandID)
		if err != nil {
			return nil, err
		}
		return resolution, nil
	}

	return nil, errors.New("too many Vinted brand page redirects")
}

func validateBrandPageHTML(body []byte, domain string, expectedBrandID int64) (*BrandPageResolution, error) {
	titleMatch := htmlTitlePattern.FindSubmatch(body)
	h1Match := htmlH1Pattern.FindSubmatch(body)
	if len(titleMatch) != 2 || len(h1Match) != 2 {
		return nil, errors.New("Vinted brand page is missing its official title")
	}

	title := normalizeHTMLText(string(titleMatch[1]))
	h1 := normalizeHTMLText(string(h1Match[1]))
	label := brandLabelFromPageTitle(title)
	if label == "" || h1 == "" || !strings.EqualFold(label, h1) {
		return nil, errors.New("Vinted brand page title does not match its brand name")
	}

	canonical := ""
	for _, linkTag := range htmlLinkPattern.FindAll(body, -1) {
		attributes := make(map[string]string)
		for _, match := range htmlAttributePattern.FindAllSubmatch(linkTag, -1) {
			attributes[strings.ToLower(string(match[1]))] = html.UnescapeString(string(match[2]))
		}
		if strings.EqualFold(attributes["rel"], "canonical") {
			canonical = strings.TrimSpace(attributes["href"])
			break
		}
	}
	if canonical == "" {
		return nil, errors.New("Vinted brand page is missing its canonical URL")
	}

	canonicalURL, err := url.Parse(canonical)
	if err != nil || canonicalURL.Scheme != "https" || !strings.EqualFold(canonicalURL.Hostname(), domain) || canonicalURL.Port() != "" {
		return nil, errors.New("Vinted brand page has an invalid canonical URL")
	}
	canonicalMatches := brandPathPattern.FindStringSubmatch(strings.TrimSuffix(canonicalURL.EscapedPath(), "/"))
	if len(canonicalMatches) != 3 || canonicalMatches[1] != strconv.FormatInt(expectedBrandID, 10) {
		return nil, errors.New("Vinted brand page canonical ID does not match")
	}

	return &BrandPageResolution{
		ID:           strconv.FormatInt(expectedBrandID, 10),
		Label:        label,
		CanonicalURL: canonicalURL.String(),
	}, nil
}

// brandLabelFromPageTitle returns the brand name a Vinted brand page titles
// itself with. Most markets use "Brand | Vinted"; the English-language ones
// insert a tagline, as in "Brand | Explore Second-Hand Sneakers | Vinted".
func brandLabelFromPageTitle(title string) string {
	withoutSite, isVintedTitle := strings.CutSuffix(strings.TrimSpace(title), "| Vinted")
	if !isVintedTitle {
		return ""
	}
	label, _, _ := strings.Cut(withoutSite, " | ")
	return strings.TrimSpace(label)
}

func normalizeHTMLText(value string) string {
	withoutTags := htmlTagPattern.ReplaceAllString(value, " ")
	return strings.Join(strings.Fields(html.UnescapeString(withoutTags)), " ")
}

var isoCountryMap = map[string]string{
	"DE": "🇩🇪 DE", "FR": "🇫🇷 FR", "IT": "🇮🇹 IT", "ES": "🇪🇸 ES",
	"NL": "🇳🇱 NL", "PL": "🇵🇱 PL", "AT": "🇦🇹 AT", "BE": "🇧🇪 BE",
	"GB": "🇬🇧 UK", "UK": "🇬🇧 UK", "LU": "🇱🇺 LU", "PT": "🇵🇹 PT",
	"CZ": "🇨🇿 CZ", "SK": "🇸🇰 SK", "LT": "🇱🇹 LT", "SE": "🇸🇪 SE",
	"DK": "🇩🇰 DK", "RO": "🇷🇴 RO", "HU": "🇭🇺 HU", "HR": "🇭🇷 HR",
	"FI": "🇫🇮 FI", "IE": "🇮🇪 IE", "SI": "🇸🇮 SI", "EE": "🇪🇪 EE",
	"LV": "🇱🇻 LV", "GR": "🇬🇷 GR", "US": "🇺🇸 US",
}

var countryMap = map[string]string{
	"DEUTSCHLAND": "🇩🇪 DE", "GERMANY": "🇩🇪 DE",
	"FRANCE": "🇫🇷 FR", "FRANKREICH": "🇫🇷 FR",
	"ITALIA": "🇮🇹 IT", "ITALY": "🇮🇹 IT", "ITALIEN": "🇮🇹 IT",
	"ESPAÑA": "🇪🇸 ES", "SPAIN": "🇪🇸 ES", "SPANIEN": "🇪🇸 ES",
	"NEDERLAND": "🇳🇱 NL", "NETHERLANDS": "🇳🇱 NL", "NIEDERLANDE": "🇳🇱 NL",
	"POLSKA": "🇵🇱 PL", "POLAND": "🇵🇱 PL", "POLEN": "🇵🇱 PL",
	"ÖSTERREICH": "🇦🇹 AT", "AUSTRIA": "🇦🇹 AT",
	"BELGIË": "🇧🇪 BE", "BELGIUM": "🇧🇪 BE", "BELGIEN": "🇧🇪 BE",
	"UNITED KINGDOM": "🇬🇧 UK", "GROSSBRITANNIEN": "🇬🇧 UK",
	"LUXEMBOURG": "🇱🇺 LU", "LUXEMBURG": "🇱🇺 LU",
	"PORTUGAL":        "🇵🇹 PT",
	"ČESKÁ REPUBLIKA": "🇨🇿 CZ", "TSCHECHIEN": "🇨🇿 CZ",
	"SLOVENSKO": "🇸🇰 SK", "SLOWAKEI": "🇸🇰 SK",
	"LIETUVA": "🇱🇹 LT", "LITAUEN": "🇱🇹 LT",
	"SVERIGE": "🇸🇪 SE", "SCHWEDEN": "🇸🇪 SE",
	"DANMARK": "🇩🇰 DK", "DÄNEMARK": "🇩🇰 DK",
	"ROMÂNIA": "🇷🇴 RO", "RUMÄNIEN": "🇷🇴 RO",
	"MAGYARORSZÁG": "🇭🇺 HU", "UNGARN": "🇭🇺 HU",
	"HRVATSKA": "🇭🇷 HR", "KROATIEN": "🇭🇷 HR",
	"SUOMI": "🇫🇮 FI", "FINLAND": "🇫🇮 FI", "FINNLAND": "🇫🇮 FI",
	"IRELAND": "🇮🇪 IE", "IRLAND": "🇮🇪 IE",
	"SLOVENIJA": "🇸🇮 SI", "SLOWENIEN": "🇸🇮 SI",
	"EESTI": "🇪🇪 EE", "ESTLAND": "🇪🇪 EE",
	"LATVIJA": "🇱🇻 LV", "LETTLAND": "🇱🇻 LV",
	"ΕΛΛΆΔΑ": "🇬🇷 GR", "GREECE": "🇬🇷 GR", "GRIECHENLAND": "🇬🇷 GR",
	"UNITED STATES": "🇺🇸 US", "USA": "🇺🇸 US", "VEREINIGTE STAATEN": "🇺🇸 US",
}

func (c *Client) GetItem(itemID int64) (*VintedItemDetailResponse, error) {
	u := fmt.Sprintf("https://%s/api/v2/items/%d?localization=%s", c.session.Domain, itemID, c.locale())
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}

	req.Header = c.apiHeaders()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/items/%d", c.session.Domain, itemID))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := readUpstreamBody(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("item detail error: %d (%.100s)", resp.StatusCode, string(body))
	}

	var detail VintedItemDetailResponse
	if err := json.Unmarshal(body, &detail); err != nil {
		var alt struct {
			ID     int64         `json:"id"`
			Photos []VintedPhoto `json:"photos"`
			User   struct {
				ID                 int64   `json:"id"`
				CountryCode        string  `json:"country_iso_code"`
				FeedbackCount      int     `json:"feedback_count"`
				FeedbackReputation float64 `json:"feedback_reputation"`
			} `json:"user"`
		}
		if err2 := json.Unmarshal(body, &alt); err2 == nil && alt.ID != 0 {
			detail.Item.ID = alt.ID
			detail.Item.Photos = alt.Photos
			detail.Item.User.ID = alt.User.ID
			detail.Item.User.CountryCode = alt.User.CountryCode
			detail.Item.User.FeedbackCount = alt.User.FeedbackCount
			detail.Item.User.FeedbackReputation = alt.User.FeedbackReputation
			return &detail, nil
		}
		return nil, fmt.Errorf("unmarshal item detail: %w", err)
	}

	if detail.Item.ID == 0 {
		detail.Item.ID = itemID
	}

	return &detail, nil
}

func (c *Client) GetSellerInfo(userID int64) (*SellerInfo, error) {
	if info, ok := globalSellerCache.Get(userID); ok {
		return &info, nil
	}

	u := fmt.Sprintf("https://%s/api/v2/users/%d?localization=%s", c.session.Domain, userID, c.locale())
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}

	req.Header = c.apiHeaders()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("user detail error: %d", resp.StatusCode)
	}

	var wrapper struct {
		User struct {
			CountryCode        string  `json:"country_iso_code"`
			CountryTitle       string  `json:"country_title"`
			FeedbackReputation float64 `json:"feedback_reputation"`
			FeedbackCount      int     `json:"feedback_count"`
		} `json:"user"`
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamBodyBytes)).Decode(&wrapper); err != nil {
		return nil, err
	}

	info := SellerInfo{
		Location: "Unknown",
		Rating:   "No rating",
	}

	code := strings.ToUpper(wrapper.User.CountryCode)
	if flag, ok := isoCountryMap[code]; ok {
		info.Location = flag
	} else if wrapper.User.CountryTitle != "" {
		if flag, ok := countryMap[strings.ToUpper(wrapper.User.CountryTitle)]; ok {
			info.Location = flag
		}
	}

	if wrapper.User.FeedbackCount > 0 {
		r := wrapper.User.FeedbackReputation * 5.0
		info.Rating = fmt.Sprintf("⭐ %.1f (%d)", r, wrapper.User.FeedbackCount)
	}

	globalSellerCache.Set(userID, info)
	return &info, nil
}

func (c *Client) EnrichFavorites(favs *FavoritesResponse) {
	if favs == nil || len(favs.Items) == 0 {
		return
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, 5)

	log.Printf("[vinted] enriching %d favorites with seller info for user %d...", len(favs.Items), c.session.VintedUserID)

	for i := range favs.Items {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			item := &favs.Items[idx]

			sInfo, err := c.GetSellerInfo(item.User.ID)
			if err == nil {
				item.Location = sInfo.Location
				item.Rating = sInfo.Rating
			}
		}(i)
	}

	wg.Wait()
}

func (c *Client) SendMessage(itemID, sellerID int64, message string) error {
	err := c.doSendMessage(itemID, sellerID, message)
	if err != nil && strings.Contains(err.Error(), "HTTP 401") && c.session.RefreshToken != "" {
		log.Printf("[vinted] send message got 401, attempting token refresh...")
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return err
		}
		return c.doSendMessage(itemID, sellerID, message)
	}
	return err
}

// SendAutomaticMessage never repeats a mutation after an upstream failure.
func (c *Client) SendAutomaticMessage(itemID, sellerID int64, message string) error {
	if err := c.WarmUp(); err != nil {
		return err
	}
	return c.doSendMessage(itemID, sellerID, message)
}

func (c *Client) GetInbox(page, perPage int) (*InboxResponse, error) {
	inbox, err := c.doGetInbox(page, perPage)
	if err != nil && (strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403")) && c.session.RefreshToken != "" {
		log.Printf("[vinted] get inbox got %v, attempting token refresh...", err)
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return nil, err
		}
		return c.doGetInbox(page, perPage)
	}
	return inbox, err
}

func (c *Client) GetNotifications(page, perPage int) (*NotificationsResponse, error) {
	notifications, err := c.doGetNotifications(page, perPage)
	if err == nil {
		return notifications, nil
	}

	if shouldAttemptTokenRefresh(err) {
		if warmErr := c.ForceWarmUp(); warmErr == nil {
			if retried, retryErr := c.doGetNotifications(page, perPage); retryErr == nil {
				return retried, nil
			} else {
				err = retryErr
			}
		}
	}

	if shouldAttemptTokenRefresh(err) && c.session.RefreshToken != "" {
		log.Printf("[vinted] get notifications got %v, attempting token refresh...", err)
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return nil, err
		}
		return c.doGetNotifications(page, perPage)
	}
	return notifications, err
}

func (c *Client) doGetInbox(page, perPage int) (*InboxResponse, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before get inbox: %v", err)
	}

	if page <= 0 {
		page = 1
	}
	if perPage <= 0 {
		perPage = 20
	}

	u := fmt.Sprintf("https://%s/api/v2/inbox?page=%d&per_page=%d", c.session.Domain, page, perPage)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create inbox request: %w", err)
	}
	req.Header = c.apiHeaders()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/inbox", c.session.Domain))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("inbox request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := readUpstreamBody(resp.Body)
	log.Printf("[vinted] GET /api/v2/inbox?page=%d&per_page=%d -> %d (%d bytes)", page, perPage, resp.StatusCode, len(body))

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}

	var inbox InboxResponse
	if err := json.Unmarshal(body, &inbox); err != nil {
		return nil, fmt.Errorf("parse inbox response: %w", err)
	}

	return &inbox, nil
}

func (c *Client) doGetNotifications(page, perPage int) (*NotificationsResponse, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before get notifications: %v", err)
	}

	if page <= 0 {
		page = 1
	}
	if perPage <= 0 {
		perPage = 5
	}

	u := fmt.Sprintf("https://%s/web/gateway/inbox-notifications/v1/notifications?page=%d&per_page=%d", c.session.Domain, page, perPage)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create notifications request: %w", err)
	}
	req.Header = c.apiHeaders()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/", c.session.Domain))
	req.Header.Set("Platform", "web")
	req.Header.Set("X-Next-App", "marketplace-web")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("notifications request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	contentType := resp.Header.Get("Content-Type")
	log.Printf("[vinted] GET /web/gateway/inbox-notifications/v1/notifications?page=%d&per_page=%d -> %d content_type=%q bytes=%d", page, perPage, resp.StatusCode, contentType, len(body))

	if resp.StatusCode != 200 {
		return nil, newUpstreamHTTPError("fetch notifications", resp.StatusCode, contentType, body)
	}

	var notifications NotificationsResponse
	if err := json.Unmarshal(body, &notifications); err != nil {
		return nil, fmt.Errorf("parse notifications response: %w", err)
	}

	for i := range notifications.Notifications {
		notifications.Notifications[i].URL = c.notificationWebURL(notifications.Notifications[i].Link)
	}

	return &notifications, nil
}

func (c *Client) notificationWebURL(rawLink string) string {
	if rawLink == "" {
		return ""
	}
	if strings.HasPrefix(rawLink, "/") {
		return fmt.Sprintf("https://%s%s", c.session.Domain, rawLink)
	}
	if strings.HasPrefix(rawLink, "http://") || strings.HasPrefix(rawLink, "https://") {
		return rawLink
	}
	if !strings.Contains(rawLink, "://") {
		return rawLink
	}

	parsed, err := url.Parse(rawLink)
	if err != nil {
		return rawLink
	}

	portalDomain := c.session.Domain
	if portal := strings.TrimSpace(parsed.Query().Get("portal")); portal != "" {
		portalDomain = domainForPortal(portal)
	}

	switch parsed.Host {
	case "messaging":
		itemID := strings.TrimSpace(parsed.Query().Get("item_id"))
		if itemID != "" {
			return fmt.Sprintf("https://%s/items/%s", portalDomain, itemID)
		}
		return fmt.Sprintf("https://%s/inbox", portalDomain)
	case "item":
		itemID := strings.TrimSpace(parsed.Query().Get("item_id"))
		if itemID != "" {
			return fmt.Sprintf("https://%s/items/%s", portalDomain, itemID)
		}
	}

	return fmt.Sprintf("https://%s/", portalDomain)
}

func domainForPortal(portal string) string {
	switch strings.ToLower(strings.TrimSpace(portal)) {
	case "de":
		return "www.vinted.de"
	case "fr":
		return "www.vinted.fr"
	case "es":
		return "www.vinted.es"
	case "it":
		return "www.vinted.it"
	case "nl":
		return "www.vinted.nl"
	case "pl":
		return "www.vinted.pl"
	case "uk":
		return "www.vinted.co.uk"
	case "ie":
		return "www.vinted.ie"
	case "com":
		return "www.vinted.com"
	default:
		return "www.vinted.de"
	}
}

func (c *Client) GetConversationReplies(conversationID int64, page, perPage int) (map[string]interface{}, error) {
	data, err := c.doGetConversationReplies(conversationID, page, perPage)
	if err != nil && (strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403")) && c.session.RefreshToken != "" {
		log.Printf("[vinted] get conversation replies got %v, attempting token refresh...", err)
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return nil, err
		}
		return c.doGetConversationReplies(conversationID, page, perPage)
	}
	return data, err
}

func (c *Client) doGetConversationReplies(conversationID int64, page, perPage int) (map[string]interface{}, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before get conversation replies: %v", err)
	}
	return c.getConversationDetail(conversationID)
}

func (c *Client) getConversationDetail(conversationID int64) (map[string]interface{}, error) {
	u := fmt.Sprintf("https://%s/api/v2/conversations/%d", c.session.Domain, conversationID)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create conversation detail request: %w", err)
	}
	req.Header = c.apiHeaders()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/inbox/%d", c.session.Domain, conversationID))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("conversation detail request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := readUpstreamBody(resp.Body)
	log.Printf("[vinted] GET /api/v2/conversations/%d -> %d (%d bytes)", conversationID, resp.StatusCode, len(body))

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("parse conversation detail response: %w", err)
	}

	return payload, nil
}

func (c *Client) ReplyToConversation(conversationID int64, message string) error {
	err := c.doReplyToConversation(conversationID, message)
	if err != nil && strings.Contains(err.Error(), "HTTP 401") && c.session.RefreshToken != "" {
		log.Printf("[vinted] reply to conversation got 401, attempting token refresh...")
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return err
		}
		return c.doReplyToConversation(conversationID, message)
	}
	return err
}

func (c *Client) doReplyToConversation(conversationID int64, message string) error {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before reply to conversation: %v", err)
	}

	replyURL := fmt.Sprintf("https://%s/api/v2/conversations/%d/replies", c.session.Domain, conversationID)
	replyPayload := map[string]interface{}{
		"reply": map[string]interface{}{
			"body":                                   message,
			"photo_temp_uuids":                       nil,
			"is_personal_data_sharing_check_skipped": false,
		},
	}
	replyBody, _ := json.Marshal(replyPayload)

	req, err := http.NewRequest("POST", replyURL, strings.NewReader(string(replyBody)))
	if err != nil {
		return fmt.Errorf("create conversation reply request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/inbox/%d", c.session.Domain, conversationID))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("conversation reply request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)
	bodyStr := strings.TrimSpace(string(respBody))

	log.Printf("[vinted] POST /api/v2/conversations/%d/replies -> %d (%d bytes)", conversationID, resp.StatusCode, len(bodyStr))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	return fmt.Errorf("send reply failed (HTTP %d): %s", resp.StatusCode, truncate(bodyStr, 300))
}

func (c *Client) doSendMessage(itemID, sellerID int64, message string) error {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before send message: %v", err)
	}

	convoURL := fmt.Sprintf("https://%s/api/v2/conversations", c.session.Domain)
	convoPayload := map[string]interface{}{
		"initiator":        "ask_seller",
		"item_id":          fmt.Sprintf("%d", itemID),
		"opposite_user_id": fmt.Sprintf("%d", sellerID),
	}
	convoBody, _ := json.Marshal(convoPayload)

	req, err := http.NewRequest("POST", convoURL, strings.NewReader(string(convoBody)))
	if err != nil {
		return fmt.Errorf("create conversation request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("conversation request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)
	bodyStr := strings.TrimSpace(string(respBody))

	log.Printf("[vinted] POST /api/v2/conversations -> %d", resp.StatusCode)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("create conversation failed (HTTP %d): %s", resp.StatusCode, truncate(bodyStr, 300))
	}

	var convoResp struct {
		Conversation struct {
			ID int64 `json:"id"`
		} `json:"conversation"`
	}
	if err := json.Unmarshal(respBody, &convoResp); err != nil {
		return fmt.Errorf("parse conversation response: %w", err)
	}
	convoID := convoResp.Conversation.ID
	if convoID == 0 {
		var alt struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(respBody, &alt); err == nil && alt.ID > 0 {
			convoID = alt.ID
		}
	}
	if convoID == 0 {
		return fmt.Errorf("could not extract conversation ID from response: %.200s", bodyStr)
	}

	log.Printf("[vinted] created conversation %d for item %d", convoID, itemID)

	replyURL := fmt.Sprintf("https://%s/api/v2/conversations/%d/replies", c.session.Domain, convoID)
	replyPayload := map[string]interface{}{
		"reply": map[string]interface{}{
			"body":                                   message,
			"photo_temp_uuids":                       nil,
			"is_personal_data_sharing_check_skipped": false,
		},
	}
	replyBody, _ := json.Marshal(replyPayload)

	req2, err := http.NewRequest("POST", replyURL, strings.NewReader(string(replyBody)))
	if err != nil {
		return fmt.Errorf("create reply request: %w", err)
	}
	req2.Header = c.apiHeadersWithBody()

	resp2, err := c.httpClient.Do(req2)
	if err != nil {
		return fmt.Errorf("reply request failed: %w", err)
	}
	defer resp2.Body.Close()

	respBody2, _ := io.ReadAll(resp2.Body)
	bodyStr2 := strings.TrimSpace(string(respBody2))

	log.Printf("[vinted] POST /api/v2/conversations/%d/replies -> %d", convoID, resp2.StatusCode)

	if resp2.StatusCode >= 200 && resp2.StatusCode < 300 {
		log.Printf("[vinted] message sent to seller %d for item %d", sellerID, itemID)
		return nil
	}

	return fmt.Errorf("send reply failed (HTTP %d): %s", resp2.StatusCode, truncate(bodyStr2, 300))
}

func (c *Client) SendOffer(itemID, sellerID int64, price string, currency string) error {
	err := c.doSendOffer(itemID, sellerID, price, currency)
	if err != nil && strings.Contains(err.Error(), "HTTP 401") && c.session.RefreshToken != "" {
		log.Printf("[vinted] send offer got 401, attempting token refresh...")
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return err
		}
		return c.doSendOffer(itemID, sellerID, price, currency)
	}
	return err
}

// SendAutomaticOffer never repeats a mutation after an upstream failure.
func (c *Client) SendAutomaticOffer(itemID, sellerID int64, price string, currency string) error {
	if err := c.WarmUp(); err != nil {
		return err
	}
	return c.doSendOffer(itemID, sellerID, price, currency)
}

func (c *Client) doSendOffer(itemID, sellerID int64, price string, currency string) error {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before send offer: %v", err)
	}

	convoURL := fmt.Sprintf("https://%s/api/v2/conversations", c.session.Domain)
	convoPayload := map[string]interface{}{
		"initiator":        "ask_seller",
		"item_id":          fmt.Sprintf("%d", itemID),
		"opposite_user_id": fmt.Sprintf("%d", sellerID),
	}
	body, _ := json.Marshal(convoPayload)

	req, err := http.NewRequest("POST", convoURL, strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create conversation request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("conversation request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := readUpstreamBody(resp.Body)
	bodyStr := strings.TrimSpace(string(respBody))

	log.Printf("[vinted] POST /api/v2/conversations (for offer context) -> %d", resp.StatusCode)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("failed to get transaction/conversation context (HTTP %d): %s", resp.StatusCode, truncate(bodyStr, 300))
	}

	var convoResp struct {
		Conversation struct {
			Transaction struct {
				ID int64 `json:"id"`
			} `json:"transaction"`
		} `json:"conversation"`
	}

	if err := json.Unmarshal(respBody, &convoResp); err != nil {
		return fmt.Errorf("parse conversation response for tx id: %w", err)
	}

	txID := convoResp.Conversation.Transaction.ID
	if txID == 0 {
		return fmt.Errorf("could not extract transaction ID from conversation response: %.200s", bodyStr)
	}

	log.Printf("[vinted] found transaction ID %d for offer", txID)

	offerURL := fmt.Sprintf("https://%s/api/v2/transactions/%d/offer_requests", c.session.Domain, txID)
	offerPayload := map[string]interface{}{
		"offer_request": map[string]string{
			"price":    price,
			"currency": currency,
		},
	}
	offerBody, _ := json.Marshal(offerPayload)

	req2, err := http.NewRequest("POST", offerURL, strings.NewReader(string(offerBody)))
	if err != nil {
		return fmt.Errorf("create offer request: %w", err)
	}
	req2.Header = c.apiHeadersWithBody()

	resp2, err := c.httpClient.Do(req2)
	if err != nil {
		return fmt.Errorf("offer request failed: %w", err)
	}
	defer resp2.Body.Close()

	respBody2, _ := io.ReadAll(resp2.Body)
	bodyStr2 := strings.TrimSpace(string(respBody2))

	log.Printf("[vinted] POST /api/v2/transactions/%d/offer_requests -> %d", txID, resp2.StatusCode)

	if resp2.StatusCode >= 200 && resp2.StatusCode < 300 {
		log.Printf("[vinted] offer sent for item %d (price: %s %s)", itemID, price, currency)
		return nil
	}

	var errResp struct {
		Message string `json:"message"`
		Code    int    `json:"code"`
	}
	if err := json.Unmarshal(respBody2, &errResp); err == nil && errResp.Message != "" {
		return fmt.Errorf("offer failed: %s", errResp.Message)
	}

	return fmt.Errorf("send offer failed (HTTP %d): %s", resp2.StatusCode, truncate(bodyStr2, 300))
}
