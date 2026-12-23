package scraper

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vintrack-worker/internal/database"
	"vintrack-worker/internal/model"
	"vintrack-worker/internal/proxy"
)

const (
	maxAPIResponseBytes             = 2 * 1024 * 1024 // 2 MB
	defaultQueryDelayMS             = 1500
	minQueryDelayMS                 = 500
	maxQueryDelayMS                 = 3600000
	defaultFreeProxyClientPoolSize  = 50
	maximumFreeProxyClientPoolSize  = 100
	freeProxyMaxInFlightPerClient   = 2
	defaultFreeProxyHedgeDelayMilli = 900
	freeProxyRuntimeSuccessInterval = model.FreeProxyRuntimeSuccessInterval
	// Small relative to the 500ms interval floor.
	monitorCycleJitterMS = 50
)

type Engine struct {
	db                     *database.Store
	serverProxy            *proxy.Manager
	freeProxy              *proxy.RegionPools
	fetcher                CatalogFetcher
	workerPolicy           atomic.Value
	poolSize               int
	freePoolSize           int
	pools                  map[string]*ClientPool
	poolsMu                sync.RWMutex
	enrichers              map[string]*SellerEnricher
	enrichersMu            sync.RWMutex
	sellerFlightsMu        sync.Mutex
	sellerFlights          map[string]*sellerFetchFlight
	sellerRefreshes        sync.Map
	market                 *marketData
	notificationPolicies   map[int]notificationPolicy
	notificationPoliciesMu sync.RWMutex
	freeProxySuccessSeen   map[string]time.Time
	freeProxySuccessSeenMu sync.Mutex
	freePacingPolicy       freeProxyPacingPolicy
	freePacersMu           sync.Mutex
	freePacers             map[string]*freeProxyRegionPacer
	freeProxyAdmission     sharedProxyAdmission
	jobsCtx                context.Context
	jobsCancel             context.CancelFunc
	alertJobs              chan alertJob
	enrichmentScheduler    *SellerEnrichmentScheduler
	enrichmentFastJobs     chan enrichmentJob
	enrichmentCacheJobs    chan enrichmentJob
	alertDeliveryWake      chan struct{}
	claimedAlertDeliveries chan model.AlertDelivery
	alertDeliveryInFlight  atomic.Int64
	alertDeliveryMaxFlight int
	priceWatchJobs         chan model.PriceWatchTarget
	priceWatchInFlight     atomic.Int64
	priceWatchWorkers      int
	priceWatchEnabled      atomic.Bool
	priceWatchSharedMaxRPM atomic.Int64
	priceWatchPersonalRPM  atomic.Int64
	priceWatchRateMu       sync.Mutex
	priceWatchRateWindows  map[string]*priceWatchRateWindow
	enrichmentMetrics      *sellerEnrichmentMetrics
	catalogLatency         *catalogLatencyMetrics
	jobsWG                 sync.WaitGroup
	closeOnce              sync.Once
}

type notificationPolicy struct {
	enabled       bool
	telegramStyle model.NotificationMessageStyle
	discordStyle  model.NotificationMessageStyle
}

func NewEngine(db *database.Store, pm *proxy.Manager, freePM *proxy.RegionPools) *Engine {
	fetcher := NewCatalogFetcherFromEnv()
	policy := loadWorkerPolicy(db)
	enrich := policy.EnrichSellerInfo
	if !fetcher.RequiresNetwork() {
		enrich = false
	}
	poolSize := getEnvInt("CLIENT_POOL_SIZE", 5)
	freePoolSize := configuredFreeProxyClientPoolSize()
	discoveryMode := policy.DiscoveryMode
	if !fetcher.RequiresNetwork() {
		discoveryMode = "off"
	}
	jobsCtx, jobsCancel := context.WithCancel(context.Background())
	enrichmentWorkers := getEnvInt("ENRICHMENT_WORKERS", 48)
	if enrichmentWorkers < 1 {
		enrichmentWorkers = 1
	}
	priceWatchWorkers := getEnvInt("PRICE_WATCH_WORKERS", 4)
	if priceWatchWorkers < 1 {
		priceWatchWorkers = 1
	}
	if priceWatchWorkers > 16 {
		priceWatchWorkers = 16
	}
	log.Printf("Catalog fetch mode: %s, seller enrichment (region/rating): %v, client pool size: %d, free proxy pool size: %d, TLS profile: %s, discovery: %s", fetcher.Name(), enrich, poolSize, freePoolSize, configuredClientFingerprint().name, discoveryMode)
	engine := &Engine{
		db:                     db,
		serverProxy:            pm,
		freeProxy:              freePM,
		fetcher:                fetcher,
		poolSize:               poolSize,
		freePoolSize:           freePoolSize,
		pools:                  make(map[string]*ClientPool),
		enrichers:              make(map[string]*SellerEnricher),
		sellerFlights:          make(map[string]*sellerFetchFlight),
		market:                 newMarketData(),
		notificationPolicies:   make(map[int]notificationPolicy),
		freeProxySuccessSeen:   make(map[string]time.Time),
		freePacingPolicy:       loadFreeProxyPacingPolicy(db),
		freePacers:             make(map[string]*freeProxyRegionPacer),
		jobsCtx:                jobsCtx,
		jobsCancel:             jobsCancel,
		alertJobs:              make(chan alertJob, 4096),
		enrichmentScheduler:    NewSellerEnrichmentScheduler(4096, enrichmentWorkers),
		enrichmentFastJobs:     make(chan enrichmentJob, 4096),
		enrichmentCacheJobs:    make(chan enrichmentJob, 4096),
		alertDeliveryWake:      make(chan struct{}, 64),
		claimedAlertDeliveries: make(chan model.AlertDelivery, alertDeliveryWorkerCount()),
		priceWatchJobs:         make(chan model.PriceWatchTarget, priceWatchWorkers),
		priceWatchWorkers:      priceWatchWorkers,
		priceWatchRateWindows:  make(map[string]*priceWatchRateWindow),
		// attempt_count and the delivery lease both start when a row is claimed,
		// so claiming far more than the workers can start means the surplus ages
		// out of its lease while queued, gets recovered, and is delivered twice.
		alertDeliveryMaxFlight: alertDeliveryWorkerCount() + alertDeliveryWorkerCount()/2,
		enrichmentMetrics:      &sellerEnrichmentMetrics{},
		catalogLatency:         newCatalogLatencyMetrics(),
	}
	engine.applyWorkerPolicy(policy)
	engine.priceWatchEnabled.Store(true)
	engine.priceWatchSharedMaxRPM.Store(30)
	engine.priceWatchPersonalRPM.Store(2)
	engine.startPipelines()
	engine.jobsWG.Add(2)
	go engine.catalogLatencyHeartbeat()
	go engine.marketPersistenceWorker()
	return engine
}

func (e *Engine) freeProxyPacer(region string, limited bool) *freeProxyRegionPacer {
	region = strings.ToLower(strings.TrimSpace(region))
	e.freePacersMu.Lock()
	defer e.freePacersMu.Unlock()
	policy := e.freePacingPolicy.forPool(region, limited)
	if !policy.applies(region) {
		delete(e.freePacers, region)
		return nil
	}
	if pacer := e.freePacers[region]; pacer != nil {
		pacer.applyPolicy(policy)
		return pacer
	}
	pacer := newFreeProxyRegionPacer(region, policy)
	e.freePacers[region] = pacer
	return pacer
}

func (e *Engine) SyncNotificationPolicies(monitors []model.Monitor) {
	policies := make(map[int]notificationPolicy, len(monitors))
	for _, monitor := range monitors {
		policies[monitor.ID] = notificationPolicy{
			enabled:       monitor.NotificationsEnabled,
			telegramStyle: model.NormalizeNotificationMessageStyle(monitor.TelegramMessageStyle),
			discordStyle:  model.NormalizeNotificationMessageStyle(monitor.DiscordMessageStyle),
		}
	}

	e.notificationPoliciesMu.Lock()
	e.notificationPolicies = policies
	e.notificationPoliciesMu.Unlock()
}

func (e *Engine) monitorNotificationsEnabled(monitor model.Monitor) bool {
	e.notificationPoliciesMu.RLock()
	policy, ok := e.notificationPolicies[monitor.ID]
	e.notificationPoliciesMu.RUnlock()
	if ok {
		return policy.enabled
	}
	return monitor.NotificationsEnabled
}

