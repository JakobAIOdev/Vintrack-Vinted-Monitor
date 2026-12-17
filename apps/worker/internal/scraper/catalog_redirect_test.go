package scraper

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	http "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
)

// redirectTestHTTPClient returns 3xx responses to the caller instead of letting
// fhttp follow them, so the catalog fetcher's own redirect handling is tested.
type redirectTestHTTPClient struct {
	tls_client.HttpClient
	transport sessionTestTransport
}

func (c *redirectTestHTTPClient) Do(req *http.Request) (*http.Response, error) {
	client := &http.Client{
		Jar:       c.GetCookieJar(),
		Transport: c.transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client.Do(req)
}

func newRedirectTestClient(t *testing.T, transport sessionTestTransport) *Client {
	t.Helper()
	client, err := NewClient("", nil)
	if err != nil {
		t.Fatal(err)
	}
	client.HttpClient = &redirectTestHTTPClient{HttpClient: client.HttpClient, transport: transport}
	t.Cleanup(client.Close)
	return client
}

func redirectTestResponse(req *http.Request, status int, location string, body string) *http.Response {
	header := make(http.Header)
	if location != "" {
		header.Set("Location", location)
	}
	return &http.Response{
		StatusCode: status, Header: header, Request: req,
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

func TestFetchCatalogAttemptRedirectHandling(t *testing.T) {
	const domain = "www.vinted.de"
	const catalogURL = "https://www.vinted.de/api/v2/catalog/items?page=1&per_page=96"

	cases := []struct {
		name         string
		respond      func(call int32, req *http.Request) *http.Response
		wantRequests int32
		wantStatus   int
		wantItems    bool
	}{
		{
			name: "foreign host is not followed",
			respond: func(_ int32, req *http.Request) *http.Response {
				return redirectTestResponse(req, 302, "https://other.example/x", "")
			},
			wantRequests: 1, wantStatus: 302,
		},
		{
			name: "same host over http is not followed",
			respond: func(_ int32, req *http.Request) *http.Response {
				return redirectTestResponse(req, 302, "http://www.vinted.de/x", "")
			},
			wantRequests: 1, wantStatus: 302,
		},
		{
			name: "relative same-site redirect is followed",
			respond: func(call int32, req *http.Request) *http.Response {
				if call == 1 {
					return redirectTestResponse(req, 302, "/api/v2/catalog/items?page=1", "")
				}
				return redirectTestResponse(req, 200, "", `{"items":[]}`)
			},
			wantRequests: 2, wantStatus: 200, wantItems: true,
		},
		{
			name: "redirect budget exhausted is an HTTP result",
			respond: func(call int32, req *http.Request) *http.Response {
				return redirectTestResponse(req, 302, "https://www.vinted.de/api/v2/catalog/items?loop=1", "")
			},
			wantRequests: 3, wantStatus: 302,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			client := newRedirectTestClient(t, func(req *http.Request) (*http.Response, error) {
				call := requests.Add(1)
				return tc.respond(call, req), nil
			})
			items, status, err := fetchCatalogAttempt(context.Background(), client, catalogURL, domain)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := requests.Load(); got != tc.wantRequests {
				t.Fatalf("requests=%d, want %d", got, tc.wantRequests)
			}
			if status != tc.wantStatus {
				t.Fatalf("status=%d, want %d", status, tc.wantStatus)
			}
			if tc.wantItems != (items != nil) {
				t.Fatalf("items=%v, wantItems=%v", items, tc.wantItems)
			}
			result := catalogFetchResult{items: items, status: status, err: err}
			if status != 200 {
				if retryableCatalogTransportResult(result) {
					t.Fatal("redirect result must not be retried on another client")
				}
				if code := catalogFailureCode(status, err); code != proxyErrorHTTP {
					t.Fatalf("failure code=%s, want %s", code, proxyErrorHTTP)
				}
			}
		})
	}
}

func TestCatalogRedirectAllowed(t *testing.T) {
	cases := []struct {
		original, next, domain string
		want                   bool
	}{
		{"https://www.vinted.de/api/v2/catalog/items", "https://www.vinted.de/api/v2/catalog/items?x=1", "www.vinted.de", true},
		{"https://www.vinted.de/api/v2/catalog/items", "https://WWW.VINTED.DE/x", "www.vinted.de", true},
		{"https://www.vinted.de/api/v2/catalog/items", "http://www.vinted.de/x", "www.vinted.de", false},
		{"https://www.vinted.de/api/v2/catalog/items", "https://other.example/x", "www.vinted.de", false},
		{"https://www.vinted.de/api/v2/catalog/items", "https://api.vinted.de/x", "www.vinted.de", true},
		{"https://www.vinted.de/api/v2/catalog/items", "https://evil.vinted.de.example/x", "www.vinted.de", false},
		{"https://api.www.vinted.com/api/v2/catalog/items", "https://www.vinted.com/x", "www.vinted.com", true},
		{"https://www.vinted.com/api/v2/catalog/items", "https://api.www.vinted.com/x", "www.vinted.com", true},
		{"https://www.vinted.com/api/v2/catalog/items", "https://api.vinted.com/x", "www.vinted.com", false},
		{"https://www.vinted.de/api/v2/catalog/items", "javascript:alert(1)", "www.vinted.de", false},
	}
	for _, tc := range cases {
		if got := catalogRedirectAllowed(tc.original, tc.next, tc.domain); got != tc.want {
			t.Errorf("catalogRedirectAllowed(%q, %q, %q)=%v, want %v", tc.original, tc.next, tc.domain, got, tc.want)
		}
	}
}
