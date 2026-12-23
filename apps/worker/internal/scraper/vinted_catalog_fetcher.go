package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"vintrack-worker/internal/market"
	"vintrack-worker/internal/model"

	http "github.com/bogdanfinn/fhttp"
)

type VintedCatalogFetcher struct{}

// errCatalogRegionMismatch marks a 200 catalog response whose prices are in a
// different currency than the requested regional domain, which means the exit
// was routed to another Vinted region.
var errCatalogRegionMismatch = errors.New("catalog region mismatch")

func (VintedCatalogFetcher) Name() string {
	return "live"
}

func (VintedCatalogFetcher) RequiresNetwork() bool {
	return true
}

func (VintedCatalogFetcher) FetchCatalog(ctx context.Context, client *Client, apiURL string, domain string) ([]model.VintedItem, int, error) {
	if client == nil {
		return nil, 0, fmt.Errorf("live catalog fetcher requires a client")
	}

	var generation uint64
	return fetchCatalogWithSessionRetry(
		func() error {
			client.resetWarmIfGeneration(domain, generation)
			if err := client.EnsureWarmContext(ctx, domain); err != nil {
				return fmt.Errorf("session rewarm %s via %s: %w", domain, client.ProxyLabel(), err)
			}
			return nil
		},
		func() ([]model.VintedItem, int, error) {
			for {
				if err := client.EnsureWarmContext(ctx, domain); err != nil {
					return nil, statusCodeFromError(err), fmt.Errorf("warmup %s via %s: %w", domain, client.ProxyLabel(), err)
				}
				client.sessionMu.RLock()
				client.warmedMu.Lock()
				warmed := client.warmed[domain]
				generation = client.warmGenerations[domain]
				client.warmedMu.Unlock()
				if !warmed {
					client.sessionMu.RUnlock()
					continue
				}
				// Pin the jar until this response is consumed. A reset may
				// invalidate the generation, but cannot replace its cookies yet.
				items, status, err := fetchCatalogAttempt(ctx, client, apiURL, domain)
				client.sessionMu.RUnlock()
				return items, status, err
			}
		},
	)
}

func fetchCatalogWithSessionRetry(
	rewarm func() error,
	attempt func() ([]model.VintedItem, int, error),
) ([]model.VintedItem, int, error) {
	items, status, err := attempt()
	if err != nil || (status != 401 && status != 403) {
		return items, status, err
	}
	if err := rewarm(); err != nil {
		return nil, statusCodeFromError(err), err
	}
	return attempt()
}

func fetchCatalogAttempt(ctx context.Context, client *Client, initialURL string, domain string) ([]model.VintedItem, int, error) {
	// The caller verified readiness while pinning this session. A concurrent
	// reset can now invalidate its flags without changing this attempt's jar.
	reqURL := initialURL
	lastRedirectStatus := 0
	for redirects := 0; redirects < 3; redirects++ {
		req, err := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header = newCatalogAPIHeaders(domain, client.catalogAnonID(domain))

		resp, err := client.HttpClient.Do(req)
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
				return nil, resp.StatusCode, nil
			}

			nextURL, err := resolveRedirectURL(reqURL, location)
			if err != nil {
				return nil, 0, err
			}
			// Only same-site HTTPS redirects are followed. Anything else (a
			// challenge, login, or foreign host) is reported as the HTTP result
			// without another request so it is never retried on other exits.
			if !catalogRedirectAllowed(initialURL, nextURL, domain) {
				return nil, resp.StatusCode, nil
			}
			lastRedirectStatus = resp.StatusCode
			reqURL = nextURL
			continue
		}

		if resp.StatusCode != 200 {
			statusCode := resp.StatusCode
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			client.FlushTrackedTraffic()
			return nil, statusCode, nil
		}

		limitedReader := io.LimitReader(resp.Body, maxAPIResponseBytes)
		var data model.VintedResponse
		if err := json.NewDecoder(limitedReader).Decode(&data); err != nil {
			resp.Body.Close()
			client.FlushTrackedTraffic()
			return nil, 0, fmt.Errorf("json decode: %w", err)
		}
		resp.Body.Close()
		client.FlushTrackedTraffic()
		normalizeCatalogItems(data.Items)
		if err := validateCatalogCurrency(domain, data.Items); err != nil {
			return nil, 200, err
		}
		return data.Items, 200, nil
	}
	// Redirect budget exhausted: report the last 3xx as an HTTP result rather
	// than a retryable transport error.
	return nil, lastRedirectStatus, nil
}

// catalogRedirectAllowed reports whether a catalog redirect stays on HTTPS and
// on the original request host or the region's site/API host.
func catalogRedirectAllowed(originalURL, nextURL, domain string) bool {
	next, err := url.Parse(nextURL)
	if err != nil || !strings.EqualFold(next.Scheme, "https") {
		return false
	}
	host := strings.ToLower(next.Hostname())
	if host == "" {
		return false
	}
	if original, err := url.Parse(originalURL); err == nil {
		if originalHost := strings.ToLower(original.Hostname()); originalHost != "" && host == originalHost {
			return true
		}
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		return false
	}
	return host == domain || host == strings.ToLower(catalogAPIHost(domain))
}

func validateCatalogCurrency(domain string, items []model.VintedItem) error {
	expected := model.DomainCurrency(domain)
	if expected == "" {
		return nil
	}
	for _, item := range items {
		currency := strings.ToUpper(strings.TrimSpace(item.Price.Currency))
		if currency != "" && currency != expected {
			return fmt.Errorf("catalog currency mismatch for %s: got %s, want %s: %w", domain, currency, expected, errCatalogRegionMismatch)
		}
		if item.TotalItemPrice != nil {
			currency = strings.ToUpper(strings.TrimSpace(item.TotalItemPrice.Currency))
			if currency != "" && currency != expected {
				return fmt.Errorf("catalog total currency mismatch for %s: got %s, want %s: %w", domain, currency, expected, errCatalogRegionMismatch)
			}
		}
	}
	return nil
}

func normalizeCatalogItems(items []model.VintedItem) {
	for index := range items {
		item := &items[index]
		if item.BrandTitle == "" {
			item.BrandTitle = item.ItemBox.FirstLine
		}
		if item.SizeTitle != "" && item.Condition != "" {
			continue
		}

		separator := strings.LastIndex(item.ItemBox.SecondLine, " · ")
		if separator < 0 {
			// Listings without a size, such as phones, games or graphics
			// cards, only carry their condition on this line.
			line := strings.TrimSpace(item.ItemBox.SecondLine)
			if item.Condition == "" && market.ParseCondition(line) != market.ConditionUnknown {
				item.Condition = line
			} else if item.SizeTitle == "" {
				item.SizeTitle = line
			}
			continue
		}
		if item.SizeTitle == "" {
			item.SizeTitle = strings.TrimSpace(item.ItemBox.SecondLine[:separator])
		}
		if item.Condition == "" {
			item.Condition = strings.TrimSpace(item.ItemBox.SecondLine[separator+len(" · "):])
		}
	}
}