func (e *Engine) monitorNotificationMessageStyles(monitor model.Monitor) (model.NotificationMessageStyle, model.NotificationMessageStyle) {
	e.notificationPoliciesMu.RLock()
	policy, ok := e.notificationPolicies[monitor.ID]
	e.notificationPoliciesMu.RUnlock()
	if ok {
		return policy.telegramStyle, policy.discordStyle
	}
	return model.NormalizeNotificationMessageStyle(monitor.TelegramMessageStyle), model.NormalizeNotificationMessageStyle(monitor.DiscordMessageStyle)
}

func (e *Engine) ServerProxyVersion() uint64 {
	return e.serverProxy.Version()
}

func (e *Engine) FreeProxyVersion() uint64 {
	return e.freeProxy.Version("de")
}

func (e *Engine) FreeProxyRegionVersion(region string) uint64 {
	return e.freeProxy.Version(region)
}

func (e *Engine) GetOrCreateEnricher(pm *proxy.Manager, domain string, proxyKey string, trafficRecorder func(txBytes int64, rxBytes int64), proxyLabel string) *SellerEnricher {
	key := fmt.Sprintf("%s:%s", domain, proxyKey)

	e.enrichersMu.RLock()
	s, ok := e.enrichers[key]
	e.enrichersMu.RUnlock()

	if ok {
		if strings.HasPrefix(proxyLabel, "free") {
			s.pool.Reconcile(configuredSellerPoolSize(proxyLabel))
		}
		configureSellerClientPool(s.pool, proxyLabel)
		s.configureCacheTTLs(e.workerPolicySnapshot())
		return s
	}

	e.enrichersMu.Lock()
	defer e.enrichersMu.Unlock()

	if s, ok = e.enrichers[key]; ok {
		if strings.HasPrefix(proxyLabel, "free") {
			s.pool.Reconcile(configuredSellerPoolSize(proxyLabel))
		}
		configureSellerClientPool(s.pool, proxyLabel)
		s.configureCacheTTLs(e.workerPolicySnapshot())
		return s
	}

	log.Printf("Creating new seller enricher for %s (source: %s)", domain, proxyLabel)
	sellerPoolSize := configuredSellerPoolSize(proxyLabel)
	s = NewSellerEnricher(pm, e.db, domain, sellerPoolSize, trafficRecorder)
	if strings.HasPrefix(proxyLabel, "free") {
		// Fail closed: a free enricher created while the regional manager is
		// empty must not keep a direct client.
		s.pool.RequireProxy()
		s.pool.sharedAdmission = &e.freeProxyAdmission
		s.hedgeDelay = max(s.hedgeDelay, freeSellerHedgeDelay)
		s.hedgeBudget = newHedgeBudget(freeSellerHedgeRatio, freeSellerHedgeBurst)
	}
	configureSellerClientPool(s.pool, proxyLabel)
	s.configureCacheTTLs(e.workerPolicySnapshot())
	e.enrichers[key] = s
	return s
}

func configuredSellerPoolSize(proxyLabel string) int {
	size := getEnvInt("SELLER_CLIENT_POOL_SIZE", 16)
	if strings.HasPrefix(proxyLabel, "free") {
		size = getEnvInt("FREE_SELLER_CLIENT_POOL_SIZE", 50)
	}
	if size < 1 {
		return 1
	}
	if size > 100 {
		return 100
	}
	return size
}

func configureSellerClientPool(pool *ClientPool, proxyLabel string) {
	if pool == nil || !strings.HasPrefix(proxyLabel, "free") {
		return
	}
	// Use the full mature regional cohort, but keep each public exit below the
	// same conservative request rate used by the catalog pacer. Isolated 429s
	// and transport blips get a short cooldown before a session is discarded,
	// avoiding a replacement/warmup storm.
	pool.SetMaxRequestsPerSecond(getEnvFloat("FREE_SELLER_MAX_REQUESTS_PER_PROXY_SECOND", 0.5))
	pool.SetQuarantineFailureThreshold(3)
}

func (e *Engine) GetOrCreatePool(pm *proxy.Manager, domain string, proxyKey string, trafficRecorder func(txBytes int64, rxBytes int64), proxyLabel string) *ClientPool {
	poolSize := e.poolSize
	if proxyLabel == "free" {
		poolSize = e.freePoolSize
	}
	return e.GetOrCreatePoolSized(pm, domain, proxyKey, trafficRecorder, proxyLabel, poolSize)
}

func (e *Engine) GetOrCreatePoolSized(pm *proxy.Manager, domain string, proxyKey string, trafficRecorder func(txBytes int64, rxBytes int64), proxyLabel string, poolSize int) *ClientPool {
	return e.GetOrCreatePoolSizedWithTimeout(pm, domain, proxyKey, trafficRecorder, proxyLabel, poolSize, 3*time.Second)
}

func (e *Engine) GetOrCreatePoolSizedWithTimeout(pm *proxy.Manager, domain string, proxyKey string, trafficRecorder func(txBytes int64, rxBytes int64), proxyLabel string, poolSize int, requestTimeout time.Duration) *ClientPool {
	key := fmt.Sprintf("%s:%s", domain, proxyKey)

	e.poolsMu.RLock()
	pool, ok := e.pools[key]
	e.poolsMu.RUnlock()

	if ok {
		if strings.HasPrefix(proxyLabel, "free") {
			pool.Reconcile(poolSize)
		} else {
			pool.EnsureSize(poolSize)
		}
		return pool
	}

	e.poolsMu.Lock()
	defer e.poolsMu.Unlock()

	// Double check
	if pool, ok = e.pools[key]; ok {
		if strings.HasPrefix(proxyLabel, "free") {
			pool.Reconcile(poolSize)
		} else {
			pool.EnsureSize(poolSize)
		}
		return pool
	}

	log.Printf("Creating new client pool for %s (source: %s)", domain, proxyLabel)
	pool = NewClientPoolWithTimeout(pm, domain, poolSize, trafficRecorder, requestTimeout)
	if strings.HasPrefix(proxyLabel, "free") {
		// Fail closed: a free pool created while the regional manager is
		// empty must not keep a direct client.
		pool.RequireProxy()
		pool.sharedAdmission = &e.freeProxyAdmission
		pool.SetMaxInFlightPerClient(freeProxyMaxInFlightPerClient)
		pool.SetQuarantineFailureThreshold(3)
	}
	e.pools[key] = pool
	return pool
}

func (e *Engine) existingPool(domain string, proxyKey string) *ClientPool {
	key := fmt.Sprintf("%s:%s", domain, proxyKey)
	e.poolsMu.RLock()
	pool := e.pools[key]
	e.poolsMu.RUnlock()
	return pool
}

func configuredFreeProxyClientPoolSize() int {
	size := getEnvInt("FREE_PROXY_CLIENT_POOL_SIZE", defaultFreeProxyClientPoolSize)
	if size < 1 {
		return defaultFreeProxyClientPoolSize
	}
	if size > maximumFreeProxyClientPoolSize {
		return maximumFreeProxyClientPoolSize
	}
	return size
}

func catalogHedgeDelayForProxySource(proxySource string) time.Duration {
	key := "CATALOG_HEDGE_DELAY_MS"
	fallback := getEnvInt(key, 250)
	if proxySource == "free" {
		key = "FREE_PROXY_CATALOG_HEDGE_DELAY_MS"
		fallback = defaultFreeProxyHedgeDelayMilli
	}
	delay := getEnvInt(key, fallback)
	if delay < 0 {
		delay = 0
	}
	return time.Duration(delay) * time.Millisecond
}

func (e *Engine) getProxyManager(m model.Monitor) *proxy.Manager {
	if m.Proxies.Valid && m.Proxies.String != "" {
		return proxy.FromString(m.Proxies.String)
	}
	if m.ProxySource == "free" {
		return e.freeProxy.Manager(m.Region)
	}
	return e.serverProxy
}

func (e *Engine) proxyContext(m model.Monitor) (*proxy.Manager, string, string, func(txBytes int64, rxBytes int64)) {
	pm := e.getProxyManager(m)
	proxySource := "server"
	proxyKey := fmt.Sprintf("server:%d", e.ServerProxyVersion())
	var trafficRecorder func(txBytes int64, rxBytes int64)

	if m.ProxyGroupName.Valid && m.ProxyGroupName.String != "" {
		proxySource = fmt.Sprintf("group:%s", m.ProxyGroupName.String)
	}
	if m.ProxyGroupID != nil {
		groupID := *m.ProxyGroupID
		proxyKey = fmt.Sprintf("group:%d:%s", groupID, shortProxyHash(m.Proxies.String))
		trafficRecorder = func(txBytes int64, rxBytes int64) {
			e.db.RecordProxyGroupBandwidth(groupID, txBytes, rxBytes)
		}
	} else if m.ProxySource == "free" {
		proxySource = "free"
		proxyKey = fmt.Sprintf("free:%s", m.Region)
	}

	return pm, proxySource, proxyKey, trafficRecorder
}

func shortProxyHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%x", sum[:6])
}

// noProxyHealthRefreshInterval keeps the "no valid proxies" health entry
// alive (its Redis key expires after 10 minutes) while a task waits.
const noProxyHealthRefreshInterval = 5 * time.Minute

// waitWhileProxyUnavailable blocks until ctx is cancelled, calling refresh on
// every interval. It makes no request and records no run or event.
func waitWhileProxyUnavailable(ctx context.Context, interval time.Duration, refresh func()) {
	if ctx.Err() != nil {
		return
	}
	if interval <= 0 {
		interval = noProxyHealthRefreshInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if refresh != nil {
				refresh()
			}
		}
	}
}

func (e *Engine) MonitorTask(ctx context.Context, m model.Monitor) {
	pm, proxySource, proxyKey, trafficRecorder := e.proxyContext(m)
	domain := model.RegionDomain(m.Region)
	var pool *ClientPool
	initialProxyWait := false
	if proxySource == "free" {
		pool = e.existingPool(domain, proxyKey)
		if pool != nil {
			pool.Reconcile(e.freePoolSize)
		}
	}

	if e.fetcher.RequiresNetwork() && pm.Count() == 0 && (pool == nil || pool.Size() == 0) {
		log.Printf("[%d] no safe proxies available (source: %s)", m.ID, proxySource)
		now := time.Now().UTC()
		if proxySource == "free" {
			e.db.UpdateMonitorHealth(model.MonitorHealth{
				MonitorID:           m.ID,
				ConsecutiveErrs:     0,
				LastError:           "free proxy pool is waiting for safe capacity",
				LastErrorCode:       proxyErrorPoolWaiting,
				ProxyState:          "waiting_for_proxy",
				RuntimeState:        "waiting_for_pool",
				StateSince:          now.Format(time.RFC3339),
				EffectiveIntervalMS: int(monitorQueryInterval(m, now).Milliseconds()),
				UpdatedAt:           now.Format(time.RFC3339),
			})
		} else {
			e.db.UpdateMonitorHealth(model.MonitorHealth{
				MonitorID:       m.ID,
				ConsecutiveErrs: -1,
				LastError:       "no valid proxies available",
				LastErrorCode:   proxyErrorNoValidProxies,
				ProxyState:      "unavailable",
				RuntimeState:    "degraded",
				StateSince:      now.Format(time.RFC3339),
				UpdatedAt:       now.Format(time.RFC3339),
			})
			e.db.RecordMonitorRun(model.MonitorRun{
				MonitorID:    m.ID,
				Status:       "failed",
				ErrorMessage: "no valid proxies available",
				ProxySource:  proxySource,
				Region:       m.Region,
			})
			e.db.RecordMonitorEvent(model.MonitorEvent{
				MonitorID: m.ID,
				EventType: "proxy_unavailable",
				Severity:  "error",
				Message:   "No valid proxies available for monitor",
			})
		}
		if proxySource == "free" {
			initialProxyWait = true
			if err := e.db.OpenOrUpdateProxyIncident(ctx, m.ID, domain, proxySource, time.Now().Add(15*time.Second)); err != nil {
				log.Printf("[%d] open initial proxy incident: %v", m.ID, err)
			}
			if !waitForProxyManagerObserved(ctx, pm, 15*time.Second, func() {
				updatedAt := time.Now().UTC()
				e.db.UpdateMonitorHealth(model.MonitorHealth{
					MonitorID:           m.ID,
					ConsecutiveErrs:     0,
					LastError:           "free proxy pool is waiting for safe capacity",
					LastErrorCode:       proxyErrorPoolWaiting,
					ProxyState:          "waiting_for_proxy",
					RuntimeState:        "waiting_for_pool",
					StateSince:          now.Format(time.RFC3339),
					EffectiveIntervalMS: int(monitorQueryInterval(m, updatedAt).Milliseconds()),
					UpdatedAt:           updatedAt.Format(time.RFC3339),
				})
				e.maybeNotifyFreeProxyOutage(ctx, m, domain)
			}) {
				return
			}
			proxyKey = fmt.Sprintf("free:%s", m.Region)
			log.Printf("[%d] free proxy pool recovered with %d proxies", m.ID, pm.Count())
		} else {
			e.enqueueStatusNotification(m, "monitor_auto_stopped", "Monitor auto-stopped", "No valid proxies are available for this monitor.", "no-proxies")
			// Returning here would let Manager.Sync restart the task on its
			// next tick and record another failed run and event every few
			// seconds. Wait instead: a proxy change alters the config
			// fingerprint, and pause/delete cancel the task, so Sync restarts
			// it when there is something new to try. Only the short-lived
			// health key is refreshed so the dashboard keeps the state.
			waitWhileProxyUnavailable(ctx, noProxyHealthRefreshInterval, func() {
				refreshedAt := time.Now().UTC()
				e.db.UpdateMonitorHealth(model.MonitorHealth{
					MonitorID:       m.ID,
					ConsecutiveErrs: -1,
					LastError:       "no valid proxies available",
					LastErrorCode:   proxyErrorNoValidProxies,
					ProxyState:      "unavailable",
					RuntimeState:    "degraded",
					StateSince:      now.Format(time.RFC3339),
					UpdatedAt:       refreshedAt.Format(time.RFC3339),
				})
			})
			return
		}
	}

	if e.fetcher.RequiresNetwork() {
		log.Printf("[%d] proxy source: %s (%d proxies)", m.ID, proxySource, pm.Count())
		if pool == nil {
			pool = e.GetOrCreatePool(pm, domain, proxyKey, trafficRecorder, proxySource)
		} else if pm.Count() > 0 {
			pool.Reconcile(e.freePoolSize)
		}
		log.Printf("[%d] using client pool: %d clients", m.ID, pool.Size())
	} else {
		proxySource = "mock"
		log.Printf("[%d] using mock catalog fetcher: %s", m.ID, e.fetcher.Name())
		m.AllowedCountries = nil
		if strings.TrimSpace(m.DiscordWebhook.String) == "" {
			m.DiscordWebhook.String = strings.TrimSpace(os.Getenv("VINTED_MOCK_DISCORD_WEBHOOK_URL"))
			m.DiscordWebhook.Valid = m.DiscordWebhook.String != ""
			m.WebhookActive = m.DiscordWebhook.Valid
		}
	}

	var enricher *SellerEnricher
	if e.fetcher.RequiresNetwork() && (e.workerPolicySnapshot().EnrichSellerInfo || requiresSellerEnrichment(m)) {
		enricher = e.GetOrCreateEnricher(pm, domain, proxyKey, trafficRecorder, proxySource)
		enricher.Prewarm()
	}

	monitorQueries := parseMonitorQueries(m.Query)
	if len(monitorQueries) == 0 {
		monitorQueries = []string{""}
	}
	queryURLs := make([]string, len(monitorQueries))
	queryKeys := make([]string, len(monitorQueries))
	allVariants := make([]catalogVariants, len(monitorQueries))
	reducedVariants := make([]catalogVariants, len(monitorQueries))
	fetchedSlots := make([]int64, len(monitorQueries))
	variantLimit := 1
	if e.fetcher.RequiresNetwork() {
		variantLimit = configuredCatalogVariants()
	}
	for index, query := range monitorQueries {
		queryURLs[index] = BuildVintedURLForQuery(m, query)
		queryKeys[index] = catalogBaselineKey(queryURLs[index])
		allVariants[index] = newCatalogVariants(queryURLs[index], variantLimit)
		reducedVariants[index] = newCatalogVariants(queryURLs[index], min(variantLimit, catalogVariantsReduced))
	}
	queryVariants := allVariants
	variantsReducedUntil := time.Time{}
	nextCheckInterval := func(cycleStart time.Time) time.Duration {
		now := time.Now()
		return catalogCheckInterval(monitorQueryInterval(m, now), queryVariants, fetchedSlots, cycleStart, now)
	}
	interval := monitorQueryInterval(m, time.Now())
	maxConsecutiveErrors := getEnvInt("MAX_CONSECUTIVE_ERRORS", 20)
	minFailingDuration := time.Duration(getEnvInt("AUTO_STOP_MIN_FAILING_MINUTES", 60)) * time.Minute
	timeoutDuration := catalogTimeoutForProxySource(proxySource)
	consecutiveErrors := 0
	var failingSince time.Time
	checks := 0
	queryBaselines := make([]catalogBaseline, len(monitorQueries))
	var initializedQueries, resumeQueries []bool
	baselinesLoaded := false
	var totalErrors int64
	localSeen := make(map[int64]time.Time, 128)
	waitingForProxy := initialProxyWait
	proxyRecoverySuccesses := 0
	proxyRecoveryStartedAt := time.Time{}

	log.Printf("[%d] started | name=%q | queries=%d | variants=%d | delay=%s | hedge=%dms | url=%s", m.ID, m.Name, len(monitorQueries), len(queryVariants[0].urls), interval, getEnvInt("CATALOG_HEDGE_DELAY_MS", 250), queryURLs[0])
	runtimeState := "starting"
	stateSince := time.Now().UTC()
	lastSuccessAt := time.Time{}
	lastPoolWaitReportedAt := time.Time{}
	setRuntimeState := func(next string) {
		if next != "" && next != runtimeState {
			runtimeState = next
			stateSince = time.Now().UTC()
		}
	}

	reportHealth := func(lastErr string, lastErrorCode string, proxyState string, retryAt time.Time, proxyLabel string) {
		h := model.MonitorHealth{
			MonitorID:           m.ID,
			TotalChecks:         int64(checks),
			TotalErrors:         totalErrors,
			ConsecutiveErrs:     consecutiveErrors,
			LastErrorCode:       lastErrorCode,
			ProxyState:          proxyState,
			RuntimeState:        runtimeState,
			StateSince:          stateSince.Format(time.RFC3339),
			EffectiveIntervalMS: int(interval.Milliseconds()),
			ProxyLabel:          proxyLabel,
			UpdatedAt:           time.Now().UTC().Format(time.RFC3339),
		}
		if !lastSuccessAt.IsZero() {
			h.LastSuccessAt = lastSuccessAt.Format(time.RFC3339)
		}
		if lastErr != "" {
			h.LastError = lastErr
		}
		if !retryAt.IsZero() {
			h.RetryAt = retryAt.UTC().Format(time.RFC3339)
		}
		e.db.UpdateMonitorHealth(h)
	}

	reportUnavailablePoolWait := func(waitErr *proxyPoolWaitError) {
		if runtimeState == "waiting_for_pool" && time.Since(lastPoolWaitReportedAt) < 30*time.Second {
			return
		}
		retryAt := waitErr.RetryAt
		if retryAt.IsZero() || !retryAt.After(time.Now()) {
			retryAt = time.Now().Add(time.Second)
		}
		setRuntimeState("waiting_for_pool")
		reportHealth(waitErr.Error(), waitErr.ErrorCode, "waiting_for_proxy", retryAt, waitErr.ProxyLabel)
		lastPoolWaitReportedAt = time.Now()
	}

	defer e.db.ClearMonitorHealth(m.ID)
	reportHealth("", "", "", time.Time{}, "")

	for {
		cycleStart := time.Now()

		select {
		case <-ctx.Done():
			log.Printf("[%d] stopped gracefully", m.ID)
			return
		default:
		}
		if !baselinesLoaded {
			persisted, err := e.db.SyncMonitorCatalogBaselines(ctx, m.ID, queryKeys)
			if err != nil {
				log.Printf("[%d] load catalog baselines: %v", m.ID, err)
				setRuntimeState("degraded")
				reportHealth("Could not load catalog baselines", "baseline_storage", "", time.Time{}, "")
				sleepMonitorCycle(ctx, cycleStart, time.Second)
				continue
			}
			for index, key := range queryKeys {
				queryBaselines[index].itemID = persisted[key]
			}
			initializedQueries, resumeQueries = initialQueryTracking(queryBaselines)
			baselinesLoaded = true
		}
		if proxySource == "free" {
			if pool != nil {
				pool.Reconcile(e.freePoolSize)
			}
			if pm.Count() == 0 || pool == nil || pool.Size() == 0 {
				log.Printf("[%d] free proxy pool became unavailable; waiting for safe capacity", m.ID)
				setRuntimeState("waiting_for_pool")
				reportHealth("free proxy pool is waiting for safe capacity", proxyErrorPoolWaiting, "waiting_for_proxy", time.Time{}, "")
				waitingForProxy = true
				if err := e.db.OpenOrUpdateProxyIncident(ctx, m.ID, domain, proxySource, time.Now().Add(15*time.Second)); err != nil {
					log.Printf("[%d] open proxy incident: %v", m.ID, err)
				}
				if !waitForProxyManagerObserved(ctx, pm, 15*time.Second, func() {
					reportHealth("free proxy pool is waiting for safe capacity", proxyErrorPoolWaiting, "waiting_for_proxy", time.Time{}, "")
					e.maybeNotifyFreeProxyOutage(ctx, m, domain)
				}) {
					return
				}
				pool = e.GetOrCreatePool(pm, domain, proxyKey, trafficRecorder, proxySource)
				pool.Reconcile(e.freePoolSize)
				consecutiveErrors = 0
				failingSince = time.Time{}
				log.Printf("[%d] free proxy pool published %d mature proxies", m.ID, pm.Count())
			}
		}

		nextCheck := checks + 1

		if e.isProxyGroupBandwidthLimitReached(m) {
			log.Printf("[%d] proxy group limit reached for %s, pausing monitor", m.ID, proxySource)
			e.db.UpdateMonitorHealth(model.MonitorHealth{
				MonitorID:       m.ID,
				TotalChecks:     int64(checks),
				TotalErrors:     totalErrors,
				ConsecutiveErrs: consecutiveErrors,
				LastError:       "proxy group bandwidth limit reached",
				UpdatedAt:       time.Now().UTC().Format(time.RFC3339),
			})
			e.db.RecordMonitorEvent(model.MonitorEvent{
				MonitorID: m.ID,
				EventType: "bandwidth_limit_reached",
				Severity:  "warning",
				Message:   "Proxy group bandwidth limit reached; monitor was paused",
			})
			e.db.SetMonitorStatus(m.ID, "paused")
			return
		}

		if nextCheck%20 == 0 {
			if updated, err := e.db.GetMonitorByID(m.ID); err == nil {
				if updated.Status != "active" {
					log.Printf("[%d] paused via dashboard", m.ID)
					return
				}
				if updated.ProxySource != "free" && updated.ProxyGroupID == nil {
					updated.ServerProxyVersion = e.ServerProxyVersion()
				}
				if monitorConfigFingerprint(updated) != monitorConfigFingerprint(m) {
					log.Printf("[%d] config changed, will be restarted by sync loop", m.ID)
					return
				}
				m.DiscordWebhook = updated.DiscordWebhook
				m.WebhookActive = updated.WebhookActive
				m.TelegramChatID = updated.TelegramChatID
				m.TelegramActive = updated.TelegramActive
				m.PushActive = updated.PushActive
				m.PushDevices = updated.PushDevices
				m.NotificationsEnabled = updated.NotificationsEnabled
				m.DedupeMonitorAlerts = updated.DedupeMonitorAlerts
				m.MarketSignalsEnabled = updated.MarketSignalsEnabled
				m.MinDealPercent = updated.MinDealPercent
				m.AlertWithoutEstimate = updated.AlertWithoutEstimate
				m.AllowedCountries = updated.AllowedCountries
				m.Status = updated.Status
				m.ProxyGroupLimitBytes = updated.ProxyGroupLimitBytes
				m.ProxyGroupRxBytes = updated.ProxyGroupRxBytes
				m.ProxyGroupTxBytes = updated.ProxyGroupTxBytes
				m.ProxyGroupResetAt = updated.ProxyGroupResetAt
			}
		}

		queryIndex, _ := monitorQueryForCheck(monitorQueries, nextCheck)
		queryVariants = allVariants
		if time.Now().Before(variantsReducedUntil) {
			queryVariants = reducedVariants
		}
		apiURL, variantSlot, _ := queryVariants[queryIndex].at(time.Now())
		if proxySource == "free" {
			pool.Reconcile(e.freePoolSize)
		}
		var pacer *freeProxyRegionPacer
		limited := false
		if proxySource == "free" {
			limited = pm.PoolSnapshot().State == "limited"
			pacer = e.freeProxyPacer(m.Region, limited)
		}
		if pacer != nil {
			_, admitted := pacer.admit(ctx, m.ID, monitorQueryInterval(m, time.Now()), pool.Size())
			if !admitted {
				// This is expected admission pacing for a ready pool, not a proxy
				// outage. Keep the monitor's current runtime state while retrying.
				sleepMonitorCycle(ctx, cycleStart, monitorQueryInterval(m, time.Now()))
				continue
			}
			perProxyRate, _ := pacer.limits()
			pool.SetMaxRequestsPerSecond(perProxyRate)
		}
		var admittedPrimary *Client
		if pacer != nil {
			_, maxAdmissionDelay := pacer.limits()
			var admissionErr error
			admittedPrimary, _, admissionErr = pool.AcquireWithAdmission(
				ctx,
				nil,
				maxAdmissionDelay,
			)
			if admissionErr != nil {
				pacer.recordPoolWait()
				if waitErr, unavailable := unavailableProxyPoolWait(admissionErr); unavailable {
					reportUnavailablePoolWait(waitErr)
				}
				sleepMonitorCycle(ctx, cycleStart, monitorQueryInterval(m, time.Now()))
				continue
			}
		}
		fetchCtx, cancelFetch := context.WithTimeout(ctx, timeoutDuration)
		allowHedge := !limited && (pacer == nil || pacer.allowHedge())
		result := e.fetchCatalogHedgedWithPrimary(
			fetchCtx,
			pool,
			apiURL,
			domain,
			catalogHedgeDelayForProxySource(proxySource),
			allowHedge,
			admittedPrimary,
		)
		cancelFetch()
		if catalogRefused(result.attempts) && len(allVariants[queryIndex].urls) > catalogVariantsReduced {
			if !time.Now().Before(variantsReducedUntil) {
				log.Printf("[%d] Vinted refused a request, using at most %d spellings for %s", m.ID, catalogVariantsReduced, catalogVariantsReducedPause)
			}
			variantsReducedUntil = time.Now().Add(catalogVariantsReducedPause)
		}
		if pacer != nil {
			if len(result.attempts) == 0 {
				pacer.recordResult(result.status, result.err == nil && result.status == 200, pool.Size())
			} else {
				for _, attempt := range result.attempts {
					pacer.recordResult(attempt.status, attempt.err == nil && attempt.status == 200, pool.Size())
				}
			}
			var pacingWaitErr *proxyPoolWaitError
			if errors.As(result.err, &pacingWaitErr) {
				pacer.recordPoolWait()
			}
		}
		var waitErr *proxyPoolWaitError
		if errors.As(result.err, &waitErr) {
			retryAt := waitErr.RetryAt
			if retryAt.IsZero() || !retryAt.After(time.Now()) {
				retryAt = time.Now().Add(time.Second)
			}
			setRuntimeState("waiting_for_pool")
			reportHealth(waitErr.Error(), waitErr.ErrorCode, "waiting_for_proxy", retryAt, waitErr.ProxyLabel)
			if err := e.db.OpenOrUpdateProxyIncident(ctx, m.ID, domain, proxySource, retryAt); err != nil {
				log.Printf("[%d] open proxy incident: %v", m.ID, err)
			}
			e.maybeNotifyFreeProxyOutage(ctx, m, domain)
			if !waitingForProxy {
				waitingForProxy = true
				proxyRecoverySuccesses = 0
				proxyRecoveryStartedAt = time.Time{}
				log.Printf("[%d] all proxies for %s are temporarily unavailable; retrying at %s", m.ID, domain, retryAt.UTC().Format(time.RFC3339))
			}
			if !waitForProxyRetry(ctx, retryAt) {
				return
			}
			continue
		}

		if proxySource == "free" && result.neverStarted {
			// Every client was busy or cooling down for the whole fetch window, so
			// nothing was sent. That is a wait for local capacity, not a failed
			// catalog check, and must not count towards the monitor's errors.
			setRuntimeState("waiting_for_pool")
			reportHealth("free proxy pool is waiting for safe capacity", proxyErrorPoolWaiting, "waiting_for_proxy", time.Time{}, "")
			sleepMonitorCycle(ctx, cycleStart, monitorQueryInterval(m, time.Now()))
			continue
		}

		checks = nextCheck
		gotSuccess := result.err == nil && result.status == 200
		// The fetch duration and attempt list were already measured by the hedged
		// fetch and previously thrown away. postFetchStart splits the remaining
		// cycle cost (filtering, diffing, building, enqueueing) away from it.
		postFetchStart := time.Now()
		recordCatalogCycle := func(itemCount int, newItemCount int) {
			e.catalogLatency.recordCycle(catalogLatencySample{
				fetchUS:   result.duration.Microseconds(),
				processUS: time.Since(postFetchStart).Microseconds(),
				attempts:  len(result.attempts),
				itemCount: itemCount,
				newItems:  newItemCount,
			})
		}
		// Runtime failures only drive this process's ClientPool cooldowns and
		// replacements. The regional maintainer is the sole authority for shared
		// negative health transitions, while successful catalog evidence is
		// sampled below to avoid the old per-request write storm.
		if gotSuccess {
			e.observeFreeProxyRuntimeSuccess(
				proxySource,
				m.Region,
				result.client,
				int(result.duration.Milliseconds()),
			)
		}

		if !gotSuccess {
			if waitingForProxy {
				proxyRecoverySuccesses = 0
				proxyRecoveryStartedAt = time.Time{}
			}
			e.catalogLatency.recordFailedFetch(len(result.attempts))
			failureMessage := catalogFailureMessage(result)
			failureCode := catalogFailureCode(result.status, result.err)
			proxyLabel := clientProxyLabel(result.client, "")
			e.db.RecordMonitorRun(model.MonitorRun{
				MonitorID:    m.ID,
				Status:       "failed",
				StatusCode:   result.status,
				DurationMS:   int(time.Since(cycleStart).Milliseconds()),
				ErrorMessage: failureMessage,
				ProxySource:  proxySource,
				FetchSource:  "canonical",
				Region:       m.Region,
			})
			consecutiveErrors++
			if consecutiveErrors == 1 {
				failingSince = time.Now()
			}
			totalErrors++
			if consecutiveErrors%5 == 0 {
				setRuntimeState("degraded")
				reportHealth(failureMessage, failureCode, "degraded", time.Time{}, proxyLabel)
				log.Printf("[%d] %d consecutive failures (%s), backing off...", m.ID, consecutiveErrors, failureMessage)
				if proxySource != "free" && (consecutiveErrors == 15 || consecutiveErrors == 30) {
					e.enqueueStatusNotification(
						m, "proxy_warning", "Proxy warning",
						fmt.Sprintf("Monitor %s has %d consecutive proxy errors.", m.Name, consecutiveErrors),
						fmt.Sprintf("%d", consecutiveErrors),
					)
				}
			}
			failingFor := time.Since(failingSince)
			if shouldAutoStopMonitor(proxySource, consecutiveErrors, maxConsecutiveErrors, failingFor, minFailingDuration) {
				log.Printf("[%d] ❌ auto-stopping: %d consecutive errors over %s", m.ID, consecutiveErrors, failingFor.Round(time.Second))
				e.db.SetMonitorStatus(m.ID, "error")
				e.db.RecordMonitorEvent(model.MonitorEvent{
					MonitorID: m.ID,
					EventType: "auto_stopped",
					Severity:  "error",
					Message:   fmt.Sprintf("Monitor auto-stopped after %d consecutive fetch errors over %s", consecutiveErrors, failingFor.Round(time.Second)),
				})
				e.enqueueStatusNotification(
					m, "monitor_auto_stopped", "Monitor auto-stopped",
					fmt.Sprintf("Monitor %s was stopped after %d consecutive fetch errors over %s.", m.Name, consecutiveErrors, failingFor.Round(time.Second)),
					fmt.Sprintf("%d", consecutiveErrors),
				)
				return
			}
			var rateLimitBackoff time.Duration
			if result.status == 403 || result.status == 429 {
				rateLimitBackoff = time.Duration(250*(1<<min(consecutiveErrors, 4))) * time.Millisecond
				if rateLimitBackoff > 3*time.Second {
					rateLimitBackoff = 3 * time.Second
				}
			}
			sleepMonitorCycle(ctx, cycleStart, monitorQueryInterval(m, time.Now())+rateLimitBackoff)
			continue
		}

		fetchedSlots[queryIndex] = variantSlot
		consecutiveErrors = 0
		failingSince = time.Time{}
		lastSuccessAt = time.Now().UTC()
		resumedRunning := runtimeState != "running"
		setRuntimeState("running")
		recoveredFromProxyWait := false
		if waitingForProxy {
			if proxyRecoveryStartedAt.IsZero() {
				proxyRecoveryStartedAt = time.Now()
			}
			proxyRecoverySuccesses++
			if proxyRecoverySuccesses >= 3 && time.Since(proxyRecoveryStartedAt) >= time.Minute {
				if err := e.db.CloseProxyIncident(ctx, m.ID, "recovered"); err != nil {
					log.Printf("[%d] close proxy incident: %v", m.ID, err)
				} else {
					waitingForProxy = false
					recoveredFromProxyWait = true
					e.maybeNotifyFreeProxyRecovery(ctx, m)
				}
			}
		}
		// Report a recovery on the cycle it happens instead of leaving the
		// dashboard on the previous waiting or degraded state until the next
		// periodic report.
		if recoveredFromProxyWait || resumedRunning || checks%5 == 0 || checks <= 3 {
			reportHealth("", "", "", time.Time{}, "")
		}

		result.items = withinMaximumPrice(result.items, m.PriceMax)
		items, titleBlockedCount := filterTitleOnlyItems(result.items, m.Query, m.TitleOnly)
		// Every page without a price limit feeds the comparable listings,
		// including the muted baseline, so estimates are ready early.
		e.observeMarketPage(m, items, time.Now())
		e.maybeFetchMarketReference(m, monitorQueries[queryIndex], pool, domain, pacer)
		if titleBlockedCount > 0 && (checks <= 3 || checks%100 == 0) {
			log.Printf("[%d] skipped %d items because their titles did not match the query", m.ID, titleBlockedCount)
		}
		// Use the raw page: a title filter must not make an existing catalog
		// look empty or lower the boundary. Empty pages leave startup muted
		// until there is an actual baseline, even after many successful polls.
		if !initializedQueries[queryIndex] && len(result.items) > 0 {
			// Retain the first page's boundary while retrying a failed write.
			// Never mark initialization complete without durable storage.
			if queryBaselines[queryIndex].itemID == 0 {
				queryBaselines[queryIndex].seed(result.items)
			}
			boundary, err := e.db.EstablishMonitorCatalogBaseline(ctx, m.ID, queryKeys[queryIndex], queryBaselines[queryIndex].itemID)
			if err != nil {
				log.Printf("[%d] persist catalog baseline (query=%d): %v", m.ID, queryIndex, err)
				setRuntimeState("degraded")
				reportHealth("Could not persist catalog baseline", "baseline_storage", "", time.Time{}, "")
				sleepMonitorCycle(ctx, cycleStart, time.Second)
				continue
			}
			queryBaselines[queryIndex].itemID = boundary
			baselineItems := make([]model.VintedItem, 0, len(result.items))
			for _, item := range result.items {
				if !queryBaselines[queryIndex].allows(item) {
					baselineItems = append(baselineItems, item)
				}
			}
			seedIDs := markInitialBaseline(baselineItems, localSeen, time.Now())
			e.db.MarkItemsSeen(m.ID, seedIDs)
			log.Printf("[%d] initial scan established a muted baseline with %d items (query=%d, item_id=%d)", m.ID, len(baselineItems), queryIndex, boundary)
			initializedQueries[queryIndex] = true
			if len(baselineItems) == len(result.items) {
				recordCatalogCycle(len(items), 0)
				e.db.RecordMonitorRun(model.MonitorRun{
					MonitorID: m.ID, Status: "success", StatusCode: 200,
					DurationMS: int(time.Since(cycleStart).Milliseconds()), ItemCount: len(items),
					ProxySource: proxySource, FetchSource: "canonical", Region: m.Region,
				})
				sleepMonitorCycle(ctx, cycleStart, nextCheckInterval(cycleStart))
				continue
			}
			// A storage retry may have fetched newer results in the meantime.
			// Catch those up instead of silently adding them to the baseline.
			resumeQueries[queryIndex] = true
		}
		if len(items) == 0 {
			if checks%10 == 0 {
				log.Printf("[%d] #%d | 0 items returned by Vinted", m.ID, checks)
			}
			recordCatalogCycle(0, 0)
			e.db.RecordMonitorRun(model.MonitorRun{
				MonitorID: m.ID, Status: "success", StatusCode: 200,
				DurationMS: int(time.Since(cycleStart).Milliseconds()), ProxySource: proxySource,
				FetchSource: "canonical", Region: m.Region,
			})
			sleepMonitorCycle(ctx, cycleStart, nextCheckInterval(cycleStart))
			continue
		}

		now := time.Now()
		newItems := make([]model.VintedItem, 0)
		// Decide before the listings below are marked as seen. A resume scan
		// stays on one page so a restart cannot alert about older listings.
		backfillURL, needsBackfill := "", false
		if !resumeQueries[queryIndex] && !limited {
			backfillURL, needsBackfill = catalogBackfillURL(apiURL, result.items, localSeen)
		}
		if resumeQueries[queryIndex] {
			// Catch up above the original durable boundary, even when Redis's
			// muted baseline buckets have expired or Redis is unavailable.
			for _, item := range items {
				localSeen[item.ID] = now
			}
			candidates, _ := queryBaselines[queryIndex].filter(items)
			itemIDs := make([]int64, len(candidates))
			for index, item := range candidates {
				itemIDs[index] = item.ID
			}
			newItems = filterNewItems(candidates, e.db.BatchIsNew(m.ID, itemIDs))
			resumeQueries[queryIndex] = false
			log.Printf(
				"[%d] quiet-hours resume scan found %d unseen items out of %d",
				m.ID,
				len(newItems),
				len(items),
			)
		} else {
			for _, item := range items {
				if _, exists := localSeen[item.ID]; !exists {
					newItems = append(newItems, item)
				}
				localSeen[item.ID] = now
			}
			var historicalCount int
			newItems, historicalCount = queryBaselines[queryIndex].filter(newItems)
			if historicalCount > 0 {
				log.Printf("[%d] skipped %d items at or below startup baseline (query=%d, item_id=%d)", m.ID, historicalCount, queryIndex, queryBaselines[queryIndex].itemID)
			}
		}
		if checks%100 == 0 {
			cutoff := now.Add(-10 * time.Minute)
			for id, seenAt := range localSeen {
				if seenAt.Before(cutoff) {
					delete(localSeen, id)
				}
			}
		}

		delivered := e.deliverNewItems(ctx, m, newItems, proxySource, enricher, pool, domain, pacer)
		if needsBackfill {
			// The first page is already delivered, so this never delays it.
			larger := e.fetchCatalogBackfill(ctx, pool, pacer, backfillURL, domain, timeoutDuration, proxySource)
			larger = withinMaximumPrice(larger, m.PriceMax)
			larger, _ = filterTitleOnlyItems(larger, m.Query, m.TitleOnly)
			missed := unseenCatalogItems(larger, localSeen, queryBaselines[queryIndex], now)
			if len(missed) > 0 {
				log.Printf("[%d] full page, larger page added %d items", m.ID, len(missed))
				delivered += e.deliverNewItems(ctx, m, missed, proxySource, enricher, pool, domain, pacer)
			}
		}
		if delivered > 0 {
			log.Printf("[%d] #%d | %d items | %d claimed | %dms", m.ID, checks, len(items), delivered, time.Since(cycleStart).Milliseconds())
		}
		recordCatalogCycle(len(items), delivered)
		e.db.RecordMonitorRun(model.MonitorRun{
			MonitorID: m.ID, Status: "success", StatusCode: 200,
			DurationMS: int(time.Since(cycleStart).Milliseconds()), ItemCount: len(items),
			NewItemCount: delivered, ProxySource: proxySource, FetchSource: "canonical", Region: m.Region,
		})
		sleepMonitorCycle(ctx, cycleStart, nextCheckInterval(cycleStart))
	}
}

