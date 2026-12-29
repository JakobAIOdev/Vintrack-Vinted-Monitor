package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"vintrack-worker/internal/database"
	"vintrack-worker/internal/model"
	"vintrack-worker/internal/proxy"
	"vintrack-worker/internal/scraper"
)

func TestBuildMonitorWorkerRuntimePayload(t *testing.T) {
	now := time.Date(2026, time.August, 12, 10, 30, 15, 123, time.FixedZone("CEST", 2*60*60))
	payload, err := buildMonitorWorkerRuntimePayload(" maintenance-revision ", 3, 2, now)
	if err != nil {
		t.Fatalf("build runtime payload: %v", err)
	}
	var got monitorWorkerRuntimePayload
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode runtime payload: %v", err)
	}
	if got.HeartbeatAt != "2026-08-12T08:30:15.000000123Z" {
		t.Fatalf("heartbeat = %q", got.HeartbeatAt)
	}
	if got.MaintenanceRevision != "maintenance-revision" || got.RunningMonitorTasks != 3 || got.RunningDiscoveryTasks != 2 {
		t.Fatalf("unexpected runtime payload: %#v", got)
	}
}

func TestBuildMonitorWorkerRuntimePayloadUsesDisabledRevisionFallback(t *testing.T) {
	payload, err := buildMonitorWorkerRuntimePayload(" ", 0, 0, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("build runtime payload: %v", err)
	}
	var got monitorWorkerRuntimePayload
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode runtime payload: %v", err)
	}
	if got.MaintenanceRevision != "maintenance-disabled-v1" {
		t.Fatalf("revision = %q", got.MaintenanceRevision)
	}
}

func TestFreeProxyValidationTimeout(t *testing.T) {
	tests := []struct {
		name         string
		maxLatencyMs int
		want         time.Duration
	}{
		{name: "default", maxLatencyMs: 0, want: 9 * time.Second},
		{name: "normal", maxLatencyMs: 2500, want: 9 * time.Second},
		{name: "minimum", maxLatencyMs: 200, want: 4 * time.Second},
		{name: "custom", maxLatencyMs: 4000, want: 13500 * time.Millisecond},
		{name: "capped", maxLatencyMs: 15000, want: 14500 * time.Millisecond},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := freeProxyValidationTimeout(test.maxLatencyMs); got != test.want {
				t.Fatalf("freeProxyValidationTimeout(%d) = %s, want %s", test.maxLatencyMs, got, test.want)
			}
		})
	}
}

func TestDefaultFreeProxyStarterRegionsIncludeTheUnitedStates(t *testing.T) {
	regions := configuredFreeProxyRegions(defaultFreeProxyStarterRegions)
	if want := []string{"de", "fr", "it", "es", "nl", "be", "at", "us"}; !reflect.DeepEqual(regions, want) {
		t.Fatalf("default starter regions = %v, want %v", regions, want)
	}
	for _, region := range regions {
		// An unknown code would silently be validated against the German market.
		if domain := model.RegionDomain(region); region != "de" && domain == model.RegionDomain("") {
			t.Errorf("starter region %q has no marketplace domain", region)
		}
	}
	if got := model.RegionDomain("us"); got != "www.vinted.com" {
		t.Errorf("US starter proxies would be validated against %q", got)
	}
}

func TestConfiguredFreeProxyRegionsDoesNotForceDisabledUK(t *testing.T) {
	got := configuredFreeProxyRegions("de,fr,DE")
	want := []string{"de", "fr"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("regions = %#v, want %#v", got, want)
	}

	got = configuredFreeProxyRegions("de,uk")
	want = []string{"de", "uk"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("configured UK regions = %#v, want %#v", got, want)
	}
}

func TestFreeProxyTimeoutBatchFitsRecoveryCycleBudget(t *testing.T) {
	const candidates = 960
	const concurrency = 48
	waves := (candidates + concurrency - 1) / concurrency
	worstCase := time.Duration(waves) * freeProxyValidationTimeout(2500)
	if worstCase > freeProxyCheckCycleTimeout {
		t.Fatalf("timeout-only batch budget = %s, cycle timeout %s", worstCase, freeProxyCheckCycleTimeout)
	}
}

func TestFreeProxyTargetCapacity(t *testing.T) {
	for _, test := range []struct {
		rps  float64
		want int
	}{{0, 50}, {20, 50}, {30, 75}, {100, 100}} {
		if got := freeProxyTargetCapacity(test.rps); got != test.want {
			t.Fatalf("target(%v) = %d, want %d", test.rps, got, test.want)
		}
	}
}

