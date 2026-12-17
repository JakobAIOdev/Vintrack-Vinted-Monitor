package scraper

import (
	"context"
	"errors"
	"fmt"
	"time"

	"vintrack-worker/internal/model"
)

type catalogFetchResult struct {
	items    []model.VintedItem
	status   int
	err      error
	client   *Client
	duration time.Duration
	attempts []catalogFetchAttempt
	// neverStarted marks a fetch that ended before any request was launched
	// because no client could be acquired.
	neverStarted bool
}

type catalogFetchAttempt struct {
	status   int
	err      error
	client   *Client
	duration time.Duration
}

func (e *Engine) fetchCatalogHedged(ctx context.Context, pool *ClientPool, apiURL string, domain string) catalogFetchResult {
	hedgeDelay := time.Duration(getEnvInt("CATALOG_HEDGE_DELAY_MS", 250)) * time.Millisecond
	return e.fetchCatalogHedgedWithDelay(ctx, pool, apiURL, domain, hedgeDelay)
}

func (e *Engine) fetchCatalogHedgedWithDelay(ctx context.Context, pool *ClientPool, apiURL string, domain string, hedgeDelay time.Duration) catalogFetchResult {
	return e.fetchCatalogHedgedWithCapacity(ctx, pool, apiURL, domain, hedgeDelay, true)
}

func (e *Engine) fetchCatalogHedgedWithCapacity(ctx context.Context, pool *ClientPool, apiURL string, domain string, hedgeDelay time.Duration, allowHedge bool) catalogFetchResult {
	return e.fetchCatalogHedgedWithPrimary(ctx, pool, apiURL, domain, hedgeDelay, allowHedge, nil)
}

func (e *Engine) fetchCatalogHedgedWithPrimary(ctx context.Context, pool *ClientPool, apiURL string, domain string, hedgeDelay time.Duration, allowHedge bool, admittedPrimary *Client) catalogFetchResult {
	if pool == nil {
		startedAt := time.Now()
		items, status, err := e.fetcher.FetchCatalog(ctx, nil, apiURL, domain)
		return catalogFetchResult{items: items, status: status, err: err, duration: time.Since(startedAt)}
	}

	maxAttempts := getEnvInt("CATALOG_MAX_ATTEMPTS", 5)
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	if pool.Size() < maxAttempts {
		maxAttempts = pool.Size()
	}
	// An admitted primary can outlive its pool entry when Reconcile drains the
	// pool concurrently. Keep at least one buffered result slot so the primary
	// attempt goroutine can always deliver its result and exit.
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	attempted := make(map[*Client]bool, maxAttempts)
	primary := admittedPrimary
	if primary == nil {
		var acquireErr error
		primary, acquireErr = acquireCatalogPrimary(ctx, pool, attempted)
		if acquireErr != nil {
			return catalogFetchResult{err: acquireErr, neverStarted: true}
		}
	}

	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan catalogFetchResult, maxAttempts)
	launch := func(client *Client) {
		attempted[client] = true
		go func() {
			startedAt := time.Now()
			items, status, err := e.fetcher.FetchCatalog(requestCtx, client, apiURL, domain)
			duration := time.Since(startedAt)
			pool.Report(client, status, duration, err)
			results <- catalogFetchResult{
				items: items, status: status, err: err, client: client, duration: duration,
			}
		}()
	}

	launch(primary)
	launched := 1
	completed := 0
	if hedgeDelay < 0 {
		hedgeDelay = 0
	}
	timer := time.NewTimer(hedgeDelay)
	defer timer.Stop()
	hedgeTimer := timer.C
	if !allowHedge {
		timer.Stop()
		hedgeTimer = nil
	}
	rearmHedge := func() {
		if !allowHedge || launched >= maxAttempts {
			hedgeTimer = nil
			return
		}
		timer.Reset(hedgeDelay)
		hedgeTimer = timer.C
	}

	launchNext := func(sequentialRetry bool) bool {
		if !allowHedge && !sequentialRetry {
			return false
		}
		if launched >= maxAttempts || ctx.Err() != nil {
			return false
		}
		next := pool.AcquireExcluding(attempted)
		if next == nil && sequentialRetry {
			wait := 250 * time.Millisecond
			if deadline, ok := ctx.Deadline(); ok {
				wait = min(wait, time.Until(deadline))
			}
			if wait > 0 {
				next, _, _ = pool.AcquireWithAdmission(ctx, attempted, wait)
			}
		}
		if next == nil {
			return false
		}
		launched++
		launch(next)
		return true
	}

	last := catalogFetchResult{}
	attempts := make([]catalogFetchAttempt, 0, maxAttempts)
	for completed < launched {
		select {
		case result := <-results:
			completed++
			last = result
			attempts = append(attempts, catalogFetchAttempt{
				status: result.status, err: result.err, client: result.client, duration: result.duration,
			})
			if result.err == nil && result.status == 200 {
				result.attempts = attempts
				return result
			}
			// Pressure disables speculative parallel work, not a bounded retry
			// after the sole in-flight request failed. Every replacement still
			// passes the pool's shared admission budget and original deadline.
			sequentialRetry := completed == launched && retryableCatalogTransportResult(result)
			if launchNext(sequentialRetry) && hedgeTimer == nil {
				rearmHedge()
			}
		case <-hedgeTimer:
			hedgeTimer = nil
			if launchNext(false) {
				rearmHedge()
			}
		case <-ctx.Done():
			if last.err == nil {
				last.err = ctx.Err()
			}
			last.attempts = attempts
			return last
		}
	}

	last.attempts = attempts
	return last
}

func retryableCatalogTransportResult(result catalogFetchResult) bool {
	if result.status >= 500 && result.status < 600 {
		return true
	}
	return result.status == 0 && result.err != nil &&
		!errors.Is(result.err, context.Canceled) && !isProxyAuthenticationError(result.err)
}

func acquireCatalogPrimary(ctx context.Context, pool *ClientPool, excluded map[*Client]bool) (*Client, error) {
	if pool == nil || pool.Size() == 0 {
		return nil, fmt.Errorf("no healthy catalog client available")
	}

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if client := pool.AcquireExcluding(excluded); client != nil {
			return client, nil
		}
		if waitErr := pool.WaitError(); waitErr != nil {
			return nil, waitErr
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