// deliverNewItems applies the monitor's local exclusions and hands the
// remaining listings to detection. It returns how many were claimed.
func (e *Engine) deliverNewItems(ctx context.Context, m model.Monitor, newItems []model.VintedItem, proxySource string, enricher *SellerEnricher, pool *ClientPool, domain string, pacer *freeProxyRegionPacer) int {
	alertItems, antiBlockedCount := filterAntiKeywordItems(newItems, m.AntiKeywords)
	alertItems, sellerBlockedCount := filterBannedSellerItems(alertItems, m.BannedSellerIDs)
	if antiBlockedCount > 0 {
		log.Printf("[%d] skipped %d new items due to anti keywords", m.ID, antiBlockedCount)
	}
	if sellerBlockedCount > 0 {
		log.Printf("[%d] skipped %d new items due to seller bans", m.ID, sellerBlockedCount)
	}
	delivered := 0
	for _, item := range alertItems {
		if e.handleDetectedItem(ctx, m, item, "canonical", proxySource, enricher) {
			e.maybeLookupProduct(m, item, proxySource, pool, domain, pacer)
			delivered++
		}
	}
	return delivered
}

// fetchCatalogBackfill makes one attempt at a larger page. A failure is not a
// failed check: the first page succeeded, and the next slot tries again.
func (e *Engine) fetchCatalogBackfill(ctx context.Context, pool *ClientPool, pacer *freeProxyRegionPacer, catalogURL string, domain string, timeout time.Duration, proxySource string) []model.VintedItem {
	fetchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := e.fetchCatalogHedgedWithPrimary(fetchCtx, pool, catalogURL, domain, catalogHedgeDelayForProxySource(proxySource), false, nil)
	if pacer != nil {
		for _, attempt := range result.attempts {
			pacer.recordResult(attempt.status, attempt.err == nil && attempt.status == 200, pool.Size())
		}
	}
	if result.err != nil || result.status != 200 {
		return nil
	}
	return result.items
}