func TestFreeProxyValidationBudgetUsesConcurrencyAndP95(t *testing.T) {
	if got := freeProxyValidationBudget(64, 4*time.Second); got != 4320 {
		t.Fatalf("budget = %d, want 4320", got)
	}
}

func TestCapFreeProxyRegionBudgetsIsBoundedAndDemandWeighted(t *testing.T) {
	got := capFreeProxyRegionBudgets(
		map[string]int{"de": 600, "fr": 600},
		map[string]int{"de": 100, "fr": 100},
		map[string]int{"de": 20, "fr": 90},
		map[string]float64{"de": 30, "fr": 10},
		100,
	)
	if got["de"] <= got["fr"] {
		t.Fatalf("higher demand/deficit region was not favored: %#v", got)
	}
	if got["de"]+got["fr"] != 100 {
		t.Fatalf("allocation = %#v, want exactly 100", got)
	}
}

func TestValidateFreeProxyWaveDoesNotWaitForStuckValidator(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	validatorRelease := make(chan struct{})
	validationReturned := make(chan freeProxyWaveStats, 1)
	go func() {
		validationReturned <- validateFreeProxyWaveWithValidator(
			ctx,
			nil,
			[]database.FreeProxyCandidate{{
				ProxyURL: "http://stuck.invalid:1",
				Region:   "de",
			}},
			time.Second,
			2500,
			3,
			30,
			1,
			1,
			func(context.Context, string, string, int) (scraper.FreeProxyValidationResult, error) {
				<-validatorRelease
				return scraper.FreeProxyValidationResult{}, nil
			},
		)
	}()

	select {
	case stats := <-validationReturned:
		if stats.Checked != 0 || stats.Canceled != 1 {
			t.Fatalf("stuck validator stats = %#v, want one canceled check", stats)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("validation wave stayed blocked after its context expired")
	}
	close(validatorRelease)
}

func TestValidateFreeProxyWaveKeepsLargeWavesWithinTheConcurrency(t *testing.T) {
	candidates := make([]database.FreeProxyCandidate, 40)
	for index := range candidates {
		candidates[index].Region = []string{"de", "fr", "it", "pl"}[index%4]
	}
	var running, peak atomic.Int32
	stats := validateFreeProxyWaveWithValidator(
		context.Background(), discardValidationStore{}, candidates, time.Second, 2500, 3, 30, 5, 8,
		func(context.Context, string, string, int) (scraper.FreeProxyValidationResult, error) {
			current := running.Add(1)
			defer running.Add(-1)
			for previous := peak.Load(); current > previous && !peak.CompareAndSwap(previous, current); {
				previous = peak.Load()
			}
			time.Sleep(5 * time.Millisecond)
			return scraper.FreeProxyValidationResult{}, nil
		},
	)
	if stats.Checked != len(candidates) || peak.Load() > 8 {
		t.Fatalf("checked %d with up to %d at once, want 40 with at most 8", stats.Checked, peak.Load())
	}
}

func TestInterleaveFreeProxyCandidates(t *testing.T) {
	batches := [][]database.FreeProxyCandidate{
		{{ProxyURL: "de-1", Region: "de"}, {ProxyURL: "de-2", Region: "de"}},
		{{ProxyURL: "fr-1", Region: "fr"}},
		{{ProxyURL: "it-1", Region: "it"}, {ProxyURL: "it-2", Region: "it"}},
	}

	got := interleaveFreeProxyCandidates(batches)
	want := []database.FreeProxyCandidate{
		{ProxyURL: "de-1", Region: "de"},
		{ProxyURL: "fr-1", Region: "fr"},
		{ProxyURL: "it-1", Region: "it"},
		{ProxyURL: "de-2", Region: "de"},
		{ProxyURL: "it-2", Region: "it"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("interleaveFreeProxyCandidates() = %#v, want %#v", got, want)
	}
}

func TestFreeProxyWaveGroupSlotsStayBoundedAndFair(t *testing.T) {
	tests := []struct {
		name               string
		maximumSlots       int
		recoveryRegions    int
		maintenanceRegions int
		wantRecovery       int
		wantMaintenance    int
	}{
		{name: "all recovery", maximumSlots: 24, recoveryRegions: 12, wantRecovery: 24},
		{name: "all maintenance", maximumSlots: 24, maintenanceRegions: 12, wantMaintenance: 24},
		{name: "proportional split", maximumSlots: 24, recoveryRegions: 9, maintenanceRegions: 3, wantRecovery: 18, wantMaintenance: 6},
		{name: "maintenance retains a slot", maximumSlots: 2, recoveryRegions: 11, maintenanceRegions: 1, wantRecovery: 1, wantMaintenance: 1},
		{name: "empty wave", maximumSlots: 0, recoveryRegions: 2, maintenanceRegions: 2},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotRecovery, gotMaintenance := freeProxyWaveGroupSlots(
				test.maximumSlots,
				test.recoveryRegions,
				test.maintenanceRegions,
			)
			if gotRecovery != test.wantRecovery ||
				gotMaintenance != test.wantMaintenance {
				t.Fatalf(
					"freeProxyWaveGroupSlots() = %d/%d, want %d/%d",
					gotRecovery,
					gotMaintenance,
					test.wantRecovery,
					test.wantMaintenance,
				)
			}
			if gotRecovery+gotMaintenance > test.maximumSlots {
				t.Fatalf(
					"allocated %d slots above maximum %d",
					gotRecovery+gotMaintenance,
					test.maximumSlots,
				)
			}
		})
	}
}

