package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"vintrack-worker/internal/cache"
	"vintrack-worker/internal/database"
	"vintrack-worker/internal/proxy"
	"vintrack-worker/internal/publicurl"
	"vintrack-worker/internal/scraper"

	"github.com/joho/godotenv"
)

var (
	freeProxyCheckRunning        atomic.Bool
	freeProxyImportRunning       atomic.Bool
	freeProxyEgressLimited       atomic.Bool
	freeProxyEgressRecoveryWaves atomic.Int32
	lastFreeProxyVacuumUnix      atomic.Int64
	telemetryCleanupRunning      atomic.Bool
	freeProxyRegionRates         = struct {
		sync.Mutex
		regions map[string]*freeProxyRegionRateState
	}{regions: make(map[string]*freeProxyRegionRateState)}
)

const (
	proxyScrapeFallbackURL = "https://api.proxyscrape.com/v4/free-proxy-list/get?request=display_proxies&proxy_format=protocolipport&format=text"
	// Branch aliases on third-party CDNs can lag far behind the live lists.
	proxiflyHTTPListURL    = "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/http/data.txt"
	proxiflyHTTPSListURL   = "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/https/data.txt"
	proxiflySOCKS4ListURL  = "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/socks4/data.txt"
	proxiflySOCKS5ListURL  = "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/socks5/data.txt"
	proxiflyCountryBaseURL = "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/countries/"
	databayHTTPListURL     = "https://raw.githubusercontent.com/databay-labs/free-proxy-list/master/http.txt"
	databaySOCKS4ListURL   = "https://raw.githubusercontent.com/databay-labs/free-proxy-list/master/socks4.txt"
	databaySOCKS5ListURL   = "https://raw.githubusercontent.com/databay-labs/free-proxy-list/master/socks5.txt"
	monosansProxyListURL   = "https://raw.githubusercontent.com/monosans/proxy-list/main/proxies/all.txt"
	verifiedHTTPSListURL   = "https://raw.githubusercontent.com/maximilianfeix/free-proxy-list/main/https.txt"
)

const (
	freeProxyCheckCycleTimeout = 270 * time.Second
	freeProxyImportTimeout     = 2 * time.Minute
	freeProxySourceTimeout     = 15 * time.Second
	freeProxyWriteTimeout      = 5 * time.Second
	// Validators idle while the next wave is selected. A wave that is larger
	// than the number of concurrent checks keeps them busy for longer.
	freeProxyWaveDepth         = 2
	freeProxyDegradationKey    = "free_proxy_degradation_reason"
	freeProxyEgressLimitedCode = "host_egress_limited"
)

type freeProxyImportCandidate struct {
	ProxyURL string
	Protocol string
	Host     string
	Port     int
	Source   string
	Sources  []string
}

type freeProxyRegionRateState struct {
	windowStarted         time.Time
	checked               int
	rateLimited           int
	errorCounts           map[string]int
	errorSources          map[string]map[string]bool
	throttleUntil         time.Time
	recoveryUntil         time.Time
	hardCircuitUntil      time.Time
	hardRecoverySuccesses int
}

func main() {
	log.SetFlags(log.Ltime)
	log.Println("Vintrack Worker starting...")
	_ = godotenv.Load()

	store := initStore()
	defer store.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	publicURLHealth := publicurl.Resolve()
	if payload, err := json.Marshal(publicURLHealth); err == nil {
		if err := store.SetSettingValueContext(ctx, "public_app_url_health", string(payload)); err != nil {
			log.Printf("Public app URL health write failed: %v", err)
		}
	}
	if !publicURLHealth.OK {
		log.Printf("Public app URL is unhealthy: %s", publicURLHealth.Error)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	role := strings.ToLower(strings.TrimSpace(getEnv("WORKER_ROLE", "monitor")))
	if role == "proxy-maintainer" {
		log.Println("Worker role: proxy-maintainer")
		runProxyMaintainer(ctx, cancel, sigChan, store)
		return
	}
	if role == "id-scanner" {
		log.Println("Worker role: id-scanner (shadow only)")
		freeProxyPools := initFreeProxyPools(store)
		runIDScannerWorker(ctx, cancel, sigChan, store, freeProxyPools)
		return
	}
	if role != "monitor" {
		log.Fatalf("Unknown WORKER_ROLE %q (expected monitor, proxy-maintainer, or id-scanner)", role)
	}

	log.Println("Worker role: monitor")
	proxyManager := initServerProxyManager(store)
	freeProxyPools := initFreeProxyPools(store)
	engine := scraper.NewEngine(store, proxyManager, freeProxyPools)
	defer engine.Close()
	mgr := scraper.NewManager(store, engine)
	runMonitorWorker(ctx, cancel, sigChan, store, proxyManager, freeProxyPools, mgr)
}

func runIDScannerWorker(ctx context.Context, cancel context.CancelFunc, sigChan <-chan os.Signal, store *database.Store, freeProxyPools *proxy.RegionPools) {
	scanner := scraper.NewPreindexScanner(store, freeProxyPools)
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner.Run(ctx)
	}()

	freeProxyRefreshTicker := time.NewTicker(30 * time.Second)
	defer freeProxyRefreshTicker.Stop()

	for {
		select {
		case <-sigChan:
			log.Println("Shutdown signal received, stopping pre-index shadow scanner...")
			cancel()
			<-done
			return
		case <-freeProxyRefreshTicker.C:
			refreshFreeProxies(store, freeProxyPools)
		case <-done:
			return
		}
	}
}

func runMonitorWorker(ctx context.Context, cancel context.CancelFunc, sigChan <-chan os.Signal, store *database.Store, proxyManager *proxy.Manager, freeProxyPools *proxy.RegionPools, mgr *scraper.Manager) {
	evaluateInactiveMembers(ctx, store)
	mgr.Sync(ctx)
	publishMonitorWorkerRuntime(ctx, store, mgr)

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	freeProxyRefreshTicker := time.NewTicker(30 * time.Second)
	defer freeProxyRefreshTicker.Stop()
	inactiveMemberTicker := time.NewTicker(time.Minute)
	defer inactiveMemberTicker.Stop()

	log.Println("Worker running. Polling for monitor changes every 5s...")

	for {
		select {
		case <-sigChan:
			log.Println("Shutdown signal received, stopping all monitors...")
			cancel()
			// Wait for tasks to stop claiming items before the engine drains
			// and persists its queued jobs (deferred engine.Close in main).
			if !mgr.StopAllAndWait(4 * time.Second) {
				log.Println("Some monitor tasks did not stop within 4s; continuing shutdown")
			}
			return
		case <-ticker.C:
			refreshServerProxies(store, proxyManager)
			mgr.Sync(ctx)
			publishMonitorWorkerRuntime(ctx, store, mgr)
		case <-freeProxyRefreshTicker.C:
			refreshFreeProxiesContext(ctx, store, freeProxyPools)
		case <-inactiveMemberTicker.C:
			evaluateInactiveMembers(ctx, store)
			mgr.Sync(ctx)
			publishMonitorWorkerRuntime(ctx, store, mgr)
		}
	}
}

func evaluateInactiveMembers(ctx context.Context, store *database.Store) {
	evaluateCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	result, err := store.EvaluateInactiveMemberPolicy(evaluateCtx)
	if err != nil {
		log.Printf("inactive member policy evaluation failed: %v", err)
		return
	}
	if result.NewlyPausedMonitorCount > 0 || result.NewlyPausedPriceWatchCount > 0 {
		log.Printf(
			"inactive member policy paused %d monitor(s) and %d Price Watch(es) across %d member(s)",
			result.NewlyPausedMonitorCount,
			result.NewlyPausedPriceWatchCount,
			result.NewlyPausedMemberCount,
		)
	}
}

type monitorWorkerRuntimePayload struct {
	HeartbeatAt           string `json:"heartbeatAt"`
	MaintenanceRevision   string `json:"maintenanceRevision"`
	RunningMonitorTasks   int    `json:"runningMonitorTasks"`
	RunningDiscoveryTasks int    `json:"runningDiscoveryTasks"`
}

func buildMonitorWorkerRuntimePayload(revision string, monitorTasks int, discoveryTasks int, now time.Time) ([]byte, error) {
	revision = strings.TrimSpace(revision)
	if revision == "" {
		revision = "maintenance-disabled-v1"
	}
	return json.Marshal(monitorWorkerRuntimePayload{
		HeartbeatAt:           now.UTC().Format(time.RFC3339Nano),
		MaintenanceRevision:   revision,
		RunningMonitorTasks:   monitorTasks,
		RunningDiscoveryTasks: discoveryTasks,
	})
}