func shouldAutoStopMonitor(proxySource string, consecutiveErrors int, maximum int, failingFor time.Duration, minFailing time.Duration) bool {
	return proxySource != "free" && maximum > 0 && consecutiveErrors >= maximum && failingFor >= minFailing
}

func catalogTimeoutForProxySource(proxySource string) time.Duration {
	timeoutMS := getEnvInt("CATALOG_TIMEOUT_MS", 2000)
	if proxySource == "free" {
		freeTimeoutMS := getEnvInt("FREE_PROXY_CATALOG_TIMEOUT_MS", 3500)
		if freeTimeoutMS > timeoutMS {
			timeoutMS = freeTimeoutMS
		}
	}
	if timeoutMS < 500 {
		timeoutMS = 500
	}
	return time.Duration(timeoutMS) * time.Millisecond
}

func catalogFailureMessage(result catalogFetchResult) string {
	switch {
	case result.status != 0 && result.err != nil:
		return fmt.Sprintf("catalog fetch returned %d: %v", result.status, result.err)
	case result.status != 0:
		return fmt.Sprintf("catalog fetch returned %d", result.status)
	case result.err != nil:
		return fmt.Sprintf("catalog fetch failed: %v", result.err)
	default:
		return "all catalog fetch attempts failed"
	}
}

