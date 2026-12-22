package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vintrack-worker/internal/cache"
	"vintrack-worker/internal/database"
	"vintrack-worker/internal/model"
	"vintrack-worker/internal/proxy"

	http "github.com/bogdanfinn/fhttp"
)

type SellerInfo struct {
	Region          string
	Rating          string
	RatingStars     float64
	RatingCount     int
	RatingAvailable bool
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

type sellerCacheEntry struct {
	info      SellerInfo
	counter   uint64
	fetchedAt time.Time
}

type sellerInfoCache struct {
	mu      sync.RWMutex
	cache   map[string]sellerCacheEntry
	counter uint64
}

var sellerCache = &sellerInfoCache{
	cache: make(map[string]sellerCacheEntry, 4096),
}

func sellerCacheKey(domain string, userID int64) string {
	return fmt.Sprintf("%s:%d", cache.SellerScope(domain), userID)
}

// sellerFailureKey stays per marketplace: a rejected request says something
// about that regional host, not about the seller elsewhere.
func sellerFailureKey(domain string, userID int64) string {
	return fmt.Sprintf("%s:%d", strings.ToLower(strings.TrimSpace(domain)), userID)
}

func (c *sellerInfoCache) Get(domain string, userID int64, ttl time.Duration) (SellerInfo, bool) {
	info, _, ok := c.GetWithFetchedAt(domain, userID, ttl)
	return info, ok
}

func (c *sellerInfoCache) GetWithFetchedAt(domain string, userID int64, ttl time.Duration) (SellerInfo, time.Time, bool) {
	key := sellerCacheKey(domain, userID)
	c.mu.RLock()
	entry, ok := c.cache[key]
	c.mu.RUnlock()
	if ok && ttl > 0 && time.Since(entry.fetchedAt) > ttl {
		c.mu.Lock()
		delete(c.cache, key)
		c.mu.Unlock()
		return SellerInfo{}, time.Time{}, false
	}
	if ok {
		n := atomic.AddUint64(&c.counter, 1)
		c.mu.Lock()
		if e, exists := c.cache[key]; exists {
			e.counter = n
			c.cache[key] = e
		}
		c.mu.Unlock()
	}
	return entry.info, entry.fetchedAt, ok
}

func (c *sellerInfoCache) Set(domain string, userID int64, info SellerInfo, fetchedAt time.Time) {
	key := sellerCacheKey(domain, userID)
	if fetchedAt.IsZero() {
		fetchedAt = time.Now()
	}
	n := atomic.AddUint64(&c.counter, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) > 50000 {
		minCounter := n
		for _, e := range c.cache {
			if e.counter < minCounter {
				minCounter = e.counter
			}
		}
		mid := minCounter + (n-minCounter)/2
		for k, e := range c.cache {
			if e.counter < mid {
				delete(c.cache, k)
			}
		}
	}
	c.cache[key] = sellerCacheEntry{info: info, counter: n, fetchedAt: fetchedAt}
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

func logSellerEnrichmentSuccess(source string, userID int64, info SellerInfo) {
	if sellerSuccessLogCounter.Add(1)%100 != 1 {
		return
	}
	log.Printf("[seller-enrich] user=%d source=%s success region=%q rating=%q rating_available=%v", userID, source, info.Region, info.Rating, info.RatingAvailable)
}

func logSellerEnrichmentFailure(source string, userID int64, format string, args ...interface{}) {
	key := fmt.Sprintf("%s:%d", source, userID)
	now := time.Now()
	sellerFailureLogMu.Lock()
	if last := sellerFailureLogAt[key]; now.Sub(last) < 30*time.Second {
		sellerFailureLogMu.Unlock()
		return
	}
	sellerFailureLogAt[key] = now
	if len(sellerFailureLogAt) > 10000 {
		for candidate, at := range sellerFailureLogAt {
			if now.Sub(at) > time.Minute {
				delete(sellerFailureLogAt, candidate)
			}
		}
	}
	sellerFailureLogMu.Unlock()
	msg := fmt.Sprintf(format, args...)
	log.Printf("[seller-enrich] user=%d source=%s failed %s", userID, source, msg)
}

var (
	sellerSuccessLogCounter atomic.Uint64
	sellerFailureLogMu      sync.Mutex
	sellerFailureLogAt      = make(map[string]time.Time)
)

func isSellerInfoComplete(info SellerInfo) bool {
	return info.Region != "" && info.RatingAvailable
}

// sellerFetchFailureKind classifies why a remote seller lookup failed so
// metrics and negative caching can distinguish causes instead of collapsing
// every non-success into one counter.
type sellerFetchFailureKind int

const (
	failureNone sellerFetchFailureKind = iota
	failureTimeout
	failureCanceled
	failureAuth        // HTTP 401/403
	failureRateLimited // HTTP 429
	failureServerError // HTTP 5xx
	failureDecodeError // malformed/undecodable JSON body
	failureEmptyResponse
	failureNoRegion // 200 with a valid user but no mappable country
	failureNoClient // no healthy seller client available to dispatch the request
	failureNetwork  // transport-level error (no HTTP response at all)
	failureUnknown
)

func (k sellerFetchFailureKind) String() string {
	switch k {
	case failureNone:
		return "none"
	case failureTimeout:
		return "timeout"
	case failureCanceled:
		return "canceled"
	case failureAuth:
		return "auth"
	case failureRateLimited:
		return "rate_limited"
	case failureServerError:
		return "server_error"
	case failureDecodeError:
		return "decode_error"
	case failureEmptyResponse:
		return "empty_response"
	case failureNoRegion:
		return "no_region"
	case failureNoClient:
		return "no_client"
	case failureNetwork:
		return "network"
	default:
		return "unknown"
	}
}

// sellerFetchError carries a classification alongside the underlying error so
// callers far from the HTTP call site (metrics, negative caching) can bucket
// a failure without re-parsing status codes or error strings.
type sellerFetchError struct {
	kind   sellerFetchFailureKind
	status int
	err    error
}

func (e *sellerFetchError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return fmt.Sprintf("seller fetch failed (%s)", e.kind)
}

func (e *sellerFetchError) Unwrap() error { return e.err }

// classifySellerFetchError buckets any error returned from the seller fetch
// path, including plain context errors that are never wrapped in
// sellerFetchError.
func classifySellerFetchError(err error) sellerFetchFailureKind {
	if err == nil {
		return failureNone
	}
	var sfe *sellerFetchError
	if errors.As(err, &sfe) {
		return sfe.kind
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return failureTimeout
	}
	if errors.Is(err, context.Canceled) {
		return failureCanceled
	}
	return failureUnknown
}

func classifyHTTPStatus(status int) sellerFetchFailureKind {
	switch {
	case status == 0:
		return failureNetwork
	case status == 401 || status == 403:
		return failureAuth
	case status == 429:
		return failureRateLimited
	case status >= 500:
		return failureServerError
	default:
		return failureUnknown
	}
}

// sellerNegativeCacheEntry remembers a recent, definitive fetch failure for a
// seller so a burst of newly detected items from the same seller (arriving a
// few seconds apart, after the request that discovered the failure already
// completed and its single-flight closed) does not each pay for a fresh
// remote round trip against a seller that just failed for a non-transient
// reason. It deliberately never stores a SellerInfo value: callers still get
// the same sentinel-failure shape as a fresh miss, so a negative-cache hit
// can never be mistaken for a real "no rating" result downstream.
type sellerNegativeCacheEntry struct {
	err       error
	kind      sellerFetchFailureKind
	fetchedAt time.Time
	counter   uint64
}

type sellerNegativeCacheStore struct {
	mu      sync.Mutex
	entries map[string]sellerNegativeCacheEntry
	counter uint64
	hits    atomic.Uint64
}

// sellerNegativeCache is process-global (like sellerCache) rather than
// per-SellerEnricher: enrichers are keyed by domain+proxySource
// (GetOrCreateEnricher), so two monitors on different proxy sources targeting
// the same domain would otherwise each run their own failed fetch for the
// same seller. A shared negative cache coalesces those the same way the
// shared positive cache already does.
var sellerNegativeCache = &sellerNegativeCacheStore{
	entries: make(map[string]sellerNegativeCacheEntry, 1024),
}

func (c *sellerNegativeCacheStore) Get(domain string, userID int64, ttl time.Duration) (sellerNegativeCacheEntry, bool) {
	if ttl <= 0 {
		return sellerNegativeCacheEntry{}, false
	}
	key := sellerFailureKey(domain, userID)
	c.mu.Lock()
	entry, ok := c.entries[key]
	if ok && time.Since(entry.fetchedAt) > ttl {
		delete(c.entries, key)
		ok = false
	}
	c.mu.Unlock()
	if ok {
		c.hits.Add(1)
	}
	return entry, ok
}

func (c *sellerNegativeCacheStore) Set(domain string, userID int64, err error, kind sellerFetchFailureKind) {
	key := sellerFailureKey(domain, userID)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counter++
	n := c.counter
	if len(c.entries) > 20000 {
		minCounter := n
		for _, e := range c.entries {
			if e.counter < minCounter {
				minCounter = e.counter
			}
		}
		mid := minCounter + (n-minCounter)/2
		for k, e := range c.entries {
			if e.counter < mid {
				delete(c.entries, k)
			}
		}
	}
	c.entries[key] = sellerNegativeCacheEntry{err: err, kind: kind, fetchedAt: time.Now(), counter: n}
}

func (c *sellerNegativeCacheStore) HitCount() uint64 { return c.hits.Load() }

// negativeCacheMaxTTL keeps the negative cache strictly below
// scheduleStrictSellerRetry's first retry delay (5s, alert_pipeline.go), so a
// scheduled strict retry can never observe a stale cached failure instead of
// making a fresh attempt. This is enforced here rather than left as
// configuration guidance, because a misconfigured SELLER_NEGATIVE_CACHE_TTL_MS
// would otherwise silently cause strict-filter alerts to run out their
// deadline against a seller that had already recovered.
const negativeCacheMaxTTL = 4 * time.Second

func negativeCacheTTLFromEnv() time.Duration {
	ttl := time.Duration(getEnvInt("SELLER_NEGATIVE_CACHE_TTL_MS", 3000)) * time.Millisecond
	if ttl < 0 {
		ttl = 0
	}
	if ttl > negativeCacheMaxTTL {
		ttl = negativeCacheMaxTTL
	}
	return ttl
}

func normalizeSellerRating(feedbackCount int, feedbackReputation float64) (string, float64, int, bool) {
	if feedbackCount > 0 &&
		!math.IsNaN(feedbackReputation) &&
		!math.IsInf(feedbackReputation, 0) &&
		feedbackReputation >= 0 &&
		feedbackReputation <= 1 {
		rating := math.Round(feedbackReputation*50.0) / 10.0
		return fmt.Sprintf("⭐ %.1f (%d)", rating, feedbackCount), rating, feedbackCount, true
	}
	if feedbackCount == 0 && feedbackReputation == 0 {
		return "No rating", 0, 0, true
	}
	return "", 0, 0, false
}

type SellerEnricher struct {
	pool            *ClientPool
	pm              *proxy.Manager
	db              *database.Store
	domain          string
	trafficRecorder func(txBytes int64, rxBytes int64)
	cacheConfigMu   sync.RWMutex
	cacheTTL        time.Duration
	staleTTL        time.Duration
	hedgeDelay      time.Duration
	hedgeBudget     *hedgeBudget
	cacheWrites     chan struct{}
	prewarmMu       sync.Mutex
	prewarming      bool
	prewarmedAt     time.Time
	negativeTTL     time.Duration
	remoteFetch     func(context.Context, int64) (SellerInfo, error)
}

func (s *SellerEnricher) configureCacheTTLs(policy workerPolicy) {
	freshTTL := time.Duration(policy.SellerFreshTTLMinutes) * time.Minute
	staleTTL := time.Duration(policy.SellerStaleTTLMinutes) * time.Minute
	if freshTTL <= 0 {
		freshTTL = 30 * time.Minute
	}
	if staleTTL < freshTTL {
		staleTTL = freshTTL
	}
	s.cacheConfigMu.Lock()
	s.cacheTTL = freshTTL
	s.staleTTL = staleTTL
	s.cacheConfigMu.Unlock()
}

func (s *SellerEnricher) cacheTTLs() (time.Duration, time.Duration) {
	s.cacheConfigMu.RLock()
	freshTTL, staleTTL := s.cacheTTL, s.staleTTL
	s.cacheConfigMu.RUnlock()
	if freshTTL <= 0 {
		freshTTL = 30 * time.Minute
	}
	if staleTTL < freshTTL {
		staleTTL = freshTTL
	}
	return freshTTL, staleTTL
}

type sellerFetchFlight struct {
	done chan struct{}
	info SellerInfo
	err  error
}

func NewSellerEnricher(pm *proxy.Manager, db *database.Store, domain string, poolSize int, trafficRecorder func(txBytes int64, rxBytes int64)) *SellerEnricher {
	if poolSize < 1 {
		poolSize = 1
	}
	requestTimeout := sellerEnrichmentTimeout()
	cacheTTL := time.Duration(getEnvInt("SELLER_CACHE_TTL_MINUTES", 30)) * time.Minute
	if cacheTTL <= 0 {
		cacheTTL = 30 * time.Minute
	}
	staleTTL := time.Duration(getEnvInt("SELLER_STALE_TTL_MINUTES", 1440)) * time.Minute
	if staleTTL < cacheTTL {
		staleTTL = cacheTTL
	}
	hedgeDelay := time.Duration(getEnvInt("SELLER_HEDGE_DELAY_MS", 450)) * time.Millisecond
	if hedgeDelay < 0 {
		hedgeDelay = 450 * time.Millisecond
	}
	pool := NewClientPoolWithTimeout(pm, domain, poolSize, trafficRecorder, requestTimeout)
	pool.SetMaxInFlightPerClient(1)
	pool.PreferWarmClients()
	s := &SellerEnricher{
		pool: pool, pm: pm, db: db, domain: domain, trafficRecorder: trafficRecorder,
		cacheTTL:    cacheTTL,
		staleTTL:    staleTTL,
		hedgeDelay:  hedgeDelay,
		negativeTTL: negativeCacheTTLFromEnv(),
		cacheWrites: make(chan struct{}, sellerCacheWriteSlots),
	}
	return s
}

func sellerEnrichmentTimeout() time.Duration {
	timeout := time.Duration(getEnvInt("SELLER_ENRICHMENT_TIMEOUT_MS", 4500)) * time.Millisecond
	if timeout <= 0 {
		return 4500 * time.Millisecond
	}
	return timeout
}

type sellerCacheStatus uint8

const (
	sellerCacheMiss sellerCacheStatus = iota
	sellerCacheFresh
	sellerCacheStale
)

func LookupCachedSellerInfo(ctx context.Context, db *database.Store, domain string, userID int64, ttl time.Duration) (SellerInfo, bool) {
	info, status, _ := lookupCachedSellerInfo(ctx, db, domain, userID, ttl, ttl)
	return info, status != sellerCacheMiss
}

func lookupCachedSellerInfo(
	ctx context.Context,
	db *database.Store,
	domain string,
	userID int64,
	freshTTL time.Duration,
	staleTTL time.Duration,
) (SellerInfo, sellerCacheStatus, string) {
	if userID <= 0 {
		return SellerInfo{}, sellerCacheMiss, ""
	}
	if staleTTL < freshTTL {
		staleTTL = freshTTL
	}
	classify := func(fetchedAt time.Time) sellerCacheStatus {
		if fetchedAt.IsZero() || time.Since(fetchedAt) <= freshTTL {
			return sellerCacheFresh
		}
		return sellerCacheStale
	}
	if info, fetchedAt, ok := sellerCache.GetWithFetchedAt(domain, userID, staleTTL); ok {
		return info, classify(fetchedAt), "memory"
	}
	cacheCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	cached, ok := db.GetSellerInfoCache(cacheCtx, domain, userID)
	cancel()
	if ok && (cached.FetchedAt.IsZero() || time.Since(cached.FetchedAt) <= staleTTL) {
		info := sellerInfoFromCache(cached)
		sellerCache.Set(domain, userID, info, cached.FetchedAt)
		return info, classify(cached.FetchedAt), "redis"
	}
	dbCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	persisted, ok := db.GetSellerProfile(dbCtx, domain, userID)
	cancel()
	if ok && time.Since(persisted.FetchedAt) <= staleTTL {
		info := sellerInfoFromCache(persisted)
		sellerCache.Set(domain, userID, info, persisted.FetchedAt)
		return info, classify(persisted.FetchedAt), "postgres"
	}
	return SellerInfo{}, sellerCacheMiss, ""
}

func (s *SellerEnricher) FetchSellerInfo(ctx context.Context, userID int64) (SellerInfo, error) {
	return s.fetchSellerInfo(ctx, userID, true)
}

func (s *SellerEnricher) RefreshSellerInfo(ctx context.Context, userID int64, allowHedge bool) (SellerInfo, error) {
	return s.fetchSellerInfo(ctx, userID, allowHedge)
}

func (s *SellerEnricher) fetchSellerInfo(ctx context.Context, userID int64, allowHedge bool) (SellerInfo, error) {
	if userID <= 0 {
		return SellerInfo{}, errors.New("invalid seller id")
	}
	// A recent, definitive failure short-circuits without a network call. This
	// only ever returns the same sentinel-failure shape a fresh attempt would
	// have produced, never a fabricated SellerInfo, and the TTL default (3s)
	// stays well under the 5s minimum strict-retry delay so a scheduled retry
	// always finds this expired and performs a genuine fresh fetch.
	if entry, ok := sellerNegativeCache.Get(s.domain, userID, s.negativeTTL); ok {
		return SellerInfo{Region: "NaN"}, entry.err
	}

	s.Prewarm()
	var info SellerInfo
	var err error
	if s.remoteFetch != nil {
		info, err = s.remoteFetch(ctx, userID)
	} else if allowHedge {
		info, err = s.fetchHedged(ctx, userID)
	} else {
		info, err = s.fetchSingle(ctx, userID)
	}
	if info.Region != "" && info.Region != "NaN" {
		fetchedAt := time.Now()
		sellerCache.Set(s.domain, userID, info, fetchedAt)
		s.persistSellerInfo(userID, info, fetchedAt)
	} else if err != nil {
		// Timeouts and cancellations reflect the caller's own remaining budget
		// (e.g. a strict retry racing the alert deadline), not a durable fact
		// about the seller, so they are excluded to avoid poisoning a later
		// caller that still has plenty of time left.
		if kind := classifySellerFetchError(err); kind != failureTimeout && kind != failureCanceled {
			sellerNegativeCache.Set(s.domain, userID, err, kind)
		}
	}

	return info, err
}

// persistSellerInfo writes the shared cache without holding up the alert that
// needs the result. When every write slot is busy it falls back to writing
// inline, which bounds both the goroutines and the database load.
func (s *SellerEnricher) persistSellerInfo(userID int64, info SellerInfo, fetchedAt time.Time) {
	if s.db == nil {
		return
	}
	write := func() {
		cacheCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_, cacheTTL := s.cacheTTLs()
		if err := s.db.SetSellerInfoCache(cacheCtx, s.domain, userID, sellerInfoToCache(info, fetchedAt), cacheTTL); err != nil {
			log.Printf("[seller-enrich] user=%d full cache write failed: %v", userID, err)
		}
	}
	select {
	case s.cacheWrites <- struct{}{}:
		go func() {
			defer func() { <-s.cacheWrites }()
			write()
		}()
	default:
		write()
	}
}

func (s *SellerEnricher) fetchSingle(ctx context.Context, userID int64) (SellerInfo, error) {
	results := make(chan sellerFetchResult, 1)
	if _, ok := s.startSellerFetch(ctx, userID, nil, results, true); !ok {
		if err := ctx.Err(); err != nil {
			return SellerInfo{Region: "NaN"}, err
		}
		return SellerInfo{Region: "NaN"}, &sellerFetchError{kind: failureNoClient, err: errors.New("no healthy seller client available")}
	}
	select {
	case result := <-results:
		if result.info.Region != "" {
			return result.info, nil
		}
		return SellerInfo{Region: "NaN"}, result.err
	case <-ctx.Done():
		return SellerInfo{Region: "NaN"}, ctx.Err()
	}
}

func sellerInfoFromCache(info cache.SellerInfo) SellerInfo {
	return SellerInfo{Region: info.Region, Rating: info.Rating, RatingStars: info.RatingStars, RatingCount: info.RatingCount, RatingAvailable: info.RatingAvailable}
}

func sellerInfoToCache(info SellerInfo, fetchedAt time.Time) cache.SellerInfo {
	return cache.SellerInfo{Region: info.Region, Rating: info.Rating, RatingStars: info.RatingStars, RatingCount: info.RatingCount, RatingAvailable: info.RatingAvailable, FetchedAt: fetchedAt}
}

type sellerFetchResult struct {
	info   SellerInfo
	status int
	err    error
}

func (s *SellerEnricher) acquireSellerClient(ctx context.Context, excluded map[*Client]bool, wait bool) *Client {
	for {
		if client := s.pool.AcquireExcluding(excluded); client != nil {
			return client
		}
		if !wait {
			return nil
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func (s *SellerEnricher) startSellerFetch(ctx context.Context, userID int64, excluded map[*Client]bool, results chan<- sellerFetchResult, waitForLease bool) (*Client, bool) {
	client := s.acquireSellerClient(ctx, excluded, waitForLease)
	if client == nil {
		return nil, false
	}
	go func() {
		// Warm separately so the pool scores the exit by its request latency,
		// not by the one-time session setup.
		started := time.Now()
		if err := client.EnsureWarmContext(ctx, s.domain); err != nil {
			logSellerEnrichmentFailure("warmup", userID, "domain=%s via=%s error=%v", s.domain, client.ProxyLabel(), err)
			s.pool.Report(client, 0, time.Since(started), err)
			results <- sellerFetchResult{err: &sellerFetchError{kind: classifyHTTPStatus(0), err: err}}
			return
		}
		started = time.Now()
		info, status, err := s.fetchFromAPI(ctx, client, userID)
		s.pool.Report(client, status, time.Since(started), err)
		results <- sellerFetchResult{info: info, status: status, err: err}
	}()
	return client, true
}

func (s *SellerEnricher) fetchHedged(ctx context.Context, userID int64) (SellerInfo, error) {
	results := make(chan sellerFetchResult, 2)
	primary, ok := s.startSellerFetch(ctx, userID, nil, results, true)
	if !ok {
		if err := ctx.Err(); err != nil {
			return SellerInfo{Region: "NaN"}, err
		}
		return SellerInfo{Region: "NaN"}, &sellerFetchError{kind: failureNoClient, err: errors.New("no healthy seller client available")}
	}
	s.hedgeBudget.deposit()
	timer := time.NewTimer(s.hedgeDelay)
	defer timer.Stop()
	requests := 1
	completed := 0
	hedged := false
	var lastErr error
	hedge := func() {
		hedged = true
		if !s.hedgeBudget.take() {
			return
		}
		if _, started := s.startSellerFetch(ctx, userID, map[*Client]bool{primary: true}, results, false); started {
			requests++
		}
	}
	for completed < requests || (!hedged && requests == 1) {
		select {
		case result := <-results:
			completed++
			if result.info.Region != "" {
				return result.info, nil
			}
			lastErr = result.err
			if classifySellerFetchError(result.err) == failureNoRegion {
				// Vinted answered; another exit would return the same profile.
				return SellerInfo{Region: "NaN"}, result.err
			}
			if !hedged {
				hedge()
			}
		case <-timer.C:
			if !hedged {
				hedge()
			}
		case <-ctx.Done():
			return SellerInfo{Region: "NaN"}, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = &sellerFetchError{kind: failureUnknown, err: errors.New("seller info unavailable")}
	}
	return SellerInfo{Region: "NaN"}, lastErr
}

func (s *SellerEnricher) fetchFromAPI(ctx context.Context, client *Client, userID int64) (SellerInfo, int, error) {
	if client == nil || userID <= 0 {
		return SellerInfo{}, 0, &sellerFetchError{kind: failureUnknown, err: errors.New("invalid seller request")}
	}

	apiURL := fmt.Sprintf("https://%s/api/v2/users/%d", s.domain, userID)
	body, status, fetchErr := s.fetchAPIBody(ctx, client, apiURL, userID)
	if status == 200 && len(body) > 0 {
		var resp model.VintedUserDetailResponse
		if err := json.Unmarshal(body, &resp); err == nil && resp.User.ID > 0 {
			info := SellerInfo{}
			if code, ok := isoCountryMap[resp.User.CountryCode]; ok {
				info.Region = code
			} else if resp.User.CountryTitle != "" {
				if code, ok := countryMap[strings.ToUpper(resp.User.CountryTitle)]; ok {
					info.Region = code
				}
			}

			info.Rating, info.RatingStars, info.RatingCount, info.RatingAvailable =
				normalizeSellerRating(resp.User.FeedbackCount, resp.User.FeedbackReputation)

			if info.Region != "" {
				logSellerEnrichmentSuccess("seller-api", userID, info)
				return info, 200, nil
			}

			logSellerEnrichmentFailure(
				"seller-api",
				userID,
				"response had no usable region (country_code=%q country_title=%q feedback_count=%d)",
				resp.User.CountryCode,
				resp.User.CountryTitle,
				resp.User.FeedbackCount,
			)
			return SellerInfo{}, status, &sellerFetchError{kind: failureNoRegion, status: status, err: errors.New("seller api response had no usable region")}
		} else if err != nil {
			logSellerEnrichmentFailure("seller-api", userID, "json decode error: %v", err)
			return SellerInfo{}, status, &sellerFetchError{kind: failureDecodeError, status: status, err: fmt.Errorf("seller api decode error: %w", err)}
		}
		logSellerEnrichmentFailure("seller-api", userID, "response did not contain a valid user")
		return SellerInfo{}, status, &sellerFetchError{kind: failureDecodeError, status: status, err: errors.New("seller api response missing user")}
	}
	if status == 200 {
		logSellerEnrichmentFailure("seller-api", userID, "empty response body")
		return SellerInfo{}, status, &sellerFetchError{kind: failureEmptyResponse, status: status, err: errors.New("seller api empty response")}
	}

	logSellerEnrichmentFailure("seller-api", userID, "http status=%d", status)
	if fetchErr == nil {
		fetchErr = fmt.Errorf("seller api status %d", status)
	}
	return SellerInfo{}, status, &sellerFetchError{kind: classifyHTTPStatus(status), status: status, err: fetchErr}
}

func (s *SellerEnricher) fetchAPIBody(ctx context.Context, client *Client, targetURL string, userID int64) ([]byte, int, error) {
	currentURL := targetURL
	domain := s.domain
	if parsed, err := url.Parse(targetURL); err == nil && parsed.Host != "" {
		domain = parsed.Host
	}

	if err := client.EnsureWarmContext(ctx, domain); err != nil {
		logSellerEnrichmentFailure("warmup", userID, "domain=%s via=%s error=%v", domain, client.ProxyLabel(), err)
		return nil, 0, err
	}

	for redirects := 0; redirects < 3; redirects++ {
		req, err := http.NewRequestWithContext(ctx, "GET", currentURL, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header = newAPIHeaders(domain)

		resp, err := client.do(req)
		if err != nil {
			client.FlushTrackedTraffic()
			return nil, 0, err
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			location := resp.Header.Get("Location")
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			client.FlushTrackedTraffic()
			if location == "" {
				return nil, resp.StatusCode, errors.New("redirect without location")
			}
			if strings.HasPrefix(location, "/") {
				location = "https://" + domain + location
			}
			currentURL = location
			continue
		}

		if resp.StatusCode != 200 {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			client.FlushTrackedTraffic()
			return nil, resp.StatusCode, fmt.Errorf("seller api status %d", resp.StatusCode)
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		resp.Body.Close()
		client.FlushTrackedTraffic()
		return body, 200, nil
	}

	return nil, 0, errors.New("too many seller api redirects")
}
