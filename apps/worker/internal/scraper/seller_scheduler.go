package scraper

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// SellerEnrichmentScheduler keeps independent FIFO lanes per domain and proxy
// source. A noisy monitor/source can therefore consume at most every Nth slot.
type SellerEnrichmentScheduler struct {
	input           chan enrichmentJob
	backgroundInput chan enrichmentJob
	work            chan enrichmentJob
	oldestNanos     atomic.Int64
	// strictRetryOldestNanos and backgroundOldestNanos mirror oldestNanos for
	// the other two priority classes so operators can tell a growing
	// strict-retry backlog (seller data still missing near the alert
	// deadline) apart from a growing background backlog (best-effort cache
	// refreshes and non-blocking enrichment retries), instead of only seeing the
	// foreground age that QueueAge already reports.
	strictRetryOldestNanos atomic.Int64
	backgroundOldestNanos  atomic.Int64
	// leftover holds the jobs that were still queued in lanes when Run
	// returned. It is written only by Run and read by DrainPending after Run
	// has finished.
	leftover []enrichmentJob
}

func NewSellerEnrichmentScheduler(capacity int, workers int) *SellerEnrichmentScheduler {
	if capacity < 1 {
		capacity = 4096
	}
	if workers < 1 {
		workers = 24
	}
	return &SellerEnrichmentScheduler{
		input:           make(chan enrichmentJob, capacity),
		backgroundInput: make(chan enrichmentJob, capacity),
		// Keep dispatch unbuffered so queued background work cannot be prefetched
		// into a hidden worker-sized buffer ahead of a newly detected alert.
		work: make(chan enrichmentJob),
	}
}

