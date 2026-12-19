package vinted

import (
	"errors"
	"testing"

	http "github.com/bogdanfinn/fhttp"
)

// These tests answer the warmup from a scripted in-memory transport. No
// request leaves the process; every token and URL is synthetic.

func redirectTo(location string) fakeHTTPResult {
	return fakeHTTPResult{status: http.StatusFound, headers: http.Header{"Location": {location}}}
}

const warmupPage = `<html><head><meta name="csrf-token" content="synthetic-csrf"></head></html>`

func TestWarmupFollowsALocaleRedirectItself(t *testing.T) {
	client, transport := testClient(
		redirectTo("/?locale=cs"),
		fakeHTTPResult{status: 200, body: warmupPage},
	)

	if err := client.WarmUp(); err != nil {
		t.Fatalf("warmup with one redirect failed: %v", err)
	}
	if len(transport.requests) != 2 || transport.requests[1].URL.String() != "https://www.vinted.cz/?locale=cs" {
		t.Fatalf("requests = %d, last = %v", len(transport.requests), transport.requests[len(transport.requests)-1].URL)
	}
	if client.csrfToken != "synthetic-csrf" {
		t.Fatal("warmup did not read the page it was redirected to")
	}
	if !transport.followRedirect {
		t.Fatal("the client's redirect policy was not restored")
	}
}

func TestWarmupRedirectFailuresAreTypedAndBounded(t *testing.T) {
	tests := []struct {
		name         string
		results      []fakeHTTPResult
		wantReason   string
		wantRequests int
	}{
		{
			name:         "loop through the session refresh page",
			results:      []fakeHTTPResult{redirectTo("/session-refresh?ref_url=%2F"), redirectTo("https://www.vinted.cz/")},
			wantReason:   "loop",
			wantRequests: 2,
		},
		{
			name:         "self redirect",
			results:      []fakeHTTPResult{redirectTo("/")},
			wantReason:   "loop",
			wantRequests: 1,
		},
		{
			name: "endless distinct redirects",
			results: []fakeHTTPResult{
				redirectTo("/a"), redirectTo("/b"), redirectTo("/c"), redirectTo("/d"),
				redirectTo("/e"), redirectTo("/f"), redirectTo("/g"), redirectTo("/h"),
				redirectTo("/i"), redirectTo("/j"), redirectTo("/k"),
			},
			wantReason:   "too_many",
			wantRequests: maxWarmupRedirects + 1,
		},
		{
			name:         "redirect without a location",
			results:      []fakeHTTPResult{{status: http.StatusFound}},
			wantReason:   "missing_location",
			wantRequests: 1,
		},
		{
			name:         "redirect to another site",
			results:      []fakeHTTPResult{redirectTo("https://synthetic.example/")},
			wantReason:   "off_domain",
			wantRequests: 1,
		},
		{
			name:         "redirect to plain http",
			results:      []fakeHTTPResult{redirectTo("http://www.vinted.cz/")},
			wantReason:   "off_domain",
			wantRequests: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, transport := testClient(tt.results...)

			err := client.WarmUp()
			var redirectErr *WarmupRedirectError
			if !errors.As(err, &redirectErr) || !IsWarmupRedirectFailure(err) {
				t.Fatalf("err = %v, want a WarmupRedirectError", err)
			}
			if redirectErr.Reason != tt.wantReason {
				t.Fatalf("reason = %q, want %q", redirectErr.Reason, tt.wantReason)
			}
			if len(transport.requests) != tt.wantRequests {
				t.Fatalf("requests = %d, want %d", len(transport.requests), tt.wantRequests)
			}
			if !transport.followRedirect {
				t.Fatal("the client's redirect policy was not restored")
			}
			if client.warmedUp {
				t.Fatal("a failed warmup counted as warmed up")
			}
		})
	}
}

func TestRefreshWithARedirectLoopingWarmupSendsNoRefresh(t *testing.T) {
	client, transport := testClient(
		redirectTo("/session-refresh?ref_url=%2F"),
		redirectTo("/"),
	)
	client.session.AccessToken = "synthetic-access"
	client.session.RefreshToken = "synthetic-refresh"

	err := client.RefreshAccessToken()
	if !IsWarmupRedirectFailure(err) {
		t.Fatalf("err = %v, want a warmup redirect failure", err)
	}
	if got := countRequests(transport, "/web/api/auth/refresh"); got != 0 {
		t.Fatalf("refresh requests = %d, want 0", got)
	}
	if len(transport.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(transport.requests))
	}
}