func waitForProxyManager(ctx context.Context, manager *proxy.Manager, interval time.Duration) bool {
	return waitForProxyManagerObserved(ctx, manager, interval, nil)
}

// proxyManagerRecoveryPoll bounds how long a waiting monitor stays idle after
// its pool was republished. The observer (health/incident reporting) keeps its
// slower interval; only the cheap in-memory count is polled this often.
const proxyManagerRecoveryPoll = time.Second

func waitForProxyManagerObserved(ctx context.Context, manager *proxy.Manager, interval time.Duration, observe func()) bool {
	if manager.Count() > 0 {
		return true
	}
	if interval <= 0 {
		interval = 15 * time.Second
	}
	poll := min(interval, proxyManagerRecoveryPoll)

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	nextObservation := time.Now().Add(interval)
	for {
		select {
		case <-ctx.Done():
			return false
		case now := <-ticker.C:
			if observe != nil && !now.Before(nextObservation) {
				observe()
				nextObservation = now.Add(interval)
			}
			if manager.Count() > 0 {
				return true
			}
		}
	}
}

func (e *Engine) handleDetectedItem(ctx context.Context, monitor model.Monitor, vintedItem model.VintedItem, source string, proxySource string, enricher *SellerEnricher) bool {
	seenAt := time.Now()
	claimed := e.db.ClaimMonitorItem(ctx, monitor.ID, vintedItem.ID, source)
	// Claim before recording telemetry: the SQL fallback uses the detection
	// row for atomic ownership. Enqueue telemetry before publishing so alert
	// timing updates still follow the detection in the store's FIFO queue.
	e.db.RecordItemDetection(model.MonitorItemDetection{
		MonitorID: monitor.ID, ItemID: vintedItem.ID, Source: source, SeenAt: seenAt,
	})
	if !claimed {
		return false
	}
	item := e.buildItems(monitor, []model.VintedItem{vintedItem})[0]
	e.applyListingInsights(&item, monitor, vintedItem)
	log.Printf("[%d] NEW via %s: %s (%s) [%s]", monitor.ID, source, item.Title, item.Price, item.Size)
	strictSellerGate := requiresSellerEnrichment(monitor)
	publishNow, alertAfterEnrich := detectedItemAlertPlan(
		monitor,
		strictSellerGate,
		e.monitorNotificationsEnabled(monitor),
	)
	if alertAfterEnrich && !dealAlertAllowed(monitor, item) {
		alertAfterEnrich = false
	}
	e.enqueueItem(enrichmentJob{
		ctx: ctx, item: item, vintedItem: vintedItem, monitor: monitor, proxySource: proxySource,
		enricher: enricher, publishUpdate: !strictSellerGate,
		requireSellerMatch: strictSellerGate, alertAfterEnrich: alertAfterEnrich,
		backgroundOnly: sellerEnrichmentIsBestEffort(strictSellerGate, alertAfterEnrich),
	}, publishNow)
	return true
}

