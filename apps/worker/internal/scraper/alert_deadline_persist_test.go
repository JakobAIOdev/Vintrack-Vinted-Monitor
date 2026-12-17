package scraper

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"vintrack-worker/internal/model"
	"vintrack-worker/internal/proxy"
)

func TestPersistsPastDeadline(t *testing.T) {
	cases := []struct {
		name string
		job  enrichmentJob
		want bool
	}{
		{name: "normal", job: enrichmentJob{}, want: true},
		{name: "alert after enrich", job: enrichmentJob{alertAfterEnrich: true}, want: true},
		{name: "refresh only", job: enrichmentJob{refreshOnly: true}, want: false},
		{name: "strict seller match", job: enrichmentJob{requireSellerMatch: true}, want: false},
		{name: "background only", job: enrichmentJob{backgroundOnly: true}, want: false},
	}
	for _, tc := range cases {
		if got := persistsPastDeadline(tc.job); got != tc.want {
			t.Errorf("%s: persistsPastDeadline=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func itemRowExists(t *testing.T, db *sql.DB, itemID int64, monitorID int) bool {
	t.Helper()
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM items WHERE id = $1 AND monitor_id = $2)`, itemID, monitorID).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	return exists
}

func TestEnrichAndPersistSavesClaimedItemPastDeadline(t *testing.T) {
	db, store, monitor := newCatalogBaselineTestMonitor(t, "camera", false)
	engine := &Engine{
		db: store, serverProxy: &proxy.Manager{}, fetcher: networkFetcherMustNotRun{t: t},
		jobsCtx: context.Background(),
	}
	base := time.Now().UnixNano() % 1_000_000_000
	newJob := func(id int64, strict bool) enrichmentJob {
		return enrichmentJob{
			ctx: context.Background(),
			item: model.Item{
				ID: id, MonitorID: monitor.ID, Title: "Camera", Price: "10 PLN",
				FoundAt: time.Now().Add(-3 * time.Minute),
			},
			vintedItem:         model.VintedItem{ID: id},
			monitor:            monitor,
			proxySource:        "server",
			requireSellerMatch: strict,
		}
	}

	normal := newJob(base+1, false)
	engine.enrichAndPersist(normal)
	if !itemRowExists(t, db, normal.item.ID, monitor.ID) {
		t.Fatal("late non-strict item was not persisted")
	}

	strict := newJob(base+2, true)
	engine.enrichAndPersist(strict)
	if itemRowExists(t, db, strict.item.ID, monitor.ID) {
		t.Fatal("late strict item must not be persisted")
	}
}