func TestFreeProxyWaveClassSlotsPrioritizeUsedRecovery(t *testing.T) {
	recovery, keepalive, idle := freeProxyWaveClassSlots(64, 4, 2, 8)
	if recovery != 48 || keepalive != 9 || idle != 7 {
		t.Fatalf("class slots = %d/%d/%d, want 48/9/7", recovery, keepalive, idle)
	}
	if recovery+keepalive+idle != 64 {
		t.Fatalf("class slots total = %d, want 64", recovery+keepalive+idle)
	}

	recovery, keepalive, idle = freeProxyWaveClassSlots(12, 0, 0, 7)
	if recovery != 0 || keepalive != 0 || idle != 12 {
		t.Fatalf("idle-only slots = %d/%d/%d, want 0/0/12", recovery, keepalive, idle)
	}
}

func TestFreeProxyRegionWorkClassPrioritizesReadinessBeforeReserve(t *testing.T) {
	tests := []struct {
		name   string
		active int
		target int
		used   bool
		want   freeProxyRegionWorkClass
	}{
		{name: "used recovery", active: 8, target: 100, used: true, want: freeProxyRegionWorkRecovery},
		{name: "idle recovery", active: 0, target: 10, used: false, want: freeProxyRegionWorkIdle},
		{name: "used keepalive", active: 50, target: 50, used: true, want: freeProxyRegionWorkKeepalive},
		{name: "reserve refill", active: 13, target: 100, used: true, want: freeProxyRegionWorkKeepalive},
		{name: "idle maintenance", active: 10, target: 10, want: freeProxyRegionWorkIdle},
		{name: "target below minimum", active: 5, target: 5, want: freeProxyRegionWorkIdle},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := freeProxyRegionWorkClassFor(test.active, test.target, 10, test.used); got != test.want {
				t.Fatalf(
					"freeProxyRegionWorkClassFor(%v, %v, 10, %v) = %d, want %d",
					test.active,
					test.target,
					test.used,
					got,
					test.want,
				)
			}
		})
	}
}

func TestFreeProxyColdUnusedRegionsKeepBackgroundBudget(t *testing.T) {
	groups := [3][]string{}
	for index := range 13 {
		used := index < 11
		active := 0
		if index >= 6 && used {
			active = 20
		}
		class := freeProxyRegionWorkClassFor(active, 50, 10, used)
		groups[class] = append(groups[class], fmt.Sprintf("budget-region-%d", index))
	}
	recovery, keepalive, idle := freeProxyWaveSlotsForRegions(64, 12, groups)
	if idle == 0 || idle > 8 || recovery <= keepalive || recovery+keepalive+idle != 64 {
		t.Fatalf("cold unused regions consumed live recovery budget: recovery=%d keepalive=%d idle=%d", recovery, keepalive, idle)
	}
}