func sleepMonitorCycle(ctx context.Context, cycleStart time.Time, interval time.Duration) {
	// Monitors are all started in one loop and a proxy-list change restarts them
	// together, so without jitter they stay in lockstep and every tick lands as
	// one burst of catalog requests and database writes. The discovery loop
	// already spreads itself the same way.
	jitter := monitorCycleJitter()
	if jitter < 0 && interval < minQueryDelayMS*time.Millisecond {
		// Only the tail of a quiet-hours window produces an interval below the
		// floor. Shortening it further could skip the sleep altogether.
		jitter = -jitter
	}
	remaining := interval + jitter - time.Since(cycleStart)
	if remaining <= 0 {
		return
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// monitorCycleJitter spreads monitors across their interval. It is centred on
// zero so the average cycle equals the configured interval: a one-sided jitter
// spreads the monitors just as well but makes every one of them slower.
func monitorCycleJitter() time.Duration {
	return time.Duration(rand.Intn(2*monitorCycleJitterMS+1)-monitorCycleJitterMS) * time.Millisecond
}

func waitForProxyRetry(ctx context.Context, retryAt time.Time) bool {
	delay := time.Until(retryAt)
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (e *Engine) isProxyGroupBandwidthLimitReached(m model.Monitor) bool {
	if m.ProxyGroupID == nil || m.ProxyGroupLimitBytes == nil || *m.ProxyGroupLimitBytes <= 0 {
		return false
	}

	txBytes, rxBytes, ok := e.db.GetProxyGroupBandwidthUsage(*m.ProxyGroupID)
	if !ok {
		txBytes = m.ProxyGroupTxBytes
		rxBytes = m.ProxyGroupRxBytes
	}

	return txBytes+rxBytes >= *m.ProxyGroupLimitBytes
}

// observeFreeProxyRuntimeSuccess preserves useful positive evidence without
// restoring the old per-request write storm. Negative runtime outcomes remain
// local to ClientPool; the maintainer must reproduce them before shared health
// is degraded.
func (e *Engine) observeFreeProxyRuntimeSuccess(
	proxySource string,
	region string,
	client *Client,
	latencyMs int,
) {
	if proxySource != "free" || client == nil || client.ProxyURL == "" {
		return
	}
	proxyURL := client.ProxyURL
	key := strings.ToLower(strings.TrimSpace(region)) + "\x00" + proxyURL
	now := time.Now()
	e.freeProxySuccessSeenMu.Lock()
	lastSeen := e.freeProxySuccessSeen[key]
	if !lastSeen.IsZero() && now.Sub(lastSeen) < freeProxyRuntimeSuccessInterval {
		e.freeProxySuccessSeenMu.Unlock()
		return
	}
	e.freeProxySuccessSeen[key] = now
	if len(e.freeProxySuccessSeen) > freeProxySuccessSeenPruneThreshold {
		pruneFreeProxySuccessSeen(e.freeProxySuccessSeen, now)
	}
	e.freeProxySuccessSeenMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(e.jobsCtx, 5*time.Second)
		defer cancel()
		if err := e.db.TouchFreeProxyRuntimeSuccessContext(
			ctx,
			proxyURL,
			region,
			latencyMs,
		); err != nil {
			log.Printf("free proxy runtime success update failed: %v", err)
		}
	}()
}

// freeProxySuccessSeenPruneThreshold bounds the runtime-success throttle map.
// Public proxies churn constantly, so without pruning the map would grow for
// the life of the process.
const freeProxySuccessSeenPruneThreshold = 4096

// pruneFreeProxySuccessSeen drops entries older than twice the throttle
// interval. Entries inside the interval are kept, so the one-touch-per-proxy-
// per-interval throttle is unchanged. The caller holds freeProxySuccessSeenMu.
func pruneFreeProxySuccessSeen(seen map[string]time.Time, now time.Time) {
	cutoff := now.Add(-2 * freeProxyRuntimeSuccessInterval)
	for key, lastSeen := range seen {
		if lastSeen.Before(cutoff) {
			delete(seen, key)
		}
	}
}

func clientProxyLabel(client *Client, fallback string) string {
	if client == nil {
		return fallback
	}
	return client.ProxyLabel()
}

func resolveRedirectURL(currentURL string, location string) (string, error) {
	base, err := url.Parse(currentURL)
	if err != nil {
		return "", err
	}

	next, err := url.Parse(location)
	if err != nil {
		return "", err
	}

	return base.ResolveReference(next).String(), nil
}

func filterNewItems(items []model.VintedItem, newMap map[int64]bool) []model.VintedItem {
	newItems := make([]model.VintedItem, 0, len(items))
	for _, item := range items {
		if newMap[item.ID] {
			newItems = append(newItems, item)
		}
	}
	return newItems
}

func markInitialBaseline(items []model.VintedItem, localSeen map[int64]time.Time, seenAt time.Time) []int64 {
	itemIDs := make([]int64, len(items))
	for index, item := range items {
		itemIDs[index] = item.ID
		localSeen[item.ID] = seenAt
	}
	return itemIDs
}

func initialQueryTracking(baselines []catalogBaseline) ([]bool, []bool) {
	initialized := make([]bool, len(baselines))
	resumeQueries := make([]bool, len(baselines))
	for index, baseline := range baselines {
		if baseline.itemID > 0 {
			initialized[index] = true
			resumeQueries[index] = true
		}
	}
	return initialized, resumeQueries
}

func filterAntiKeywordItems(items []model.VintedItem, rawKeywords *string) ([]model.VintedItem, int) {
	keywords := parseAntiKeywords(rawKeywords)
	if len(keywords) == 0 || len(items) == 0 {
		return items, 0
	}

	filtered := make([]model.VintedItem, 0, len(items))
	blocked := 0
	for _, item := range items {
		haystack := strings.ToLower(item.Title + "\n" + item.Description)
		matched := false
		for _, keyword := range keywords {
			if strings.Contains(haystack, keyword) {
				matched = true
				break
			}
		}
		if matched {
			blocked++
			continue
		}
		filtered = append(filtered, item)
	}

	return filtered, blocked
}

func filterBannedSellerItems(items []model.VintedItem, bannedSellerIDs []int64) ([]model.VintedItem, int) {
	if len(items) == 0 || len(bannedSellerIDs) == 0 {
		return items, 0
	}

	banned := make(map[int64]bool, len(bannedSellerIDs))
	for _, sellerID := range bannedSellerIDs {
		if sellerID != 0 {
			banned[sellerID] = true
		}
	}
	if len(banned) == 0 {
		return items, 0
	}

	filtered := make([]model.VintedItem, 0, len(items))
	blocked := 0
	for _, item := range items {
		if item.User.ID != 0 && banned[item.User.ID] {
			blocked++
			continue
		}
		filtered = append(filtered, item)
	}

	return filtered, blocked
}

func parseAntiKeywords(rawKeywords *string) []string {
	if rawKeywords == nil || strings.TrimSpace(*rawKeywords) == "" {
		return nil
	}

	split := strings.FieldsFunc(*rawKeywords, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})

	keywords := make([]string, 0, len(split))
	seen := make(map[string]bool, len(split))
	for _, part := range split {
		keyword := strings.ToLower(strings.TrimSpace(part))
		if keyword == "" || seen[keyword] {
			continue
		}
		seen[keyword] = true
		keywords = append(keywords, keyword)
	}
	return keywords
}

func (e *Engine) buildItems(m model.Monitor, vItems []model.VintedItem) []model.Item {
	domain := model.RegionDomain(m.Region)
	items := make([]model.Item, len(vItems))

	for i, vItem := range vItems {
		itemURL := vItem.Url
		if !strings.HasPrefix(itemURL, "http") {
			itemURL = "https://" + domain + itemURL
		}
		size := vItem.SizeTitle
		if size == "" {
			size = vItem.Size
		}
		totalPrice := ""
		if vItem.TotalItemPrice != nil {
			totalPrice = vItem.TotalItemPrice.Amount + " " + vItem.TotalItemPrice.Currency
		}

		var extraImages []string
		if len(vItem.Photos) > 1 {
			extraImages = make([]string, 0, len(vItem.Photos)-1)
			for _, photo := range vItem.Photos[1:] {
				if photo.Url != "" {
					extraImages = append(extraImages, photo.Url)
				}
			}
			if len(extraImages) == 0 {
				// preserve the previous nil-on-empty behaviour
				extraImages = nil
			}
		}

		items[i] = model.Item{
			ID:          vItem.ID,
			MonitorID:   m.ID,
			Title:       vItem.Title,
			Brand:       vItem.BrandTitle,
			Price:       vItem.Price.Amount + " " + vItem.Price.Currency,
			TotalPrice:  totalPrice,
			Size:        size,
			Condition:   vItem.Condition,
			URL:         itemURL,
			ImageURL:    vItem.Photo.Url,
			ExtraImages: extraImages,
			SellerID:    vItem.User.ID,
			SellerLogin: vItem.User.Login,
			SellerURL:   buildSellerProfileURL(domain, vItem.User.ID, vItem.User.Login),
			FoundAt:     time.Now(),
		}

		if e != nil && e.fetcher != nil && !e.fetcher.RequiresNetwork() {
			info := mockSellerMetadata(vItem.User.ID, vItem.ID)
			items[i].Location = info.Region
			items[i].Rating = info.Rating
			items[i].SellerRating = info.RatingStars
			items[i].SellerRatingCount = info.RatingCount
			items[i].SellerRatingAvailable = info.RatingAvailable
		}
	}

	return items
}

// buildSellerProfileURL runs once per built item. It is written with a single
// strings.Builder rather than three fmt.Sprintf calls because the fmt path was
// eight allocations per item.
func buildSellerProfileURL(domain string, sellerID int64, sellerLogin string) string {
	if sellerID == 0 {
		return ""
	}
	login := strings.TrimSpace(sellerLogin)
	id := strconv.FormatInt(sellerID, 10)

	var builder strings.Builder
	builder.Grow(len("https://") + len(domain) + len("/member/") + len(id) + 1 + len(login))
	builder.WriteString("https://")
	builder.WriteString(domain)
	builder.WriteString("/member/")
	builder.WriteString(id)
	if login != "" {
		builder.WriteByte('-')
		builder.WriteString(login)
	}
	return builder.String()
}

func mockSellerMetadata(userID int64, itemID int64) SellerInfo {
	locations := []string{
		"🇩🇪 DE",
		"🇫🇷 FR",
		"🇮🇹 IT",
		"🇳🇱 NL",
		"🇪🇸 ES",
		"🇦🇹 AT",
	}
	ratings := []SellerInfo{
		{Rating: "⭐ 5.0 (124)", RatingStars: 5.0, RatingCount: 124, RatingAvailable: true},
		{Rating: "⭐ 4.9 (58)", RatingStars: 4.9, RatingCount: 58, RatingAvailable: true},
		{Rating: "⭐ 4.8 (203)", RatingStars: 4.8, RatingCount: 203, RatingAvailable: true},
		{Rating: "⭐ 4.7 (31)", RatingStars: 4.7, RatingCount: 31, RatingAvailable: true},
		{Rating: "No rating", RatingAvailable: true},
	}

	location := locations[int((userID+itemID)%int64(len(locations)))]
	info := ratings[int((userID+itemID)%int64(len(ratings)))]
	info.Region = location
	return info
}

func getEnvInt(key string, fallback int) int {
	if val, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return val
	}
	return fallback
}

func getEnvFloat(key string, fallback float64) float64 {
	if val, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil && val > 0 {
		return val
	}
	return fallback
}

func resolveQueryDelayMs(value int) int {
	if value == 0 {
		return clampQueryDelayMs(getEnvInt("CHECK_INTERVAL_MS", defaultQueryDelayMS))
	}

	return clampQueryDelayMs(value)
}

func clampQueryDelayMs(value int) int {
	if value < minQueryDelayMS {
		return minQueryDelayMS
	}
	if value > maxQueryDelayMS {
		return maxQueryDelayMS
	}
	return value
}