func publishMonitorWorkerRuntime(ctx context.Context, store *database.Store, mgr *scraper.Manager) {
	revision := "maintenance-disabled-v1"
	if value, ok, err := store.GetSettingValueContext(ctx, "monitor_maintenance"); err != nil {
		log.Printf("monitor maintenance setting refresh failed: %v", err)
	} else if ok {
		var setting struct {
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal([]byte(value), &setting); err != nil {
			log.Printf("monitor maintenance setting decode failed: %v", err)
		} else if strings.TrimSpace(setting.Revision) != "" {
			revision = strings.TrimSpace(setting.Revision)
		}
	}
	monitorTasks, discoveryTasks := mgr.RuntimeCounts()
	payload, err := buildMonitorWorkerRuntimePayload(revision, monitorTasks, discoveryTasks, time.Now())
	if err != nil {
		log.Printf("monitor worker runtime encode failed: %v", err)
		return
	}
	writeCtx, cancelWrite := context.WithTimeout(ctx, 2*time.Second)
	defer cancelWrite()
	if err := store.SetSettingValueContext(writeCtx, "monitor_worker_runtime", string(payload)); err != nil {
		log.Printf("monitor worker runtime publish failed: %v", err)
	}
}

func runProxyMaintainer(ctx context.Context, cancel context.CancelFunc, sigChan <-chan os.Signal, store *database.Store) {
	ukCanary := newFreeProxyUKCanaryRunner(store, scraper.ValidateFreeProxy)
	ukCanaryDone := make(chan struct{})
	go func() {
		defer close(ukCanaryDone)
		ukCanary.run(ctx)
	}()

	pruneTelemetry := func() {
		if !telemetryCleanupRunning.CompareAndSwap(false, true) {
			log.Println("Telemetry cleanup is still running; skipping overlapping cycle")
			return
		}
		defer telemetryCleanupRunning.Store(false)

		store.PruneMonitorRuns(settingInt(store, "MONITOR_RUN_RETENTION_HOURS", 24))
		store.PruneMonitorRunStats(settingInt(store, "MONITOR_RUN_STATS_RETENTION_DAYS", 90))
		store.PruneDetectionTelemetry(settingInt(store, "DETECTION_RETENTION_DAYS", 14))
		store.PruneAlertTelemetry(
			settingInt(store, "ALERT_SUCCESS_RETENTION_DAYS", 7),
			settingInt(store, "ALERT_FAILURE_RETENTION_DAYS", 30),
			settingInt(store, "ALERT_STATS_RETENTION_DAYS", 90),
		)
		store.PruneOperationalEvents(settingInt(store, "OPERATIONAL_EVENT_RETENTION_DAYS", 30))
		store.PrunePreindexTelemetry(
			settingInt(store, "PREINDEX_PROBE_RETENTION_HOURS", 48),
			settingInt(store, "PREINDEX_SAMPLE_RETENTION_DAYS", 14),
		)
	}

	go func() {
		pruneTelemetry()
		importFreeProxies(ctx, store)
		checkFreeProxies(ctx, store)
		processProxyGroupCheckJob(ctx, store)
	}()

	healthTicker := time.NewTicker(15 * time.Second)
	defer healthTicker.Stop()
	proxyGroupCheckTicker := time.NewTicker(2 * time.Second)
	defer proxyGroupCheckTicker.Stop()
	importTicker := time.NewTicker(5 * time.Minute)
	defer importTicker.Stop()
	cleanupTicker := time.NewTicker(time.Hour)
	defer cleanupTicker.Stop()

	for {
		select {
		case <-sigChan:
			log.Println("Shutdown signal received, stopping proxy maintainer...")
			cancel()
			<-ukCanaryDone
			return
		case <-healthTicker.C:
			go checkFreeProxies(ctx, store)
		case <-proxyGroupCheckTicker.C:
			go processProxyGroupCheckJob(ctx, store)
		case <-importTicker.C:
			go importFreeProxies(ctx, store)
		case <-cleanupTicker.C:
			go pruneTelemetry()
		}
	}
}

func initStore() *database.Store {
	dbURL := mustEnv("DATABASE_URL")
	redisAddr := getEnv("REDIS_ADDR", "localhost:6379")

	redisCache, err := cache.NewRedisCache(redisAddr, os.Getenv("REDIS_PASSWORD"), 0)
	if err != nil {
		log.Fatalf("Redis: %v", err)
	}

	store, err := database.NewStore(dbURL, redisCache)
	if err != nil {
		log.Fatalf("PostgreSQL: %v", err)
	}
	return store
}

func initServerProxyManager(store *database.Store) *proxy.Manager {
	proxyFile := getEnv("PROXY_FILE", "proxies.txt")
	proxyManager, err := proxy.Load(proxyFile)
	if err != nil {
		log.Printf("Proxies: %v (continuing without)", err)
		proxyManager = &proxy.Manager{}
	}
	refreshServerProxies(store, proxyManager)
	return proxyManager
}

func initFreeProxyPools(store *database.Store) *proxy.RegionPools {
	freeProxyPools := proxy.NewRegionPools()
	refreshFreeProxies(store, freeProxyPools)
	return freeProxyPools
}

func refreshServerProxies(store *database.Store, proxyManager *proxy.Manager) {
	value, ok, err := store.GetSettingValue("server_proxies")
	if err != nil {
		log.Printf("server proxy setting refresh failed: %v", err)
		return
	}
	if ok {
		proxyManager.ReplaceFromString(value)
	}
}

// A free proxy snapshot is only published after the maintainer validated every
// exit in it, and each monitor's ClientPool quarantines exits that fail at
// runtime. A failed refresh query therefore says nothing about the exits; it
// only means this process could not read newer state. Emptying the pools on
// such an error closed every warmed client in every region at once and turned
// a single slow query into a member-visible outage of more than a minute.
// The last validated snapshot is kept instead, bounded by this age, after which
// the previous fail-closed behaviour applies.
const freeProxyRefreshMaxStale = 5 * time.Minute

const (
	// The refresh runs on the monitor sync loop, so its total stays at the
	// previous 15s bound; each step has a smaller budget so one slow query
	// cannot consume the deadline of every region.
	freeProxyRefreshTimeout          = 15 * time.Second
	freeProxyRefreshGlobalTimeout    = 4 * time.Second
	freeProxyRefreshNormalizeTimeout = 2 * time.Second
	freeProxyRefreshRegionTimeout    = 3 * time.Second
)

type freeProxyRefreshTracker struct {
	mu         sync.Mutex
	lastGlobal time.Time
	lastRegion map[string]time.Time
}

var (
	freeProxyRefreshState = &freeProxyRefreshTracker{lastRegion: make(map[string]time.Time)}
	freeProxyRefreshNow   = time.Now
)

func (t *freeProxyRefreshTracker) markGlobal(now time.Time) {
	t.mu.Lock()
	t.lastGlobal = now
	t.mu.Unlock()
}

func (t *freeProxyRefreshTracker) markRegion(region string, now time.Time) {
	t.mu.Lock()
	t.lastRegion[region] = now
	t.mu.Unlock()
}

func (t *freeProxyRefreshTracker) forgetRegion(region string) {
	t.mu.Lock()
	delete(t.lastRegion, region)
	t.mu.Unlock()
}

// globalFresh reports whether the last fully successful refresh is recent
// enough to keep serving after the region list or kill switch became
// unreadable.
func (t *freeProxyRefreshTracker) globalFresh(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.lastGlobal.IsZero() && now.Sub(t.lastGlobal) < freeProxyRefreshMaxStale
}

func (t *freeProxyRefreshTracker) regionFresh(region string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	last, ok := t.lastRegion[region]
	return ok && now.Sub(last) < freeProxyRefreshMaxStale
}

func refreshFreeProxies(store *database.Store, freeProxyPools *proxy.RegionPools) {
	refreshFreeProxiesContext(context.Background(), store, freeProxyPools)
}

func refreshFreeProxiesContext(parent context.Context, store *database.Store, freeProxyPools *proxy.RegionPools) {
	// A cancelled parent means shutdown, not missing data: never let it
	// drain the pools through the stale-snapshot path.
	if parent.Err() != nil {
		return
	}
	refreshCtx, cancelRefresh := context.WithTimeout(parent, freeProxyRefreshTimeout)
	defer cancelRefresh()
	tracker := freeProxyRefreshState

	keepOnGlobalFailure := func(what string, err error) {
		if parent.Err() != nil {
			return
		}
		if tracker.globalFresh(freeProxyRefreshNow()) {
			log.Printf("free proxy %s refresh failed; keeping last validated pools: %v", what, err)
			return
		}
		log.Printf("free proxy %s refresh failed beyond %s; stopping free pools: %v", what, freeProxyRefreshMaxStale, err)
		freeProxyPools.Retain(nil)
	}

	globalCtx, cancelGlobal := context.WithTimeout(refreshCtx, freeProxyRefreshGlobalTimeout)
	regions, err := freeProxyRegionsContext(globalCtx, store)
	if err != nil {
		cancelGlobal()
		keepOnGlobalFailure("region", err)
		return
	}
	enabled, err := store.FeatureGloballyEnabledContext(globalCtx, "free_proxy_pool", "free_proxy_enabled", false)
	cancelGlobal()
	if err != nil {
		keepOnGlobalFailure("enabled setting", err)
		return
	}
	// Both values were read successfully, so an explicit removal or the kill
	// switch is applied immediately.
	freeProxyPools.Retain(regions)
	if !enabled {
		freeProxyPools.Retain(nil)
		return
	}
	tracker.markGlobal(freeProxyRefreshNow())

	// Normalization is hygiene for rows the maintainer left half-promoted. The
	// serving queries below independently require success_streak >= 2, so a
	// failed or slow UPDATE must not withhold capacity. It has its own short
	// budget so lock waits on rows the maintainer is writing cannot consume the
	// refresh deadline of every region.
	normalizeCtx, cancelNormalize := context.WithTimeout(refreshCtx, freeProxyRefreshNormalizeTimeout)
	if demoted, normalizeErr := store.NormalizeFreeProxyPromotionStateContext(normalizeCtx); normalizeErr != nil {
		log.Printf("free proxy promotion normalization failed (serving queries stay strict): %v", normalizeErr)
	} else if demoted > 0 {
		log.Printf("free proxy promotion normalization: moved %d one-check proxies back to warming", demoted)
	}
	cancelNormalize()

	settingsCtx, cancelSettings := context.WithTimeout(refreshCtx, freeProxyRefreshGlobalTimeout)
	regionDemand, demandErr := store.GetFreeProxyRegionDemandContext(settingsCtx)
	minActive, minErr := settingIntContext(settingsCtx, store, "free_proxy_min_active_per_region", 25)
	readyTarget, readyErr := settingIntContext(settingsCtx, store, "free_proxy_ready_target_active_region", 50)
	reserveTarget, reserveErr := settingIntContext(settingsCtx, store, "free_proxy_reserve_target_active_region", 50)
	idleTarget, idleErr := settingIntContext(settingsCtx, store, "free_proxy_idle_region_target", 10)
	cancelSettings()

	keepRegionOnFailure := func(region string, state string, mature int, reason string) {
		if tracker.regionFresh(region, freeProxyRefreshNow()) && freeProxyPools.Manager(region).Count() > 0 {
			return
		}
		freeProxyPools.Publish(region, "", state, mature, reason, 0)
		tracker.forgetRegion(region)
	}
	// Unreadable demand or thresholds would silently fall back to defaults that
	// differ from the operator's configuration, shrinking or throttling healthy
	// regions, so the last validated pools are kept instead.
	if settingsErr := errors.Join(demandErr, minErr, readyErr, reserveErr, idleErr); settingsErr != nil {
		log.Printf("free proxy serving thresholds unavailable; keeping last validated pools: %v", settingsErr)
		for _, region := range regions {
			keepRegionOnFailure(region, "recovering", 0, "thresholds_unavailable")
		}
		return
	}
	for _, region := range regions {
		if refreshCtx.Err() != nil {
			log.Printf("free proxy refresh deadline reached before %s; keeping its last validated pool", region)
			keepRegionOnFailure(region, "recovering", 0, "refresh_deadline")
			continue
		}
		regionCtx, cancelRegion := context.WithTimeout(refreshCtx, freeProxyRefreshRegionTimeout)
		refreshFreeProxyRegion(regionCtx, store, freeProxyPools, region, regionDemand[region] > 0,
			minActive, readyTarget, reserveTarget, idleTarget, keepRegionOnFailure)
		cancelRegion()
	}
}

func refreshFreeProxyRegion(
	refreshCtx context.Context,
	store *database.Store,
	freeProxyPools *proxy.RegionPools,
	region string,
	hasDemand bool,
	minActive int,
	readyTarget int,
	reserveTarget int,
	idleTarget int,
	keepRegionOnFailure func(region string, state string, mature int, reason string),
) {
	activeCount, err := store.CountActiveFreeProxiesContext(refreshCtx, region)
	if err != nil {
		log.Printf("free proxy active count failed for %s: %v", region, err)
		keepRegionOnFailure(region, "recovering", 0, "active_count_unavailable")
		return
	}

	previous := freeProxyPools.Snapshot(region)
	if previous.Version == 0 || previous.Reason == proxy.RegionInactiveReason {
		// A region that was never published, or that returns after its last
		// free monitor paused, resumes from the persisted serving state.
		previous = persistedFreeProxyServingSnapshot(refreshCtx, store, region)
	}
	serving, state, reason, readyObservations := freeProxyServingDecision(
		previous,
		activeCount,
		minActive,
	)
	if previous.State != state {
		log.Printf("free proxy serving state changed for %s: %s -> %s (mature %d, minimum %d, reason %s)",
			region, previous.State, state, activeCount, minActive, reason)
	}
	if !serving && state != "limited" {
		freeProxyPools.Publish(region, "", state, activeCount, reason, readyObservations)
		freeProxyRefreshState.forgetRegion(region)
		_ = publishFreeProxyRegionServingState(refreshCtx, store, region, state, activeCount, reason)
		return
	}

	poolLimit := max(1, idleTarget*2)
	if hasDemand {
		poolLimit = max(1, readyTarget+reserveTarget)
	}
	proxies, err := store.GetActiveFreeProxiesContext(refreshCtx, region, poolLimit)
	if err != nil {
		log.Printf("free proxy refresh failed for %s: %v", region, err)
		keepRegionOnFailure(region, "recovering", activeCount, "snapshot_query_failed")
		return
	}
	freeProxyPools.Publish(region, strings.Join(proxies, "\n"), state, activeCount, reason, readyObservations)
	if len(proxies) > 0 {
		freeProxyRefreshState.markRegion(region, freeProxyRefreshNow())
	} else {
		freeProxyRefreshState.forgetRegion(region)
	}
	_ = publishFreeProxyRegionServingState(refreshCtx, store, region, state, activeCount, reason)
}

func persistedFreeProxyServingSnapshot(ctx context.Context, store *database.Store, region string) proxy.PoolSnapshot {
	if store == nil {
		return proxy.PoolSnapshot{}
	}
	raw, ok, err := store.GetSettingValueContext(ctx, "free_proxy_serving_state:"+region)
	if err != nil || !ok {
		return proxy.PoolSnapshot{}
	}
	return parsePersistedFreeProxyServingSnapshot(raw)
}

func parsePersistedFreeProxyServingSnapshot(raw string) proxy.PoolSnapshot {
	var state struct {
		State   string `json:"state"`
		Serving bool   `json:"serving"`
	}
	if json.Unmarshal([]byte(raw), &state) != nil || !state.Serving || state.State != "ready" {
		return proxy.PoolSnapshot{}
	}
	return proxy.PoolSnapshot{State: "ready", ReadyObservations: 2}
}

const freeProxyValidationRevision = "catalog-marketplace-headers-v8"

func ensureFreeProxyValidationRevision(ctx context.Context, store *database.Store, regions []string) error {
	const settingKey = "free_proxy_validation_revision"
	current, ok, err := store.GetSettingValueContext(ctx, settingKey)
	if err != nil {
		return err
	}
	if ok && current == freeProxyValidationRevision {
		return nil
	}
	requeued, err := store.RequeueFreeProxyRegionalAccessFailuresContext(ctx, regions)
	if err != nil {
		return err
	}
	if err := store.SetSettingValueContext(ctx, settingKey, freeProxyValidationRevision); err != nil {
		return err
	}
	log.Printf("free proxy validation revision %s requeued %d regional access failures", freeProxyValidationRevision, requeued)
	return nil
}

func freeProxyServingDecision(previous proxy.PoolSnapshot, activeCount int, minActive int) (bool, string, string, int) {
	minimum := max(1, minActive)
	exitThreshold := max(1, (minimum*80+99)/100)
	readyObservations := previous.ReadyObservations
	serving := previous.State == "ready"
	reason := "below_minimum_mature"
	if serving {
		if activeCount < exitThreshold {
			serving = false
			readyObservations = 0
			reason = "below_hysteresis_floor"
		} else {
			readyObservations = max(2, readyObservations)
			reason = ""
		}
	} else if activeCount >= minimum {
		readyObservations++
		if readyObservations >= 2 {
			serving = true
			reason = ""
		} else {
			reason = "confirming_readiness"
		}
	} else {
		readyObservations = 0
	}

	state := "recovering"
	if activeCount == 0 && previous.Version == 0 {
		state = "building"
	}
	if serving {
		state = "ready"
	} else if activeCount > 0 {
		// Every published exit still passed independent validation. Insufficient
		// aggregate capacity requires admission control, not a region-wide stop.
		state = "limited"
	}
	return serving, state, reason, readyObservations
}

func publishFreeProxyRegionServingState(ctx context.Context, store *database.Store, region string, state string, mature int, reason string) error {
	payload, err := json.Marshal(map[string]any{
		"state": state, "serving": state == "ready", "mature": mature,
		"reason": reason, "updatedAt": time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return err
	}
	return store.SetSettingValueContext(ctx, "free_proxy_serving_state:"+region, string(payload))
}

func checkFreeProxies(ctx context.Context, store *database.Store) {
	if !freeProxyCheckRunning.CompareAndSwap(false, true) {
		return
	}
	defer freeProxyCheckRunning.Store(false)

	leaseCtx, cancelLease := context.WithTimeout(ctx, 5*time.Second)
	releaseLease, leaseAcquired, err := store.TryAcquireFreeProxyMaintainerLeaseContext(leaseCtx)
	cancelLease()
	if err != nil {
		log.Printf("free proxy maintainer lease failed: %v", err)
		return
	}
	if !leaseAcquired {
		return
	}
	defer releaseLease()

	cycleCtx, cancelCycle := context.WithTimeout(ctx, freeProxyCheckCycleTimeout)
	defer cancelCycle()

	enabled, err := store.FeatureGloballyEnabledContext(cycleCtx, "free_proxy_pool", "free_proxy_enabled", false)
	if err != nil {
		log.Printf("free proxy enabled setting load failed: %v", err)
		return
	}
	if !enabled {
		return
	}
	regions, err := freeProxyRegionsContext(cycleCtx, store)
	if err != nil {
		log.Printf("free proxy health region load failed: %v", err)
		return
	}
	regionDemand, err := store.GetFreeProxyRegionDemandContext(cycleCtx)
	if err != nil {
		log.Printf("free proxy region demand load failed: %v", err)
		return
	}
	requestedRPS, err := store.GetFreeProxyRegionRequestedRPSContext(cycleCtx)
	if err != nil {
		log.Printf("free proxy requested RPS load failed: %v", err)
		return
	}
	activeCandidateLimit, err := settingIntContext(cycleCtx, store, "free_proxy_candidate_limit_active_region", 10000)
	if err != nil {
		log.Printf("free proxy active candidate limit load failed: %v", err)
		return
	}
	idleCandidateLimit, err := settingIntContext(cycleCtx, store, "free_proxy_candidate_limit_idle_region", 5000)
	if err != nil {
		log.Printf("free proxy idle candidate limit load failed: %v", err)
		return
	}
	candidateLimits := make(map[string]int, len(regions))
	for _, region := range regions {
		candidateLimits[region] = idleCandidateLimit
		if regionDemand[region] > 0 {
			candidateLimits[region] = activeCandidateLimit
		}
	}
	if err := store.EnsureFreeProxyHealthRowsWithLimitsContext(cycleCtx, candidateLimits); err != nil {
		log.Printf("free proxy health row sync failed: %v", err)
		return
	}
	if err := ensureFreeProxyValidationRevision(cycleCtx, store, regions); err != nil {
		log.Printf("free proxy validation revision failed: %v", err)
		return
	}
	perRegionBatch, err := settingIntContext(cycleCtx, store, "FREE_PROXY_HEALTH_BATCH_PER_REGION", 100)
	if err != nil {
		log.Printf("free proxy health batch setting load failed: %v", err)
		return
	}
	bootstrapBatch, err := settingIntContext(cycleCtx, store, "FREE_PROXY_BOOTSTRAP_BATCH_PER_REGION", 600)
	if err != nil {
		log.Printf("free proxy bootstrap batch setting load failed: %v", err)
		return
	}
	idleTarget, err := settingIntContext(cycleCtx, store, "free_proxy_idle_region_target", 10)
	if err != nil {
		log.Printf("free proxy idle target setting load failed: %v", err)
		return
	}
	minimumReady, err := settingIntContext(cycleCtx, store, "free_proxy_min_active_per_region", 25)
	if err != nil {
		log.Printf("free proxy minimum capacity setting load failed: %v", err)
		return
	}
	readyTarget, err := settingIntContext(cycleCtx, store, "free_proxy_ready_target_active_region", 50)
	if err != nil {
		log.Printf("free proxy ready target setting load failed: %v", err)
		return
	}
	reserveTarget, err := settingIntContext(cycleCtx, store, "free_proxy_reserve_target_active_region", 50)
	if err != nil {
		log.Printf("free proxy reserve target setting load failed: %v", err)
		return
	}
	emergencyRecoveryEnabled, err := settingBoolContext(cycleCtx, store, "free_proxy_emergency_recovery_enabled", true)
	if err != nil {
		log.Printf("free proxy emergency recovery setting load failed: %v", err)
		return
	}
	if !emergencyRecoveryEnabled {
		reserveTarget = 0
	}
	threshold, err := settingIntContext(cycleCtx, store, "free_proxy_failure_threshold", 3)
	if err != nil {
		log.Printf("free proxy failure threshold setting load failed: %v", err)
		return
	}
	quarantineMinutes, err := settingIntContext(cycleCtx, store, "free_proxy_quarantine_minutes", 30)
	if err != nil {
		log.Printf("free proxy quarantine setting load failed: %v", err)
		return
	}
	maxLatencyMs, err := settingIntContext(cycleCtx, store, "free_proxy_max_latency_ms", 2500)
	if err != nil {
		log.Printf("free proxy max latency setting load failed: %v", err)
		return
	}
	validationTimeout := freeProxyValidationTimeout(maxLatencyMs)
	validationP95 := validationTimeout
	if measuredP95, p95Err := store.FreeProxyValidationP95Context(cycleCtx); p95Err == nil && measuredP95 > 0 {
		validationP95 = min(validationTimeout, max(100*time.Millisecond, measuredP95))
	}
	concurrency, err := settingIntContext(cycleCtx, store, "FREE_PROXY_HEALTH_CONCURRENCY", 64)
	if err != nil {
		log.Printf("free proxy health concurrency setting load failed: %v", err)
		return
	}
	if concurrency < 1 {
		concurrency = 1
	}
	perRegionConcurrency, err := settingIntContext(cycleCtx, store, "FREE_PROXY_HEALTH_PER_REGION_CONCURRENCY", 12)
	if err != nil {
		log.Printf("free proxy per-region concurrency setting load failed: %v", err)
		return
	}
	perRegionConcurrency = max(1, min(perRegionConcurrency, concurrency))

	remainingByRegion := make(map[string]int, len(regions))
	bootstrapByRegion := make(map[string]bool, len(regions))
	targetByRegion := make(map[string]int, len(regions))
	activeByRegion := make(map[string]int, len(regions))
	for _, region := range regions {
		target := idleTarget
		if regionDemand[region] > 0 {
			target = freeProxyTargetCapacity(requestedRPS[region])
			configuredTarget := max(50, readyTarget+reserveTarget)
			if !emergencyRecoveryEnabled {
				configuredTarget = max(50, readyTarget)
			}
			target = min(target, configuredTarget)
		}
		target = min(target, candidateLimits[region])
		targetByRegion[region] = target
		activeCount, err := store.CountActiveFreeProxiesContext(cycleCtx, region)
		if err != nil {
			log.Printf("free proxy active count failed for %s: %v", region, err)
			continue
		}
		activeByRegion[region] = activeCount
		if activeCount < target {
			remainingByRegion[region] = bootstrapBatch
			bootstrapByRegion[region] = true
		} else {
			remainingByRegion[region] = perRegionBatch
		}
	}

	maxValidationBudget := freeProxyValidationBudget(concurrency, validationP95)
	remainingByRegion = capFreeProxyRegionBudgets(
		remainingByRegion,
		targetByRegion,
		activeByRegion,
		requestedRPS,
		maxValidationBudget,
	)

	if value, ok, settingErr := store.GetSettingValueContext(
		cycleCtx,
		freeProxyDegradationKey,
	); settingErr == nil && ok && value == freeProxyEgressLimitedCode {
		freeProxyEgressLimited.Store(true)
	}

	totalBudget := 0
	for _, remaining := range remainingByRegion {
		totalBudget += remaining
	}
	protocolCounts := make(map[string]int)
	sourceCounts := make(map[string]int)
	regionCounts := make(map[string]int)
	log.Printf(
		"free proxy check started: cycle budget %d across %d regions (wave size %d, timeout %s)",
		totalBudget,
		len(regions),
		concurrency,
		validationTimeout,
	)
	total := freeProxyWaveStats{}
	errorCounts := make(map[string]int)
	stageCounts := make(map[string]int)
	startedAt := time.Now()
	publishFreeProxyMaintainerRuntime(
		cycleCtx,
		store,
		"running",
		startedAt,
		concurrency,
		perRegionConcurrency,
		perRegionBatch,
		bootstrapBatch,
		freeProxyWaveStats{},
	)
	regionCursor := 0
	waves := 0

	for cycleCtx.Err() == nil {
		usedRecoveryRegions := make([]string, 0, len(regions))
		usedKeepaliveRegions := make([]string, 0, len(regions))
		idleRegions := make([]string, 0, len(regions))
		for offset := 0; offset < len(regions); offset++ {
			region := regions[(regionCursor+offset)%len(regions)]
			if remainingByRegion[region] <= 0 {
				continue
			}

			activeCount, countErr := store.CountActiveFreeProxiesContext(cycleCtx, region)
			if countErr != nil {
				log.Printf("free proxy active count failed for %s: %v", region, countErr)
				remainingByRegion[region] = 0
				continue
			}
			if bootstrapByRegion[region] {
				if activeCount >= targetByRegion[region] {
					remainingByRegion[region] = 0
					continue
				}
			}

			switch freeProxyRegionWorkClassFor(
				activeCount,
				targetByRegion[region],
				minimumReady,
				regionDemand[region] > 0,
			) {
			case freeProxyRegionWorkRecovery:
				usedRecoveryRegions = append(usedRecoveryRegions, region)
			case freeProxyRegionWorkKeepalive:
				usedKeepaliveRegions = append(usedKeepaliveRegions, region)
			case freeProxyRegionWorkIdle:
				idleRegions = append(idleRegions, region)
			}
		}
		regionCursor = (regionCursor + 1) % max(1, len(regions))
		if len(usedRecoveryRegions)+len(usedKeepaliveRegions)+len(idleRegions) == 0 {
			break
		}

		recoverySlots, keepaliveSlots, idleSlots := freeProxyWaveSlotsForRegions(
			concurrency*freeProxyWaveDepth,
			perRegionConcurrency*freeProxyWaveDepth,
			[3][]string{usedRecoveryRegions, usedKeepaliveRegions, idleRegions},
		)
		regionBatches := make([][]database.FreeProxyCandidate, 0, 3)
		claimGroup := func(groupRegions []string, limit int, bootstrap bool) {
			if len(groupRegions) == 0 || limit <= 0 {
				return
			}
			groupBudget := 0
			regionLimits := make(map[string]int, len(groupRegions))
			for _, region := range groupRegions {
				groupBudget += remainingByRegion[region]
				regionLimits[region] = min(remainingByRegion[region], freeProxyRegionConcurrency(region, perRegionConcurrency*freeProxyWaveDepth, time.Now()))
			}
			limit = min(limit, groupBudget)
			candidates, claimErr := store.ClaimFreeProxiesDueForCheckWithRegionLimits(
				cycleCtx,
				groupRegions,
				limit,
				bootstrap,
				regionLimits,
			)
			if claimErr != nil {
				if cycleCtx.Err() != nil {
					return
				}
				log.Printf("free proxy health load failed for %v: %v", groupRegions, claimErr)
				for _, region := range groupRegions {
					remainingByRegion[region] = 0
				}
				return
			}
			if len(candidates) == 0 {
				for _, region := range groupRegions {
					remainingByRegion[region] = 0
				}
				return
			}
			for _, candidate := range candidates {
				remainingByRegion[candidate.Region] = max(
					0,
					remainingByRegion[candidate.Region]-1,
				)
			}
			regionBatches = append(regionBatches, candidates)
		}
		claimGroup(usedRecoveryRegions, recoverySlots, true)
		claimGroup(usedKeepaliveRegions, keepaliveSlots, false)
		claimGroup(idleRegions, idleSlots, true)

		candidates := interleaveFreeProxyCandidates(regionBatches)
		if len(candidates) == 0 {
			break
		}
		for _, candidate := range candidates {
			protocolCounts[candidate.Protocol]++
			sourceCounts[candidate.Source]++
			regionCounts[candidate.Region]++
		}

		wave := validateFreeProxyWave(
			cycleCtx,
			store,
			candidates,
			validationTimeout,
			maxLatencyMs,
			threshold,
			quarantineMinutes,
			perRegionConcurrency,
			concurrency,
		)
		waves++
		total.add(wave)
		mergeStringCounts(errorCounts, wave.ErrorCounts)
		mergeStringCounts(stageCounts, wave.StageCounts)
		updateFreeProxyEgressState(cycleCtx, store, wave)
		if wave.Canceled > 0 && cycleCtx.Err() != nil {
			break
		}
	}
	eventCtx, cancelEvents := context.WithTimeout(ctx, freeProxyWriteTimeout)
	for _, region := range regions {
		readyCount, countErr := store.CountActiveFreeProxiesContext(eventCtx, region)
		if countErr != nil {
			continue
		}
		if eventErr := store.SyncFreeProxyRegionMilestoneContext(eventCtx, region, readyCount); eventErr != nil {
			log.Printf("free proxy milestone sync failed for %s: %v", region, eventErr)
		}
	}
	cancelEvents()
	pruneCtx, cancelPrune := context.WithTimeout(ctx, freeProxyWriteTimeout)
	if pruned, pruneErr := store.PruneFreeProxyHealthContext(pruneCtx, 5000); pruneErr != nil {
		log.Printf("free proxy health prune failed: %v", pruneErr)
	} else if pruned > 0 {
		log.Printf("free proxy health pruned: %d stale rows", pruned)
		nowUnix := time.Now().Unix()
		lastVacuum := lastFreeProxyVacuumUnix.Load()
		if nowUnix-lastVacuum >= int64(time.Hour/time.Second) &&
			lastFreeProxyVacuumUnix.CompareAndSwap(lastVacuum, nowUnix) {
			vacuumCtx, cancelVacuum := context.WithTimeout(ctx, 45*time.Second)
			if vacuumErr := store.VacuumAnalyzeFreeProxyHealthContext(vacuumCtx); vacuumErr != nil {
				log.Printf("free proxy health vacuum analyze failed: %v", vacuumErr)
			}
			cancelVacuum()
		}
	}
	cancelPrune()
	publishFreeProxyMaintainerRuntime(
		ctx,
		store,
		"complete",
		startedAt,
		concurrency,
		perRegionConcurrency,
		perRegionBatch,
		bootstrapBatch,
		total,
	)

	log.Printf(
		"free proxy check completed: %d waves, %d checked, %d passed, %d failed, %d canceled, %d persistence failures in %s (errors %v, stages %v, protocols %v, sources %v, regions %v)",
		waves,
		total.Checked,
		total.Passed,
		total.Failed,
		total.Canceled,
		total.PersistenceFailed,
		time.Since(startedAt).Round(time.Second),
		errorCounts,
		stageCounts,
		protocolCounts,
		sourceCounts,
		regionCounts,
	)
}

func freeProxyTargetCapacity(requestedRPS float64) int {
	target := int(math.Ceil(requestedRPS / 0.5 * 1.25))
	return max(50, min(100, target))
}

func freeProxyValidationBudget(concurrency int, validationP95 time.Duration) int {
	if concurrency < 1 {
		concurrency = 1
	}
	if validationP95 < 100*time.Millisecond {
		validationP95 = 100 * time.Millisecond
	}
	return max(concurrency, int(float64(concurrency)*float64(freeProxyCheckCycleTimeout)/float64(validationP95)))
}

func capFreeProxyRegionBudgets(
	requested map[string]int,
	targets map[string]int,
	active map[string]int,
	rps map[string]float64,
	limit int,
) map[string]int {
	result := make(map[string]int, len(requested))
	totalRequested := 0
	for _, count := range requested {
		totalRequested += count
	}
	if totalRequested <= limit {
		for region, count := range requested {
			result[region] = count
		}
		return result
	}
	weights := make(map[string]float64, len(requested))
	totalWeight := 0.0
	for region, count := range requested {
		if count <= 0 {
			continue
		}
		target := max(1, targets[region])
		deficit := max(0, target-active[region])
		weight := math.Max(0.1, rps[region]) * (1 + float64(deficit)/float64(target))
		weights[region] = weight
		totalWeight += weight
	}
	remaining := limit
	for region, weight := range weights {
		share := max(1, int(math.Floor(float64(limit)*weight/totalWeight)))
		share = min(share, requested[region])
		result[region] = share
		remaining -= share
	}
	for remaining > 0 {
		progress := false
		for region, count := range requested {
			if remaining == 0 {
				break
			}
			if result[region] < count {
				result[region]++
				remaining--
				progress = true
			}
		}
		if !progress {
			break
		}
	}
	return result
}

func publishFreeProxyMaintainerRuntime(
	ctx context.Context,
	store *database.Store,
	status string,
	startedAt time.Time,
	concurrency int,
	perRegionConcurrency int,
	perRegionBatch int,
	bootstrapBatch int,
	stats freeProxyWaveStats,
) {
	writeCtx, cancel := context.WithTimeout(ctx, freeProxyWriteTimeout)
	defer cancel()
	value := fmt.Sprintf(
		`{"status":%q,"heartbeatAt":%q,"startedAt":%q,"concurrency":%d,"perRegionConcurrency":%d,"batchPerRegion":%d,"bootstrapBatchPerRegion":%d,"checked":%d,"passed":%d,"failed":%d,"canceled":%d,"durationMs":%d}`,
		status,
		time.Now().UTC().Format(time.RFC3339),
		startedAt.UTC().Format(time.RFC3339),
		concurrency,
		perRegionConcurrency,
		perRegionBatch,
		bootstrapBatch,
		stats.Checked,
		stats.Passed,
		stats.Failed,
		stats.Canceled,
		time.Since(startedAt).Milliseconds(),
	)
	if err := store.SetSettingValueContext(
		writeCtx,
		"free_proxy_maintainer_runtime",
		value,
	); err != nil && ctx.Err() == nil {
		log.Printf("free proxy maintainer runtime publish failed: %v", err)
	}
}

func freeProxyWaveGroupSlots(
	maximumSlots int,
	recoveryRegionCount int,
	maintenanceRegionCount int,
) (recoverySlots int, maintenanceSlots int) {
	if maximumSlots <= 0 {
		return 0, 0
	}
	if recoveryRegionCount <= 0 {
		return 0, maximumSlots
	}
	if maintenanceRegionCount <= 0 {
		return maximumSlots, 0
	}
	totalRegions := recoveryRegionCount + maintenanceRegionCount
	recoverySlots = max(1, maximumSlots*recoveryRegionCount/totalRegions)
	maintenanceSlots = maximumSlots - recoverySlots
	if maintenanceSlots == 0 {
		maintenanceSlots = 1
		recoverySlots--
	}
	return recoverySlots, maintenanceSlots
}

type freeProxyRegionWorkClass uint8

const (
	freeProxyRegionWorkRecovery freeProxyRegionWorkClass = iota
	freeProxyRegionWorkKeepalive
	freeProxyRegionWorkIdle
)

// Recovery capacity goes to used regions below serving readiness. Refilling a
// running pool's reserve has lower priority. Unused configured regions retain
// the background lane even when cold, so they cannot crowd out live monitors.
func freeProxyRegionWorkClassFor(activeCount int, target int, minimum int, used bool) freeProxyRegionWorkClass {
	if !used {
		return freeProxyRegionWorkIdle
	}
	if activeCount < max(1, min(target, minimum)) {
		return freeProxyRegionWorkRecovery
	}
	return freeProxyRegionWorkKeepalive
}

// Cap claims at the slots each region can actually use. Otherwise a single
// recovering region receives most of a wave, queues behind its semaphore, and
// holds the entire wave while the working regions' validators sit idle.
func freeProxyWaveSlotsForRegions(maximumSlots int, perRegionConcurrency int, groups [3][]string) (int, int, int) {
	r, k, i := freeProxyWaveClassSlots(maximumSlots, len(groups[0]), len(groups[1]), len(groups[2]))
	allocations := [3]int{r, k, i}
	capacities := [3]int{}
	now := time.Now()
	remaining := maximumSlots
	for class, regions := range groups {
		for _, region := range regions {
			capacities[class] += freeProxyRegionConcurrency(region, perRegionConcurrency, now)
		}
		allocations[class] = min(allocations[class], capacities[class])
		remaining -= allocations[class]
	}
	for remaining > 0 {
		progress := false
		for class := range allocations {
			if remaining > 0 && allocations[class] < capacities[class] {
				allocations[class]++
				remaining--
				progress = true
			}
		}
		if !progress {
			break
		}
	}
	return allocations[0], allocations[1], allocations[2]
}

func freeProxyWaveClassSlots(
	maximumSlots int,
	usedRecoveryRegionCount int,
	usedKeepaliveRegionCount int,
	idleRegionCount int,
) (recoverySlots int, keepaliveSlots int, idleSlots int) {
	if maximumSlots <= 0 {
		return 0, 0, 0
	}
	counts := []int{usedRecoveryRegionCount, usedKeepaliveRegionCount, idleRegionCount}
	weights := []int{75, 15, 10}
	allocations := make([]int, len(counts))
	activeWeight := 0
	activeGroups := 0
	for index, count := range counts {
		if count > 0 {
			activeWeight += weights[index]
			activeGroups++
		}
	}
	if activeGroups == 0 {
		return 0, 0, 0
	}
	if maximumSlots < activeGroups {
		for index, count := range counts {
			if count > 0 && maximumSlots > 0 {
				allocations[index]++
				maximumSlots--
			}
		}
		return allocations[0], allocations[1], allocations[2]
	}

	remaining := maximumSlots
	for index, count := range counts {
		if count == 0 {
			continue
		}
		allocations[index] = max(1, maximumSlots*weights[index]/activeWeight)
		remaining -= allocations[index]
	}
	for remaining > 0 {
		for index := len(counts) - 1; index >= 0; index-- {
			count := counts[index]
			if count == 0 || remaining == 0 {
				continue
			}
			allocations[index]++
			remaining--
		}
	}
	for remaining < 0 {
		for index := len(allocations) - 1; index >= 0 && remaining < 0; index-- {
			if allocations[index] > 1 {
				allocations[index]--
				remaining++
			}
		}
	}
	return allocations[0], allocations[1], allocations[2]
}

type freeProxyWaveStats struct {
	Checked                 int
	Passed                  int
	Failed                  int
	Canceled                int
	PersistenceFailed       int
	WarmupTransportFailures int
	ErrorCounts             map[string]int
	StageCounts             map[string]int
}

type freeProxyValidator func(
	context.Context,
	string,
	string,
	int,
) (scraper.FreeProxyValidationResult, error)

type freeProxyValidationOutcome struct {
	passed                 bool
	failed                 bool
	canceled               bool
	persistenceFailed      bool
	warmupTransportFailure bool
	errorCode              string
	stage                  string
}

func observeFreeProxyRegionRate(region string, source string, errorCode string, now time.Time) {
	freeProxyRegionRates.Lock()
	defer freeProxyRegionRates.Unlock()
	state := freeProxyRegionRates.regions[region]
	if state == nil {
		state = &freeProxyRegionRateState{
			windowStarted: now,
			errorCounts:   make(map[string]int),
			errorSources:  make(map[string]map[string]bool),
		}
		freeProxyRegionRates.regions[region] = state
	}
	if state.errorCounts == nil {
		state.errorCounts = make(map[string]int)
	}
	if state.errorSources == nil {
		state.errorSources = make(map[string]map[string]bool)
	}

	if state.hardCircuitUntil.After(now) {
		if errorCode == "" {
			state.hardRecoverySuccesses++
			if state.hardRecoverySuccesses >= 3 {
				state.hardCircuitUntil = time.Time{}
				state.hardRecoverySuccesses = 0
				log.Printf("free proxy regional circuit recovered for %s after three successful probes", region)
			}
		} else {
			state.hardRecoverySuccesses = 0
		}
	}

	if now.Sub(state.windowStarted) >= 5*time.Minute {
		if state.checked > 0 && state.rateLimited*100 > state.checked*20 {
			state.throttleUntil = now.Add(10 * time.Minute)
			state.recoveryUntil = now.Add(15 * time.Minute)
			log.Printf(
				"free proxy validation throttled for %s: %d/%d checks returned 429",
				region,
				state.rateLimited,
				state.checked,
			)
		}
		dominantCode, dominantCount, dominantSources := "", 0, 0
		for code, count := range state.errorCounts {
			if count > dominantCount {
				dominantCode = code
				dominantCount = count
				dominantSources = len(state.errorSources[code])
			}
		}
		if state.checked >= 50 && dominantCount*100 >= state.checked*95 && dominantSources >= 3 {
			state.hardCircuitUntil = now.Add(10 * time.Minute)
			state.hardRecoverySuccesses = 0
			log.Printf(
				"free proxy regional circuit opened for %s: %d/%d %s failures across %d sources",
				region, dominantCount, state.checked, dominantCode, dominantSources,
			)
		}
		state.windowStarted = now
		state.checked = 0
		state.rateLimited = 0
		state.errorCounts = make(map[string]int)
		state.errorSources = make(map[string]map[string]bool)
	}
	state.checked++
	if errorCode == "vinted_429" {
		state.rateLimited++
	}
	if errorCode != "" {
		state.errorCounts[errorCode]++
		if state.errorSources[errorCode] == nil {
			state.errorSources[errorCode] = make(map[string]bool)
		}
		if source != "" {
			state.errorSources[errorCode][source] = true
		}
	}
}

func freeProxyRegionConcurrency(region string, configured int, now time.Time) int {
	configured = max(1, configured)
	freeProxyRegionRates.Lock()
	defer freeProxyRegionRates.Unlock()
	state := freeProxyRegionRates.regions[region]
	if state == nil {
		return configured
	}
	if state.hardCircuitUntil.After(now) {
		return min(configured, 2)
	}
	return freeProxyAdaptiveRegionConcurrency(
		configured,
		now,
		state.throttleUntil,
		state.recoveryUntil,
	)
}

func freeProxyAdaptiveRegionConcurrency(
	configured int,
	now time.Time,
	throttleUntil time.Time,
	recoveryUntil time.Time,
) int {
	configured = max(1, configured)
	if now.Before(throttleUntil) {
		return max(1, configured/2)
	}
	if now.Before(recoveryUntil) {
		return max(1, (configured*3+3)/4)
	}
	return configured
}

func (stats *freeProxyWaveStats) add(other freeProxyWaveStats) {
	stats.Checked += other.Checked
	stats.Passed += other.Passed
	stats.Failed += other.Failed
	stats.Canceled += other.Canceled
	stats.PersistenceFailed += other.PersistenceFailed
	stats.WarmupTransportFailures += other.WarmupTransportFailures
}

func validateFreeProxyWave(
	ctx context.Context,
	store *database.Store,
	candidates []database.FreeProxyCandidate,
	validationTimeout time.Duration,
	maxLatencyMs int,
	failureThreshold int,
	quarantineMinutes int,
	perRegionConcurrency int,
	concurrency int,
) freeProxyWaveStats {
	return validateFreeProxyWaveWithValidator(
		ctx,
		store,
		candidates,
		validationTimeout,
		maxLatencyMs,
		failureThreshold,
		quarantineMinutes,
		perRegionConcurrency,
		concurrency,
		scraper.ValidateFreeProxy,
	)
}

type freeProxyValidationStore interface {
	RecordFreeProxySuccessContext(context.Context, string, string, int) error
	RecordFreeProxyFailureStageContext(context.Context, string, string, int, string, string, string, int, int) error
	RecordFreeProxyInfrastructureFailureContext(context.Context, string, string, int, string, string, string) error
	ReleaseFreeProxyCheckClaimsContext(context.Context, []database.FreeProxyCandidate) error
}

func validateFreeProxyWaveWithValidator(
	ctx context.Context,
	store freeProxyValidationStore,
	candidates []database.FreeProxyCandidate,
	validationTimeout time.Duration,
	maxLatencyMs int,
	failureThreshold int,
	quarantineMinutes int,
	perRegionConcurrency int,
	concurrency int,
	validator freeProxyValidator,
) (stats freeProxyWaveStats) {
	stats = freeProxyWaveStats{
		ErrorCounts: make(map[string]int),
		StageCounts: make(map[string]int),
	}
	defer func() {
		if store == nil {
			return
		}
		// Outcome writes clear their own claims. Anything still owned by this
		// wave was canceled or could not be persisted; do not strand it behind
		// the six-minute lease and ten-minute regional scheduling hold.
		cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancelCleanup()
		if err := store.ReleaseFreeProxyCheckClaimsContext(cleanupCtx, candidates); err != nil {
			stats.PersistenceFailed++
			log.Printf("free proxy validation claim cleanup failed: %v", err)
		}
	}()
	results := make(chan freeProxyValidationOutcome, len(candidates))
	errorCounts := make(map[string]int)
	stageCounts := make(map[string]int)
	if perRegionConcurrency < 1 {
		perRegionConcurrency = 1
	}
	regionSlots := make(map[string]chan struct{})
	now := time.Now()
	for _, candidate := range candidates {
		if _, exists := regionSlots[candidate.Region]; !exists {
			regionSlots[candidate.Region] = make(
				chan struct{},
				freeProxyRegionConcurrency(candidate.Region, perRegionConcurrency, now),
			)
		}
	}

	waveSlots := make(chan struct{}, max(1, concurrency))
	launched := 0
	for _, candidate := range candidates {
		candidate := candidate
		if ctx.Err() != nil {
			stats.Canceled++
			continue
		}
		launched++
		go func() {
			outcome := freeProxyValidationOutcome{}
			defer func() { results <- outcome }()
			regionSlot := regionSlots[candidate.Region]
			select {
			case regionSlot <- struct{}{}:
				defer func() { <-regionSlot }()
			case <-ctx.Done():
				outcome.canceled = true
				return
			}
			select {
			case waveSlots <- struct{}{}:
				defer func() { <-waveSlots }()
			case <-ctx.Done():
				outcome.canceled = true
				return
			}
			validationCtx, cancelValidation := context.WithTimeout(ctx, validationTimeout)
			result, err := validator(
				validationCtx,
				candidate.ProxyURL,
				candidate.Region,
				maxLatencyMs,
			)
			cancelValidation()
			if ctx.Err() != nil {
				outcome.canceled = true
				return
			}
			observeFreeProxyRegionRate(candidate.Region, candidate.Source, result.ErrorCode, time.Now())

			stage := string(result.Stage)
			if stage == "" {
				stage = "unknown"
			}
			outcome.stage = stage

			writeCtx, cancelWrite := context.WithTimeout(ctx, freeProxyWriteTimeout)
			defer cancelWrite()
			if err != nil {
				outcome.failed = true
				warmupTransportFailure := isWarmupTransportFailure(
					result.ErrorCode,
					result.Stage,
				)
				outcome.warmupTransportFailure = warmupTransportFailure
				outcome.errorCode = result.ErrorCode
				var writeErr error
				if candidate.Proven && warmupTransportFailure && freeProxyEgressLimited.Load() {
					writeErr = store.RecordFreeProxyInfrastructureFailureContext(
						writeCtx,
						candidate.ProxyURL,
						candidate.Region,
						result.StatusCode,
						err.Error(),
						result.ErrorCode,
						string(result.Stage),
					)
				} else {
					writeErr = store.RecordFreeProxyFailureStageContext(
						writeCtx,
						candidate.ProxyURL,
						candidate.Region,
						result.StatusCode,
						err.Error(),
						result.ErrorCode,
						string(result.Stage),
						failureThreshold,
						quarantineMinutes,
					)
				}
				if writeErr != nil {
					outcome.persistenceFailed = true
				}
				return
			}
			outcome.passed = true
			if writeErr := store.RecordFreeProxySuccessContext(
				writeCtx,
				candidate.ProxyURL,
				candidate.Region,
				result.LatencyMs,
			); writeErr != nil {
				outcome.persistenceFailed = true
			}
		}()
	}

	for received := 0; received < launched; received++ {
		select {
		case outcome := <-results:
			if outcome.passed {
				stats.Passed++
			}
			if outcome.failed {
				stats.Failed++
			}
			if outcome.canceled {
				stats.Canceled++
			}
			if outcome.persistenceFailed {
				stats.PersistenceFailed++
			}
			if outcome.warmupTransportFailure {
				stats.WarmupTransportFailures++
			}
			if outcome.errorCode != "" {
				errorCounts[outcome.errorCode]++
			}
			if outcome.stage != "" {
				stageCounts[outcome.stage]++
			}
		case <-ctx.Done():
			stats.Canceled += launched - received
			stats.Checked = stats.Passed + stats.Failed
			stats.ErrorCounts = errorCounts
			stats.StageCounts = stageCounts
			return stats
		}
	}

	stats.Checked = stats.Passed + stats.Failed
	stats.ErrorCounts = errorCounts
	stats.StageCounts = stageCounts
	return stats
}

func isWarmupTransportFailure(
	errorCode string,
	stage scraper.FreeProxyValidationStage,
) bool {
	if stage != scraper.FreeProxyValidationStageWarmup {
		return false
	}
	switch errorCode {
	case "connect", "timeout", "tls", "proxy_handshake", "transport":
		return true
	default:
		return false
	}
}

func mergeStringCounts(target map[string]int, source map[string]int) {
	for key, count := range source {
		target[key] += count
	}
}

func updateFreeProxyEgressState(
	ctx context.Context,
	store *database.Store,
	wave freeProxyWaveStats,
) {
	if ctx.Err() != nil {
		return
	}
	limited, err := store.FreeProxyEgressLimitedContext(ctx)
	if err != nil {
		log.Printf("free proxy egress health evaluation failed: %v", err)
		return
	}
	if limited {
		alreadyLimited := freeProxyEgressLimited.Swap(true)
		freeProxyEgressRecoveryWaves.Store(0)
		if !alreadyLimited {
			if err := store.SetSettingValueContext(
				ctx,
				freeProxyDegradationKey,
				freeProxyEgressLimitedCode,
			); err != nil {
				log.Printf("free proxy degradation state update failed: %v", err)
			}
		}
		return
	}
	if !freeProxyEgressLimited.Load() || wave.Checked == 0 {
		return
	}

	if !freeProxyWaveShowsEgressRecovery(wave) {
		freeProxyEgressRecoveryWaves.Store(0)
		return
	}
	if freeProxyEgressRecoveryWaves.Add(1) < 3 {
		return
	}
	if err := store.SetSettingValueContext(ctx, freeProxyDegradationKey, ""); err != nil {
		log.Printf("free proxy degradation state clear failed: %v", err)
		return
	}
	freeProxyEgressLimited.Store(false)
	freeProxyEgressRecoveryWaves.Store(0)
}

func freeProxyWaveShowsEgressRecovery(wave freeProxyWaveStats) bool {
	if wave.Checked <= 0 {
		return false
	}
	return wave.Passed*100 > wave.Checked*2 ||
		wave.WarmupTransportFailures*100 < wave.Checked*60
}

func freeProxyValidationTimeout(maxLatencyMs int) time.Duration {
	if maxLatencyMs <= 0 {
		maxLatencyMs = 2500
	}
	requestBudget := time.Duration(maxLatencyMs) * time.Millisecond
	requestBudget = max(500*time.Millisecond, min(requestBudget, 5*time.Second))
	warmupBudget := min(2*requestBudget, 8*time.Second)
	timeout := warmupBudget + requestBudget + 1500*time.Millisecond
	return max(4*time.Second, min(timeout, 15*time.Second))
}

func interleaveFreeProxyCandidates(batches [][]database.FreeProxyCandidate) []database.FreeProxyCandidate {
	total := 0
	maxBatchSize := 0
	for _, batch := range batches {
		total += len(batch)
		if len(batch) > maxBatchSize {
			maxBatchSize = len(batch)
		}
	}

	candidates := make([]database.FreeProxyCandidate, 0, total)
	for index := 0; index < maxBatchSize; index++ {
		for _, batch := range batches {
			if index < len(batch) {
				candidates = append(candidates, batch[index])
			}
		}
	}
	return candidates
}

func importFreeProxies(ctx context.Context, store *database.Store) {
	if !freeProxyImportRunning.CompareAndSwap(false, true) {
		return
	}
	defer freeProxyImportRunning.Store(false)

	importCtx, cancelImport := context.WithTimeout(ctx, freeProxyImportTimeout)
	defer cancelImport()

	enabled, err := store.FeatureGloballyEnabledContext(importCtx, "free_proxy_pool", "free_proxy_enabled", false)
	if err != nil {
		log.Printf("free proxy import enabled setting failed: %v", err)
		return
	}
	autoImportEnabled, err := settingBoolContext(importCtx, store, "free_proxy_auto_import_enabled", false)
	if err != nil {
		log.Printf("free proxy auto import setting failed: %v", err)
		return
	}
	if !enabled || !autoImportEnabled {
		return
	}
	importURL, ok, err := store.GetSettingValueContext(importCtx, "free_proxy_import_url")
	if err != nil {
		log.Printf("free proxy import setting failed: %v", err)
		return
	}
	if !ok || strings.TrimSpace(importURL) == "" {
		importURL = "https://raw.githubusercontent.com/iplocate/free-proxy-list/main/all-proxies.txt"
	}

	maxImport, err := settingIntContext(importCtx, store, "free_proxy_inventory_limit", 30000)
	if err != nil {
		log.Printf("free proxy max import setting failed: %v", err)
		return
	}
	importURLs := freeProxyImportURLsContext(importCtx, store, importURL)
	if len(importURLs) == 0 {
		return
	}
	type sourceDownload struct {
		index int
		url   string
		body  []byte
		err   error
	}
	downloadJobs := make(chan sourceDownload)
	downloadResults := make(chan sourceDownload, len(importURLs))
	var downloadWG sync.WaitGroup
	for workerIndex := 0; workerIndex < min(4, len(importURLs)); workerIndex++ {
		downloadWG.Add(1)
		go func() {
			defer downloadWG.Done()
			for job := range downloadJobs {
				sourceCtx, cancelSource := context.WithTimeout(importCtx, freeProxySourceTimeout)
				job.body, job.err = fetchFreeProxyList(sourceCtx, job.url)
				cancelSource()
				downloadResults <- job
			}
		}()
	}
	go func() {
		defer close(downloadJobs)
		for index, sourceURL := range importURLs {
			select {
			case downloadJobs <- sourceDownload{index: index, url: sourceURL}:
			case <-importCtx.Done():
				return
			}
		}
	}()
	go func() {
		downloadWG.Wait()
		close(downloadResults)
	}()

	downloads := make([]sourceDownload, len(importURLs))
	downloaded := make([]bool, len(importURLs))
	for result := range downloadResults {
		downloads[result.index] = result
		downloaded[result.index] = true
	}

	sourceCandidates := make([][]freeProxyImportCandidate, 0, len(importURLs))
	refreshedSourceSet := make(map[string]bool)
	allSeenProxyURLs := make(map[string]bool)
	for index, sourceURL := range importURLs {
		if !downloaded[index] {
			continue
		}
		download := downloads[index]
		if download.err != nil {
			log.Printf("free proxy import skipped %s: %v", sourceURL, download.err)
			continue
		}
		source := freeProxySourceContext(importCtx, store, sourceURL)
		refreshedSourceSet[source] = true
		defaultScheme := defaultSchemeForImportURL(sourceURL)
		candidates := make([]freeProxyImportCandidate, 0)
		seenSourceProxies := make(map[string]bool)
		for _, line := range strings.Split(string(download.body), "\n") {
			proxyURL, protocol, host, port, ok := normalizeFreeProxyLine(line, defaultScheme)
			if !ok || seenSourceProxies[proxyURL] {
				continue
			}
			seenSourceProxies[proxyURL] = true
			allSeenProxyURLs[proxyURL] = true
			candidates = append(candidates, freeProxyImportCandidate{
				ProxyURL: proxyURL,
				Protocol: protocol,
				Host:     host,
				Port:     port,
				Source:   source,
				Sources:  []string{source},
			})
		}
		log.Printf("free proxy import source %s yielded %d candidates", source, len(candidates))
		sourceCandidates = append(sourceCandidates, candidates)
	}

	canonicalInventory, pruned, err := prepareFreeProxyImportInventory(importCtx, store, allSeenProxyURLs)
	if err != nil {
		log.Printf("free proxy import inventory preparation failed: %v", err)
		return
	}
	if pruned > 0 {
		log.Printf("free proxy import reclaimed %d stale candidates before selection", pruned)
	}
	selectedCandidates, newCandidates := selectFreeProxyImportCandidates(
		sourceCandidates,
		canonicalInventory,
		maxImport,
	)

	processed, err := store.UpsertFreeProxiesContext(importCtx, selectedCandidates)
	if err != nil {
		log.Printf("free proxy batch import failed after %d candidates: %v", processed, err)
		return
	}
	refreshedSources := make([]string, 0, len(refreshedSourceSet))
	for source := range refreshedSourceSet {
		refreshedSources = append(refreshedSources, source)
	}
	sort.Strings(refreshedSources)
	currentMemberships := currentFreeProxySourceMemberships(sourceCandidates, canonicalInventory)
	if err := store.RefreshFreeProxySourcesContext(importCtx, refreshedSources, currentMemberships); err != nil {
		log.Printf("free proxy source membership refresh failed: %v", err)
		return
	}
	if processed > 0 {
		log.Printf(
			"free proxy import refreshed %d candidates (%d new, %d retained, %d stale removed) from %d available sources",
			processed,
			newCandidates,
			processed-newCandidates,
			pruned,
			len(sourceCandidates),
		)
	}
}

func selectFreeProxyImportCandidates(
	sources [][]freeProxyImportCandidate,
	inventory map[string]database.FreeProxyInventoryRecord,
	maxPoolSize int,
) ([]database.FreeProxyRecord, int) {
	return selectFreeProxyImportCandidatesAt(sources, inventory, maxPoolSize, time.Now())
}

// selectFreeProxyImportCandidatesAt is the deterministic form of
// selectFreeProxyImportCandidates. rotationNow drives the hourly
// untested-candidate rotation bucket, so tests can pin it to a fixed instant
// instead of depending on the wall clock.
func selectFreeProxyImportCandidatesAt(
	sources [][]freeProxyImportCandidate,
	inventory map[string]database.FreeProxyInventoryRecord,
	maxPoolSize int,
	rotationNow time.Time,
) ([]database.FreeProxyRecord, int) {
	if maxPoolSize <= 0 {
		return nil, 0
	}

	allSourcesByProxy := make(map[string][]string)
	prioritizedSources := make([][]freeProxyImportCandidate, len(sources))
	for sourceIndex, source := range sources {
		prioritizedSources[sourceIndex] = append([]freeProxyImportCandidate(nil), source...)
		for _, candidate := range source {
			for _, sourceName := range append(candidate.Sources, candidate.Source) {
				if sourceName == "" || containsString(allSourcesByProxy[candidate.ProxyURL], sourceName) {
					continue
				}
				allSourcesByProxy[candidate.ProxyURL] = append(allSourcesByProxy[candidate.ProxyURL], sourceName)
			}
		}
		sort.SliceStable(prioritizedSources[sourceIndex], func(left int, right int) bool {
			leftPriority := freeProxyImportPriority(
				prioritizedSources[sourceIndex][left].ProxyURL,
				inventory,
			)
			rightPriority := freeProxyImportPriority(
				prioritizedSources[sourceIndex][right].ProxyURL,
				inventory,
			)
			if leftPriority != rightPriority {
				return leftPriority < rightPriority
			}
			if leftPriority >= 2 {
				leftRotation := freeProxyImportRotationScore(prioritizedSources[sourceIndex][left].ProxyURL, rotationNow)
				rightRotation := freeProxyImportRotationScore(prioritizedSources[sourceIndex][right].ProxyURL, rotationNow)
				if leftRotation != rightRotation {
					return leftRotation < rightRotation
				}
			}
			return prioritizedSources[sourceIndex][left].ProxyURL <
				prioritizedSources[sourceIndex][right].ProxyURL
		})
	}

	availableCandidates := 0
	for _, source := range prioritizedSources {
		availableCandidates += len(source)
	}
	orderedCandidates := interleaveFreeProxyImportCandidates(prioritizedSources, availableCandidates)
	selectedCandidates := make([]database.FreeProxyRecord, 0, maxPoolSize)
	newCandidates := 0

	for _, candidate := range orderedCandidates {
		if len(selectedCandidates) >= maxPoolSize {
			break
		}
		stored, exists := inventory[candidate.ProxyURL]
		proxyURL := candidate.ProxyURL
		if exists {
			proxyURL = stored.ProxyURL
		} else {
			if len(inventory) >= maxPoolSize {
				continue
			}
			newCandidates++
			inventory[candidate.ProxyURL] = database.FreeProxyInventoryRecord{ProxyURL: candidate.ProxyURL}
		}

		selectedCandidates = append(selectedCandidates, database.FreeProxyRecord{
			ProxyURL: proxyURL,
			Protocol: candidate.Protocol,
			Host:     candidate.Host,
			Port:     candidate.Port,
			Source:   candidate.Source,
			Sources:  allSourcesByProxy[candidate.ProxyURL],
		})
	}

	return selectedCandidates, newCandidates
}

func currentFreeProxySourceMemberships(
	sources [][]freeProxyImportCandidate,
	inventory map[string]database.FreeProxyInventoryRecord,
) []database.FreeProxyRecord {
	recordsByURL := make(map[string]database.FreeProxyRecord)
	for _, sourceCandidates := range sources {
		for _, candidate := range sourceCandidates {
			stored, exists := inventory[candidate.ProxyURL]
			if !exists {
				continue
			}
			record, exists := recordsByURL[stored.ProxyURL]
			if !exists {
				record = database.FreeProxyRecord{
					ProxyURL: stored.ProxyURL,
					Protocol: candidate.Protocol,
					Host:     candidate.Host,
					Port:     candidate.Port,
					Source:   candidate.Source,
				}
			}
			for _, sourceName := range append(candidate.Sources, candidate.Source) {
				if sourceName == "" || containsString(record.Sources, sourceName) {
					continue
				}
				record.Sources = append(record.Sources, sourceName)
			}
			recordsByURL[stored.ProxyURL] = record
		}
	}
	records := make([]database.FreeProxyRecord, 0, len(recordsByURL))
	for _, record := range recordsByURL {
		records = append(records, record)
	}
	sort.Slice(records, func(left int, right int) bool {
		return records[left].ProxyURL < records[right].ProxyURL
	})
	return records
}

func freeProxyImportRotationScore(proxyURL string, now time.Time) uint64 {
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(proxyURL))
	_, _ = hasher.Write([]byte(fmt.Sprintf(":%d", now.UTC().Unix()/3600)))
	return hasher.Sum64()
}

func interleaveFreeProxyImportCandidates(sources [][]freeProxyImportCandidate, limit int) []freeProxyImportCandidate {
	if limit <= 0 || len(sources) == 0 {
		return nil
	}

	groupSources := map[string][][]freeProxyImportCandidate{
		"web":    make([][]freeProxyImportCandidate, len(sources)),
		"socks5": make([][]freeProxyImportCandidate, len(sources)),
		"socks4": make([][]freeProxyImportCandidate, len(sources)),
		"other":  make([][]freeProxyImportCandidate, len(sources)),
	}
	for sourceIndex, source := range sources {
		for _, candidate := range source {
			group := "other"
			switch candidate.Protocol {
			case "http", "https":
				group = "web"
			case "socks5":
				group = "socks5"
			case "socks4":
				group = "socks4"
			}
			groupSources[group][sourceIndex] = append(groupSources[group][sourceIndex], candidate)
		}
	}

	groupOrder := []string{"web", "socks5", "socks4", "other"}
	groupCandidates := make(map[string][]freeProxyImportCandidate, len(groupOrder))
	for _, group := range groupOrder {
		groupCandidates[group] = interleaveFreeProxySources(groupSources[group])
	}

	webQuota, socks5Quota, socks4Quota := freeProxyImportProtocolQuotas(limit)
	quotas := map[string]int{
		"web":    webQuota,
		"socks5": socks5Quota,
		"socks4": socks4Quota,
		"other":  0,
	}
	positions := make(map[string]int, len(groupOrder))
	seen := make(map[string]bool, limit)
	candidates := make([]freeProxyImportCandidate, 0, limit)
	appendFromGroup := func(group string, count int) {
		for count > 0 && positions[group] < len(groupCandidates[group]) && len(candidates) < limit {
			candidate := groupCandidates[group][positions[group]]
			positions[group]++
			if seen[candidate.ProxyURL] {
				continue
			}
			seen[candidate.ProxyURL] = true
			candidates = append(candidates, candidate)
			count--
		}
	}
	for _, group := range groupOrder {
		appendFromGroup(group, quotas[group])
	}
	for len(candidates) < limit {
		before := len(candidates)
		for _, group := range groupOrder {
			appendFromGroup(group, 1)
			if len(candidates) >= limit {
				break
			}
		}
		if len(candidates) == before {
			break
		}
	}
	return candidates
}

func interleaveFreeProxySources(sources [][]freeProxyImportCandidate) []freeProxyImportCandidate {
	indices := make([]int, len(sources))
	seen := make(map[string]bool)
	candidates := make([]freeProxyImportCandidate, 0)
	for {
		progressed := false
		for sourceIndex, source := range sources {
			for indices[sourceIndex] < len(source) {
				candidate := source[indices[sourceIndex]]
				indices[sourceIndex]++
				if seen[candidate.ProxyURL] {
					continue
				}
				seen[candidate.ProxyURL] = true
				candidates = append(candidates, candidate)
				progressed = true
				break
			}
		}
		if !progressed {
			break
		}
	}
	return candidates
}

func freeProxyImportPriority(proxyURL string, inventory map[string]database.FreeProxyInventoryRecord) int {
	record, exists := inventory[proxyURL]
	if !exists {
		return 2
	}
	if record.SuccessCount > 0 {
		return 0
	}
	if record.LastChecked == nil {
		return 1
	}
	return 3
}

func freeProxyImportProtocolQuotas(limit int) (web int, socks5 int, socks4 int) {
	if limit <= 0 {
		return 0, 0, 0
	}
	if limit == 1 {
		return 1, 0, 0
	}
	if limit == 2 {
		return 1, 1, 0
	}
	web = limit * 60 / 100
	socks5 = limit * 37 / 100
	socks4 = limit * 3 / 100
	web = max(1, web)
	socks5 = max(1, socks5)
	socks4 = max(1, socks4)
	for web+socks5+socks4 > limit {
		if web > socks5 && web > 1 {
			web--
		} else if socks5 > 1 {
			socks5--
		} else {
			socks4--
		}
	}
	if remaining := limit - web - socks5 - socks4; remaining > 0 {
		web += remaining
	}
	return web, socks5, socks4
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func fetchFreeProxyList(ctx context.Context, importURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, importURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/plain,*/*")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, freeProxyFeedMaxBytes+1))
	if err != nil {
		return nil, err
	}
	body, truncated := trimTruncatedFeed(body, freeProxyFeedMaxBytes)
	if truncated {
		if len(body) == 0 {
			return nil, fmt.Errorf("feed exceeds %d bytes without a complete line", freeProxyFeedMaxBytes)
		}
		log.Printf("free proxy feed from %s exceeded %d bytes; dropped the partial tail", freeProxyFeedHost(importURL), freeProxyFeedMaxBytes)
	}
	return body, nil
}

// freeProxyFeedMaxBytes bounds one downloaded public proxy feed.
const freeProxyFeedMaxBytes = 2 * 1024 * 1024

// trimTruncatedFeed cuts a feed that exceeded limit back to its last complete
// line, so the byte cut never produces a syntactically valid but wrong
// host:port. It reports whether the body was over the limit; an over-limit
// body without any newline yields an empty result.
func trimTruncatedFeed(body []byte, limit int) ([]byte, bool) {
	if limit < 0 || len(body) <= limit {
		return body, false
	}
	body = body[:limit]
	lastNewline := bytes.LastIndexByte(body, '\n')
	if lastNewline < 0 {
		return body[:0], true
	}
	return body[:lastNewline+1], true
}

func freeProxyFeedHost(importURL string) string {
	parsed, err := url.Parse(importURL)
	if err != nil || parsed.Host == "" {
		return "feed"
	}
	return parsed.Hostname()
}

func normalizeFreeProxyLine(line string, defaultScheme string) (string, string, string, int, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", "", "", 0, false
	}
	if defaultScheme == "" {
		defaultScheme = "http"
	}
	if !strings.HasPrefix(line, "http://") && !strings.HasPrefix(line, "https://") && !strings.HasPrefix(line, "socks4://") && !strings.HasPrefix(line, "socks5://") {
		line = defaultScheme + "://" + line
	}
	parsed, err := url.Parse(line)
	if err != nil {
		return "", "", "", 0, false
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port < 1 || port > 65535 || parsed.Hostname() == "" {
		return "", "", "", 0, false
	}
	scheme := parsed.Scheme
	if scheme != "http" && scheme != "https" && scheme != "socks4" && scheme != "socks5" {
		return "", "", "", 0, false
	}
	// Public feeds are untrusted: never import loopback, private, link-local
	// or internal hosts (cloud metadata, Compose services).
	if !proxy.IsPublicProxyHost(parsed.Hostname()) {
		return "", "", "", 0, false
	}
	return canonicalFreeProxyURL(parsed.String()), scheme, parsed.Hostname(), port, true
}

func canonicalFreeProxyURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	if parsed.Path == "/" && parsed.RawQuery == "" && parsed.Fragment == "" {
		parsed.Path = ""
	}
	return parsed.String()
}

func freeProxyRegions(store *database.Store) ([]string, error) {
	return freeProxyRegionsContext(context.Background(), store)
}

// defaultFreeProxyStarterRegions applies when no starter-region policy is
// stored. It matches the control center's default policy.
const defaultFreeProxyStarterRegions = "de,fr,it,es,nl,be,at,us"

func freeProxyRegionsContext(ctx context.Context, store *database.Store) ([]string, error) {
	starterRegionValue := defaultFreeProxyStarterRegions
	if value, ok, settingErr := store.GetSettingValueContext(ctx, "free_proxy_starter_regions"); settingErr != nil {
		return nil, settingErr
	} else if ok {
		starterRegionValue = value
	}
	return configuredFreeProxyRegions(starterRegionValue), nil
}

func configuredFreeProxyRegions(starterRegionValue string) []string {
	starterRegions := strings.Split(starterRegionValue, ",")
	seen := make(map[string]bool)
	regions := make([]string, 0, len(starterRegions))
	for _, region := range starterRegions {
		region = strings.TrimSpace(strings.ToLower(region))
		if region == "" || seen[region] {
			continue
		}
		seen[region] = true
		regions = append(regions, region)
	}
	return regions
}

func freeProxyImportURLs(store *database.Store, importURL string) []string {
	return freeProxyImportURLsContext(context.Background(), store, importURL)
}

func freeProxyImportURLsContext(ctx context.Context, store *database.Store, importURL string) []string {
	urls := make([]string, 0)
	if !strings.Contains(importURL, "raw.githubusercontent.com/iplocate/free-proxy-list/main") {
		return []string{importURL}
	}
	seen := make(map[string]bool)
	supportedCountries := map[string]bool{
		"ar": true, "bd": true, "br": true, "ca": true, "ch": true, "cn": true,
		"co": true, "cz": true, "de": true, "ec": true, "ee": true, "fi": true,
		"fr": true, "gb": true, "gh": true, "hk": true, "hu": true, "id": true,
		"in": true, "iq": true, "jp": true, "ke": true, "kh": true, "kr": true,
		"lv": true, "md": true, "me": true, "my": true, "nl": true, "pk": true,
		"ps": true, "ru": true, "se": true, "sg": true, "sy": true, "tr": true,
		"ua": true, "us": true, "uz": true, "ve": true, "vn": true, "za": true,
		"zw": true,
	}
	regions, err := freeProxyRegionsContext(ctx, store)
	if err != nil {
		return []string{importURL}
	}
	for _, region := range regions {
		region = strings.ToLower(strings.TrimSpace(region))
		country := region
		if region == "uk" {
			country = "gb"
		}
		if !supportedCountries[country] {
			continue
		}
		countryURL := "https://raw.githubusercontent.com/iplocate/free-proxy-list/main/countries/" + strings.ToUpper(country) + "/proxies.txt"
		if seen[countryURL] {
			continue
		}
		seen[countryURL] = true
		urls = append(urls, countryURL)
		proxiflyCountryURL := proxiflyCountryBaseURL + strings.ToUpper(country) + "/data.txt"
		if !seen[proxiflyCountryURL] {
			seen[proxiflyCountryURL] = true
			urls = append(urls, proxiflyCountryURL)
		}
	}
	if !seen[importURL] {
		urls = append(urls, importURL)
	}
	if !seen[proxyScrapeFallbackURL] {
		urls = append(urls, proxyScrapeFallbackURL)
	}
	for _, sourceURL := range []string{
		proxiflyHTTPListURL,
		proxiflyHTTPSListURL,
		proxiflySOCKS4ListURL,
		proxiflySOCKS5ListURL,
		databayHTTPListURL,
		databaySOCKS5ListURL,
		databaySOCKS4ListURL,
		monosansProxyListURL,
		verifiedHTTPSListURL,
	} {
		if seen[sourceURL] {
			continue
		}
		seen[sourceURL] = true
		urls = append(urls, sourceURL)
	}
	return urls
}

func freeProxySource(store *database.Store, importURL string) string {
	return freeProxySourceContext(context.Background(), store, importURL)
}

func freeProxySourceContext(ctx context.Context, store *database.Store, importURL string) string {
	if region := iplocateCountryFromURL(importURL); region != "" {
		return "iplocate:" + region
	}
	if region := proxiflyCountryFromURL(importURL); region != "" {
		return "proxifly:" + region
	}
	if strings.Contains(importURL, "iplocate/free-proxy-list") {
		return "iplocate"
	}
	if strings.Contains(importURL, "proxyscrape") {
		return "proxyscrape"
	}
	if strings.Contains(importURL, "proxifly/free-proxy-list") {
		return "proxifly"
	}
	if strings.Contains(importURL, "databay-labs/free-proxy-list") {
		switch {
		case strings.Contains(importURL, "/http.txt"):
			return "databay:http"
		case strings.Contains(importURL, "/socks5.txt"):
			return "databay:socks5"
		case strings.Contains(importURL, "/socks4.txt"):
			return "databay:socks4"
		default:
			return "databay"
		}
	}
	if strings.Contains(importURL, "monosans/proxy-list") {
		return "monosans"
	}
	if strings.Contains(importURL, "maximilianfeix/free-proxy-list") {
		return "proxy-scraper:https"
	}
	if source, err := settingStringContext(ctx, store, "free_proxy_import_source", ""); err == nil && source != "" {
		if strings.HasPrefix(source, "iplocate") {
			return "iplocate"
		}
		if strings.HasPrefix(source, "proxyscrape") {
			return "proxyscrape"
		}
	}
	return "manual"
}

func iplocateCountryFromURL(importURL string) string {
	if !strings.Contains(importURL, "iplocate/free-proxy-list") {
		return ""
	}
	const marker = "/countries/"
	markerIndex := strings.Index(importURL, marker)
	if markerIndex < 0 {
		return ""
	}
	remainder := importURL[markerIndex+len(marker):]
	separatorIndex := strings.IndexByte(remainder, '/')
	if separatorIndex <= 0 {
		return ""
	}
	country := strings.ToLower(strings.TrimSpace(remainder[:separatorIndex]))
	if len(country) != 2 {
		return ""
	}
	if country == "gb" {
		return "uk"
	}
	return country
}

func proxiflyCountryFromURL(importURL string) string {
	const marker = "/proxies/countries/"
	markerIndex := strings.Index(importURL, marker)
	if markerIndex < 0 {
		return ""
	}
	remainder := importURL[markerIndex+len(marker):]
	separatorIndex := strings.IndexByte(remainder, '/')
	if separatorIndex <= 0 || remainder[separatorIndex:] != "/data.txt" {
		return ""
	}
	country := strings.ToLower(strings.TrimSpace(remainder[:separatorIndex]))
	if len(country) != 2 {
		return ""
	}
	if country == "gb" {
		return "uk"
	}
	return country
}

func defaultSchemeForImportURL(importURL string) string {
	switch {
	case strings.Contains(importURL, "/protocols/https") || strings.Contains(importURL, "/https.txt"):
		return "https"
	case strings.Contains(importURL, "/protocols/socks4") || strings.Contains(importURL, "/socks4.txt"):
		return "socks4"
	case strings.Contains(importURL, "/protocols/socks5") || strings.Contains(importURL, "/socks5.txt"):
		return "socks5"
	default:
		return "http"
	}
}

func settingBool(store *database.Store, key string, fallback bool) bool {
	value, err := settingBoolContext(context.Background(), store, key, fallback)
	if err != nil {
		return fallback
	}
	return value
}

func settingBoolContext(ctx context.Context, store *database.Store, key string, fallback bool) (bool, error) {
	value, ok, err := store.GetSettingValueContext(ctx, key)
	if err != nil || !ok {
		return fallback, err
	}
	return strings.TrimSpace(value) == "true", nil
}

func settingString(store *database.Store, key string, fallback string) string {
	value, err := settingStringContext(context.Background(), store, key, fallback)
	if err != nil {
		return fallback
	}
	return value
}

func settingStringContext(ctx context.Context, store *database.Store, key string, fallback string) (string, error) {
	value, ok, err := store.GetSettingValueContext(ctx, key)
	if err != nil || !ok {
		return fallback, err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback, nil
	}
	return value, nil
}

func settingInt(store *database.Store, key string, fallback int) int {
	value, err := settingIntContext(context.Background(), store, key, fallback)
	if err != nil {
		return fallback
	}
	return value
}

func settingIntContext(ctx context.Context, store *database.Store, key string, fallback int) (int, error) {
	if strings.ToUpper(key) == key {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			parsed, err := strconv.Atoi(value)
			if err == nil && parsed > 0 {
				return parsed, nil
			}
		}
	}
	value, ok, err := store.GetSettingValueContext(ctx, key)
	if err != nil || !ok {
		return fallback, err
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || parsed <= 0 {
		return fallback, nil
	}
	return parsed, nil
}

func mustEnv(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("Required env var %s not set", key)
	}
	return val
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
