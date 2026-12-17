package vinted

import (
	"errors"
	"fmt"
	"testing"
	"time"

	http "github.com/bogdanfinn/fhttp"
)

func TestParseRetryAfterReadsSecondsAndDatesOnly(t *testing.T) {
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	tests := map[string]time.Duration{
		"":                              0,
		"120":                           2 * time.Minute,
		" 30 ":                          30 * time.Second,
		"0":                             0,
		"-5":                            0,
		"soon":                          0,
		"99999999999999999999":          0,
		"Tue, 01 Dec 2026 12:05:00 GMT": 5 * time.Minute,
		"Tue, 01 Dec 2026 11:00:00 GMT": 0,
	}
	for value, want := range tests {
		if got := parseRetryAfter(value, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestRetryAfterIsKeptOnlyForRateLimits(t *testing.T) {
	header := http.Header{"Retry-After": {"90"}}
	limited := fmt.Errorf("account warmup: %w", withRetryAfter(vintedHTTPError("session warmup", http.StatusTooManyRequests, ""), header))
	if got := UpstreamRetryAfter(limited); got != 90*time.Second {
		t.Fatalf("rate limit wait = %v, want 90s", got)
	}
	unavailable := withRetryAfter(vintedHTTPError("session warmup", http.StatusServiceUnavailable, ""), header)
	if got := UpstreamRetryAfter(unavailable); got != 0 {
		t.Fatalf("wait of a non-rate-limit answer = %v, want 0", got)
	}
	if got := UpstreamRetryAfter(errors.New("synthetic")); got != 0 {
		t.Fatalf("wait of an untyped error = %v, want 0", got)
	}
}