func TestFreeProxyRecoverySlotsDoNotQueueBehindOneRegion(t *testing.T) {
	groups := [3][]string{{"slot-recovery"}, {"slot-working-a", "slot-working-b", "slot-working-c", "slot-working-d", "slot-working-e"}, nil}
	recovery, keepalive, idle := freeProxyWaveSlotsForRegions(64, 12, groups)
	if recovery != 12 || keepalive != 52 || idle != 0 {
		t.Fatalf("one-region recovery starved working pools or queued excess checks: %d/%d/%d", recovery, keepalive, idle)
	}
	for maximum := 0; maximum <= 64; maximum++ {
		r, k, i := freeProxyWaveSlotsForRegions(maximum, 2, groups)
		if r+k+i > maximum || r > 2 || k > 10 || i != 0 {
			t.Fatalf("unbounded allocation at %d slots: %d/%d/%d", maximum, r, k, i)
		}
	}
}

func TestFreeProxyAdaptiveRegionConcurrency(t *testing.T) {
	now := time.Now()
	if got := freeProxyAdaptiveRegionConcurrency(12, now, now.Add(time.Minute), now.Add(6*time.Minute)); got != 6 {
		t.Fatalf("throttled concurrency = %d, want 6", got)
	}
	if got := freeProxyAdaptiveRegionConcurrency(12, now, now.Add(-time.Minute), now.Add(4*time.Minute)); got != 9 {
		t.Fatalf("recovering concurrency = %d, want 9", got)
	}
	if got := freeProxyAdaptiveRegionConcurrency(12, now, now.Add(-time.Minute), now.Add(-time.Second)); got != 12 {
		t.Fatalf("restored concurrency = %d, want 12", got)
	}
}

func TestWarmupTransportFailureClassification(t *testing.T) {
	if !isWarmupTransportFailure("timeout", scraper.FreeProxyValidationStageWarmup) {
		t.Fatal("warmup timeout should be a global transport failure")
	}
	if isWarmupTransportFailure("timeout", scraper.FreeProxyValidationStageCatalog) {
		t.Fatal("catalog timeout should remain region-local")
	}
	if isWarmupTransportFailure("vinted_403", scraper.FreeProxyValidationStageWarmup) {
		t.Fatal("warmup HTTP denial should remain region-local")
	}
}