func (s *SellerEnrichmentScheduler) Submit(ctx context.Context, job enrichmentJob) bool {
	if job.enqueuedAt.IsZero() {
		job.enqueuedAt = time.Now()
	}
	input := s.input
	if job.backgroundOnly {
		input = s.backgroundInput
	}
	select {
	case input <- job:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *SellerEnrichmentScheduler) Work() <-chan enrichmentJob { return s.work }

// DrainPending returns every job that was never handed to a worker: the jobs
// left in lanes when Run returned plus anything still buffered in the input
// channels. It is only valid after Run has returned (or if Run never started),
// and the caller must synchronize with Run's exit, e.g. through a WaitGroup.
func (s *SellerEnrichmentScheduler) DrainPending() []enrichmentJob {
	pending := append([]enrichmentJob(nil), s.leftover...)
	s.leftover = nil
	for _, input := range []chan enrichmentJob{s.input, s.backgroundInput} {
		for drained := false; !drained; {
			select {
			case job := <-input:
				pending = append(pending, job)
			default:
				drained = true
			}
		}
	}
	return pending
}

func (s *SellerEnrichmentScheduler) QueueAge(now time.Time) time.Duration {
	return ageFromNanos(s.oldestNanos.Load(), now)
}

// StrictRetryQueueAge reports how long the oldest queued strict-filter retry
// has been waiting. Strict retries already have their own bounded schedule
// (5s/20s/60s, then the alert deadline); this is purely observability so a
// growing backlog here is visible before it starts costing missed alerts.
func (s *SellerEnrichmentScheduler) StrictRetryQueueAge(now time.Time) time.Duration {
	return ageFromNanos(s.strictRetryOldestNanos.Load(), now)
}

// BackgroundQueueAge reports how long the oldest queued background
// (best-effort, non-alerting) enrichment job has been waiting.
func (s *SellerEnrichmentScheduler) BackgroundQueueAge(now time.Time) time.Duration {
	return ageFromNanos(s.backgroundOldestNanos.Load(), now)
}

func storeOldestNanos(field *atomic.Int64, t time.Time) {
	if t.IsZero() {
		field.Store(0)
	} else {
		field.Store(t.UnixNano())
	}
}

func ageFromNanos(nanos int64, now time.Time) time.Duration {
	if nanos == 0 {
		return 0
	}
	age := now.Sub(time.Unix(0, nanos))
	if age < 0 {
		return 0
	}
	return age
}

func (s *SellerEnrichmentScheduler) Run(ctx context.Context) {
	type lane struct {
		key  string
		jobs []enrichmentJob
	}
	lanes := make([]lane, 0, 16)
	laneIndex := make(map[string]int)
	nextLane := 0
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	defer close(s.work)
	defer func() {
		leftover := make([]enrichmentJob, 0)
		for i := range lanes {
			leftover = append(leftover, lanes[i].jobs...)
		}
		s.leftover = leftover
	}()

	refreshOldest := func() {
		var oldestForeground, oldestStrict, oldestBackground time.Time
		now := time.Now()
		for i := range lanes {
			if len(lanes[i].jobs) == 0 {
				continue
			}
			job := lanes[i].jobs[0]
			if !job.readyAt.IsZero() && job.readyAt.After(now) {
				continue
			}
			switch {
			case strings.HasPrefix(lanes[i].key, "background:"):
				if oldestBackground.IsZero() || job.enqueuedAt.Before(oldestBackground) {
					oldestBackground = job.enqueuedAt
				}
			case strings.HasPrefix(lanes[i].key, "strict-retry:"):
				if oldestStrict.IsZero() || job.enqueuedAt.Before(oldestStrict) {
					oldestStrict = job.enqueuedAt
				}
			default:
				if oldestForeground.IsZero() || job.enqueuedAt.Before(oldestForeground) {
					oldestForeground = job.enqueuedAt
				}
			}
		}
		storeOldestNanos(&s.oldestNanos, oldestForeground)
		storeOldestNanos(&s.strictRetryOldestNanos, oldestStrict)
		storeOldestNanos(&s.backgroundOldestNanos, oldestBackground)
	}

	add := func(job enrichmentJob) {
		// A lane is scoped to one monitor as well as its transport. Without the
		// monitor ID, one broad high-frequency search can place thousands of
		// lookups ahead of every other member using the same regional pool.
		key := fmt.Sprintf("%s:%d", job.proxySource, job.monitor.ID)
		if job.enricher != nil {
			key = job.enricher.domain + ":" + key
		}
		if job.backgroundOnly {
			key = "background:" + key
		} else if job.strictAttempt > 0 {
			key = "strict-retry:" + key
		}
		if index, ok := laneIndex[key]; ok {
			insertAt := len(lanes[index].jobs)
			if job.readyAt.IsZero() {
				for i, queued := range lanes[index].jobs {
					if !queued.readyAt.IsZero() {
						insertAt = i
						break
					}
				}
			} else {
				for i, queued := range lanes[index].jobs {
					if !queued.readyAt.IsZero() && job.readyAt.Before(queued.readyAt) {
						insertAt = i
						break
					}
				}
			}
			lanes[index].jobs = append(lanes[index].jobs, enrichmentJob{})
			copy(lanes[index].jobs[insertAt+1:], lanes[index].jobs[insertAt:])
			lanes[index].jobs[insertAt] = job
		} else {
			laneIndex[key] = len(lanes)
			lanes = append(lanes, lane{key: key, jobs: []enrichmentJob{job}})
		}
		refreshOldest()
	}

	removeEmptyLane := func(index int) {
		delete(laneIndex, lanes[index].key)
		lanes = append(lanes[:index], lanes[index+1:]...)
		for i := index; i < len(lanes); i++ {
			laneIndex[lanes[i].key] = i
		}
		if len(lanes) == 0 {
			nextLane = 0
		} else if nextLane >= len(lanes) {
			nextLane = 0
		}
	}

	for {
		// Ingest an already-waiting foreground job before choosing the next
		// worker assignment, but only once per iteration: looping here with
		// `continue` until s.input goes empty let a steady stream of new
		// arrivals win this branch forever on a busy system, so the loop never
		// reached the dispatch select below and nothing was handed to a worker.
		// Background producers use a separate bounded input so cache refreshes
		// and retries cannot sit in front of a fresh alert.
		select {
		case job := <-s.input:
			add(job)
		default:
		}

		var next enrichmentJob
		var output chan enrichmentJob
		selectedLane := -1
		selectedPriority := 3
		now := time.Now()
		for offset := 0; offset < len(lanes); offset++ {
			index := (nextLane + offset) % len(lanes)
			if len(lanes[index].jobs) == 0 {
				continue
			}
			candidate := lanes[index].jobs[0]
			if !candidate.readyAt.IsZero() && candidate.readyAt.After(now) {
				continue
			}
			priority := enrichmentPriority(candidate, now)
			if priority >= selectedPriority {
				continue
			}
			next = candidate
			selectedLane = index
			selectedPriority = priority
			output = s.work
			if priority == 0 {
				break
			}
		}

		select {
		case <-ctx.Done():
			return
		case job := <-s.input:
			add(job)
		case job := <-s.backgroundInput:
			add(job)
		case output <- next:
			lanes[selectedLane].jobs = lanes[selectedLane].jobs[1:]
			nextLane = selectedLane + 1
			if len(lanes[selectedLane].jobs) == 0 {
				removeEmptyLane(selectedLane)
			}
			refreshOldest()
		case <-ticker.C:
		}
	}
}

// strictRetryStarvationAge bounds how long a ready strict-retry or background
// job can keep losing the dispatch pick to fresh priority-0 foreground work.
// A busy fleet produces a near-continuous stream of foreground jobs, and pure
// priority selection has no natural end to that stream, so without aging a
// lower-priority job that is ready right now could still never be chosen.
// The bound is well under the 5s first strict-retry delay so a promoted job
// is dispatched long before its own next scheduled attempt would fire.
const strictRetryStarvationAge = 3 * time.Second

func enrichmentPriority(job enrichmentJob, now time.Time) int {
	priority := 0
	switch {
	case job.backgroundOnly:
		priority = 2
	case job.strictAttempt > 0:
		priority = 1
	}
	if priority > 0 && !job.readyAt.IsZero() && now.Sub(job.readyAt) >= strictRetryStarvationAge {
		return 0
	}
	return priority
}