func TestFreeProxyWaveEgressRecoveryThresholds(t *testing.T) {
	tests := []struct {
		name string
		wave freeProxyWaveStats
		want bool
	}{
		{
			name: "more than two percent succeeds",
			wave: freeProxyWaveStats{
				Checked:                 100,
				Passed:                  3,
				WarmupTransportFailures: 97,
			},
			want: true,
		},
		{
			name: "warmup failures below sixty percent",
			wave: freeProxyWaveStats{
				Checked:                 100,
				Passed:                  1,
				WarmupTransportFailures: 59,
			},
			want: true,
		},
		{
			name: "boundary remains degraded",
			wave: freeProxyWaveStats{
				Checked:                 100,
				Passed:                  2,
				WarmupTransportFailures: 60,
			},
			want: false,
		},
		{name: "empty wave", wave: freeProxyWaveStats{}, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := freeProxyWaveShowsEgressRecovery(test.wave); got != test.want {
				t.Fatalf("freeProxyWaveShowsEgressRecovery() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestInterleaveFreeProxyImportCandidatesRedistributesUnusedQuota(t *testing.T) {
	sources := [][]freeProxyImportCandidate{
		{
			{ProxyURL: "http://country-1:80", Source: "iplocate:de"},
		},
		{
			{ProxyURL: "http://global-1:80", Source: "iplocate"},
			{ProxyURL: "http://global-2:80", Source: "iplocate"},
			{ProxyURL: "http://global-3:80", Source: "iplocate"},
		},
	}

	got := interleaveFreeProxyImportCandidates(sources, 4)
	want := []freeProxyImportCandidate{
		{ProxyURL: "http://country-1:80", Source: "iplocate:de"},
		{ProxyURL: "http://global-1:80", Source: "iplocate"},
		{ProxyURL: "http://global-2:80", Source: "iplocate"},
		{ProxyURL: "http://global-3:80", Source: "iplocate"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("interleaveFreeProxyImportCandidates() = %#v, want %#v", got, want)
	}
}

func TestInterleaveFreeProxyImportCandidatesKeepsFirstSourceAttribution(t *testing.T) {
	sources := [][]freeProxyImportCandidate{
		{
			{ProxyURL: "http://shared:80", Source: "iplocate:de"},
			{ProxyURL: "http://country-2:80", Source: "iplocate:de"},
		},
		{
			{ProxyURL: "http://shared:80", Source: "iplocate"},
			{ProxyURL: "http://global-2:80", Source: "iplocate"},
		},
	}

	got := interleaveFreeProxyImportCandidates(sources, 3)
	want := []freeProxyImportCandidate{
		{ProxyURL: "http://shared:80", Source: "iplocate:de"},
		{ProxyURL: "http://global-2:80", Source: "iplocate"},
		{ProxyURL: "http://country-2:80", Source: "iplocate:de"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("interleaveFreeProxyImportCandidates() = %#v, want %#v", got, want)
	}
}

func TestInterleaveFreeProxyImportCandidatesUsesProtocolQuotas(t *testing.T) {
	sources := make([][]freeProxyImportCandidate, 4)
	protocols := []string{"http", "https", "socks5", "socks4"}
	for sourceIndex, protocol := range protocols {
		for candidateIndex := 0; candidateIndex < 30; candidateIndex++ {
			sources[sourceIndex] = append(sources[sourceIndex], freeProxyImportCandidate{
				ProxyURL: "proxy-" + protocol + "-" + strconv.Itoa(candidateIndex),
				Protocol: protocol,
				Source:   "source-" + protocol,
			})
		}
	}

	got := interleaveFreeProxyImportCandidates(sources, 20)
	counts := map[string]int{}
	for _, candidate := range got {
		if candidate.Protocol == "http" || candidate.Protocol == "https" {
			counts["web"]++
		} else {
			counts[candidate.Protocol]++
		}
	}

	if counts["web"] != 12 || counts["socks5"] != 7 || counts["socks4"] != 1 {
		t.Fatalf("protocol counts = %#v, want web=12 socks5=7 socks4=1", counts)
	}
}

// freeProxyImportRotationTestClock pins the hourly rotation bucket used to break
// ties between equal-priority untested free-proxy candidates. Without a fixed
// instant these assertions depend on the wall-clock hour.
var freeProxyImportRotationTestClock = time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)

func TestSelectFreeProxyImportCandidatesIsStableAcrossFeedReordering(t *testing.T) {
	now := time.Now()
	inventory := map[string]database.FreeProxyInventoryRecord{
		"http://winner:80":   {ProxyURL: "http://winner:80", SuccessCount: 2, LastChecked: &now},
		"http://untested:80": {ProxyURL: "http://untested:80"},
		"http://failed:80":   {ProxyURL: "http://failed:80", LastChecked: &now},
	}
	first := []freeProxyImportCandidate{
		{ProxyURL: "http://new:80", Protocol: "http", Source: "feed"},
		{ProxyURL: "http://failed:80", Protocol: "http", Source: "feed"},
		{ProxyURL: "http://untested:80", Protocol: "http", Source: "feed"},
		{ProxyURL: "http://winner:80", Protocol: "http", Source: "feed"},
	}
	second := append([]freeProxyImportCandidate(nil), first...)
	slices.Reverse(second)

	gotFirst, _ := selectFreeProxyImportCandidatesAt(
		[][]freeProxyImportCandidate{first},
		maps.Clone(inventory),
		4,
		freeProxyImportRotationTestClock,
	)
	gotSecond, _ := selectFreeProxyImportCandidatesAt(
		[][]freeProxyImportCandidate{second},
		maps.Clone(inventory),
		4,
		freeProxyImportRotationTestClock,
	)

	if !reflect.DeepEqual(gotFirst, gotSecond) {
		t.Fatalf("selection changed after feed reorder: %#v != %#v", gotFirst, gotSecond)
	}
	if gotFirst[0].ProxyURL != "http://winner:80" ||
		gotFirst[1].ProxyURL != "http://untested:80" ||
		gotFirst[2].ProxyURL != "http://new:80" {
		t.Fatalf("selection priority = %#v, want winner, untested, new", gotFirst)
	}
}

func TestSelectFreeProxyImportCandidatesHonorsRemainingPoolCapacity(t *testing.T) {
	sources := [][]freeProxyImportCandidate{
		{
			{ProxyURL: "http://existing-a:80", Source: "iplocate:de"},
			{ProxyURL: "http://new-a:80", Source: "iplocate:de"},
			{ProxyURL: "http://new-b:80", Source: "iplocate:de"},
		},
		{
			{ProxyURL: "http://existing-b:80", Source: "iplocate"},
			{ProxyURL: "http://new-c:80", Source: "iplocate"},
		},
	}
	existing := map[string]database.FreeProxyInventoryRecord{
		"http://existing-a:80": {ProxyURL: "http://existing-a:80"},
		"http://existing-b:80": {ProxyURL: "http://existing-b:80"},
	}

	got, newCount := selectFreeProxyImportCandidatesAt(sources, existing, 3, freeProxyImportRotationTestClock)
	want := []database.FreeProxyRecord{
		{ProxyURL: "http://existing-a:80", Source: "iplocate:de", Sources: []string{"iplocate:de"}},
		{ProxyURL: "http://existing-b:80", Source: "iplocate", Sources: []string{"iplocate"}},
		{ProxyURL: "http://new-a:80", Source: "iplocate:de", Sources: []string{"iplocate:de"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("selectFreeProxyImportCandidates() = %#v, want %#v", got, want)
	}
	if newCount != 1 {
		t.Fatalf("selectFreeProxyImportCandidates() new count = %d, want 1", newCount)
	}
	if len(existing) != 3 {
		t.Fatalf("pool size after selection = %d, want 3", len(existing))
	}
}

func TestSelectFreeProxyImportCandidatesRotatesUntestedCandidatesHourly(t *testing.T) {
	sources := [][]freeProxyImportCandidate{{
		{ProxyURL: "http://new-a:80", Source: "iplocate"},
		{ProxyURL: "http://new-b:80", Source: "iplocate"},
	}}
	newInventory := func() map[string]database.FreeProxyInventoryRecord {
		return map[string]database.FreeProxyInventoryRecord{}
	}

	// Same rotation bucket must always yield the same order.
	first, _ := selectFreeProxyImportCandidatesAt(sources, newInventory(), 1, freeProxyImportRotationTestClock)
	repeat, _ := selectFreeProxyImportCandidatesAt(
		sources,
		newInventory(),
		1,
		freeProxyImportRotationTestClock.Add(59*time.Minute),
	)
	if !reflect.DeepEqual(first, repeat) {
		t.Fatalf("selection changed inside one rotation bucket: %#v != %#v", first, repeat)
	}
	if len(first) != 1 || first[0].ProxyURL != "http://new-a:80" {
		t.Fatalf("selection at pinned bucket = %#v, want http://new-a:80", first)
	}

	// A later bucket must be able to promote the other untested candidate, so
	// production rotation is preserved rather than frozen.
	rotated, _ := selectFreeProxyImportCandidatesAt(
		sources,
		newInventory(),
		1,
		time.Date(2024, time.January, 19, 16, 0, 0, 0, time.UTC),
	)
	if len(rotated) != 1 || rotated[0].ProxyURL != "http://new-b:80" {
		t.Fatalf("selection in rotated bucket = %#v, want http://new-b:80", rotated)
	}
}

func TestSelectFreeProxyImportCandidatesRetainsUntestedOversizedPool(t *testing.T) {
	sources := [][]freeProxyImportCandidate{{
		{ProxyURL: "http://new:80", Source: "iplocate"},
		{ProxyURL: "http://existing-a:80", Source: "iplocate"},
		{ProxyURL: "http://existing-b:80", Source: "iplocate"},
		{ProxyURL: "http://existing-c:80", Source: "iplocate"},
	}}
	existing := map[string]database.FreeProxyInventoryRecord{
		"http://existing-a:80": {ProxyURL: "http://existing-a:80"},
		"http://existing-b:80": {ProxyURL: "http://existing-b:80"},
		"http://existing-c:80": {ProxyURL: "http://existing-c:80"},
		"http://existing-d:80": {ProxyURL: "http://existing-d:80"},
	}

	got, newCount := selectFreeProxyImportCandidates(sources, existing, 3)

	if len(got) != 3 {
		t.Fatalf("selected candidate count = %d, want 3", len(got))
	}
	if newCount != 0 {
		t.Fatalf("new candidate count = %d, want 0", newCount)
	}
	if got[0].ProxyURL != "http://existing-a:80" {
		t.Fatalf("first selected candidate = %q, want retained untested proxy", got[0].ProxyURL)
	}
}

func TestSelectFreeProxyImportCandidatesReusesStoredURLVariant(t *testing.T) {
	sources := [][]freeProxyImportCandidate{{
		{ProxyURL: "http://existing:80", Source: "iplocate"},
	}}
	existing := map[string]database.FreeProxyInventoryRecord{
		"http://existing:80": {ProxyURL: "http://existing:80/"},
	}

	got, newCount := selectFreeProxyImportCandidates(sources, existing, 1)

	if len(got) != 1 || got[0].ProxyURL != "http://existing:80/" {
		t.Fatalf("selected candidates = %#v, want stored URL variant", got)
	}
	if newCount != 0 {
		t.Fatalf("new candidate count = %d, want 0", newCount)
	}
}

func TestCanonicalFreeProxyURLRemovesOnlyEmptyRootPath(t *testing.T) {
	tests := map[string]string{
		"http://127.0.0.1:8080":         "http://127.0.0.1:8080",
		"http://127.0.0.1:8080/":        "http://127.0.0.1:8080",
		"socks5://user:pass@host:1080/": "socks5://user:pass@host:1080",
		"http://127.0.0.1:8080/path":    "http://127.0.0.1:8080/path",
	}

	for rawURL, want := range tests {
		if got := canonicalFreeProxyURL(rawURL); got != want {
			t.Errorf("canonicalFreeProxyURL(%q) = %q, want %q", rawURL, got, want)
		}
	}
}

func TestIPLocateCountryFromURL(t *testing.T) {
	tests := map[string]string{
		"https://raw.githubusercontent.com/iplocate/free-proxy-list/main/countries/DE/proxies.txt": "de",
		"https://raw.githubusercontent.com/iplocate/free-proxy-list/main/countries/GB/proxies.txt": "uk",
		"https://raw.githubusercontent.com/iplocate/free-proxy-list/main/all-proxies.txt":          "",
		proxiflyCountryBaseURL + "GB/data.txt":                                                     "",
		"https://example.test/countries/invalid":                                                   "",
	}

	for rawURL, want := range tests {
		if got := iplocateCountryFromURL(rawURL); got != want {
			t.Errorf("iplocateCountryFromURL(%q) = %q, want %q", rawURL, got, want)
		}
	}
}

func TestProxiflyCountryFromURL(t *testing.T) {
	tests := map[string]string{
		proxiflyCountryBaseURL + "DE/data.txt":  "de",
		proxiflyCountryBaseURL + "GB/data.txt":  "uk",
		proxiflyHTTPListURL:                     "",
		proxiflyCountryBaseURL + "GB/data.json": "",
	}

	for rawURL, want := range tests {
		if got := proxiflyCountryFromURL(rawURL); got != want {
			t.Errorf("proxiflyCountryFromURL(%q) = %q, want %q", rawURL, got, want)
		}
	}
}

func TestFreeProxySourcePrefersKnownURLProvider(t *testing.T) {
	tests := map[string]string{
		"https://raw.githubusercontent.com/iplocate/free-proxy-list/main/all-proxies.txt": "iplocate",
		proxyScrapeFallbackURL:                 "proxyscrape",
		proxiflyHTTPListURL:                    "proxifly",
		proxiflyHTTPSListURL:                   "proxifly",
		proxiflyCountryBaseURL + "GB/data.txt": "proxifly:uk",
		databayHTTPListURL:                     "databay:http",
		databaySOCKS4ListURL:                   "databay:socks4",
		databaySOCKS5ListURL:                   "databay:socks5",
		monosansProxyListURL:                   "monosans",
		verifiedHTTPSListURL:                   "proxy-scraper:https",
	}

	for importURL, want := range tests {
		if got := freeProxySource(nil, importURL); got != want {
			t.Errorf("freeProxySource(nil, %q) = %q, want %q", importURL, got, want)
		}
	}
}

func TestDefaultSchemeForImportURL(t *testing.T) {
	tests := map[string]string{
		databaySOCKS4ListURL:  "socks4",
		databaySOCKS5ListURL:  "socks5",
		databayHTTPListURL:    "http",
		proxiflyHTTPListURL:   "http",
		proxiflyHTTPSListURL:  "https",
		proxiflySOCKS4ListURL: "socks4",
		proxiflySOCKS5ListURL: "socks5",
	}

	for importURL, want := range tests {
		if got := defaultSchemeForImportURL(importURL); got != want {
			t.Errorf("defaultSchemeForImportURL(%q) = %q, want %q", importURL, got, want)
		}
	}
}

func TestFreeProxyRegionalCircuitBreakerAndRecovery(t *testing.T) {
	region := "circuit-test"
	freeProxyRegionRates.Lock()
	delete(freeProxyRegionRates.regions, region)
	freeProxyRegionRates.Unlock()
	defer func() {
		freeProxyRegionRates.Lock()
		delete(freeProxyRegionRates.regions, region)
		freeProxyRegionRates.Unlock()
	}()

	started := time.Now().Add(-5 * time.Minute)
	for index := 0; index < 50; index++ {
		source := fmt.Sprintf("source-%d", index%3)
		observeFreeProxyRegionRate(region, source, "vinted_403", started.Add(time.Duration(index)*time.Millisecond))
	}
	observeFreeProxyRegionRate(region, "source-0", "vinted_403", time.Now())
	if got := freeProxyRegionConcurrency(region, 12, time.Now()); got != 2 {
		t.Fatalf("circuit concurrency = %d, want 2", got)
	}
	for range 3 {
		observeFreeProxyRegionRate(region, "source-0", "", time.Now())
	}
	if got := freeProxyRegionConcurrency(region, 12, time.Now()); got == 2 {
		t.Fatalf("circuit remained at probe concurrency after three successes")
	}
}

func TestFreeProxyServingDecisionRequiresConfirmationAndUsesHysteresis(t *testing.T) {
	serving, state, reason, observations := freeProxyServingDecision(proxy.PoolSnapshot{}, 0, 10)
	if serving || state != "building" || reason != "below_minimum_mature" || observations != 0 {
		t.Fatalf("empty initial decision = %v/%s/%s/%d", serving, state, reason, observations)
	}

	serving, state, reason, observations = freeProxyServingDecision(proxy.PoolSnapshot{}, 10, 10)
	if serving || state != "limited" || reason != "confirming_readiness" || observations != 1 {
		t.Fatalf("first ready observation = %v/%s/%s/%d", serving, state, reason, observations)
	}

	previous := proxy.PoolSnapshot{State: "limited", ReadyObservations: observations, Version: 1}
	serving, state, reason, observations = freeProxyServingDecision(previous, 10, 10)
	if !serving || state != "ready" || reason != "" || observations != 2 {
		t.Fatalf("second ready observation = %v/%s/%s/%d", serving, state, reason, observations)
	}

	previous = proxy.PoolSnapshot{State: "ready", ReadyObservations: 2, Version: 2}
	serving, state, reason, observations = freeProxyServingDecision(previous, 8, 10)
	if !serving || state != "ready" || reason != "" || observations != 2 {
		t.Fatalf("hysteresis floor decision = %v/%s/%s/%d", serving, state, reason, observations)
	}
	serving, state, reason, observations = freeProxyServingDecision(previous, 7, 10)
	if serving || state != "limited" || reason != "below_hysteresis_floor" || observations != 0 {
		t.Fatalf("below hysteresis decision = %v/%s/%s/%d", serving, state, reason, observations)
	}
}

func TestFreeProxyLimitedServingNeverPublishesAnEmptyPool(t *testing.T) {
	previous := proxy.PoolSnapshot{State: "ready", ReadyObservations: 2, Version: 1}
	for count := 1; count < 8; count++ {
		ready, state, _, _ := freeProxyServingDecision(previous, count, 10)
		if ready || state != "limited" {
			t.Fatalf("%d validated exits did not enter paced operation: ready=%v state=%s", count, ready, state)
		}
	}
	ready, state, _, _ := freeProxyServingDecision(previous, 0, 10)
	if ready || state == "limited" || state == "ready" {
		t.Fatalf("empty pool remained available: ready=%v state=%s", ready, state)
	}
}

func TestParsePersistedFreeProxyServingSnapshotRestoresReadyHysteresis(t *testing.T) {
	restored := parsePersistedFreeProxyServingSnapshot(`{"state":"ready","serving":true,"mature":12}`)
	if restored.State != "ready" || restored.ReadyObservations != 2 {
		t.Fatalf("restored snapshot = %#v, want durable ready state", restored)
	}
	serving, state, reason, observations := freeProxyServingDecision(restored, 8, 10)
	if !serving || state != "ready" || reason != "" || observations != 2 {
		t.Fatalf("restart decision = serving=%v state=%q reason=%q observations=%d", serving, state, reason, observations)
	}
	if got := parsePersistedFreeProxyServingSnapshot(`{"state":"recovering","serving":false}`); got.State != "" {
		t.Fatalf("recovering state restored as ready: %#v", got)
	}
}
