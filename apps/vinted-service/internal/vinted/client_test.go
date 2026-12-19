package vinted

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"vintrack-vinted/internal/session"

	http "github.com/bogdanfinn/fhttp"
)

type fakeHTTPResult struct {
	status  int
	body    string
	headers http.Header
	cookies []*http.Cookie
	err     error
}

type fakeVintedHTTPClient struct {
	results        []fakeHTTPResult
	requests       []*http.Request
	cookies        []*http.Cookie
	followRedirect bool
}

func (f *fakeVintedHTTPClient) Do(req *http.Request) (*http.Response, error) {
	f.requests = append(f.requests, req)
	if len(f.results) == 0 {
		return nil, errors.New("unexpected HTTP request")
	}
	result := f.results[0]
	f.results = f.results[1:]
	if result.err != nil {
		return nil, result.err
	}
	if len(result.cookies) > 0 {
		f.SetCookies(req.URL, result.cookies)
	}
	return &http.Response{
		StatusCode: result.status,
		Header:     result.headers,
		Body:       io.NopCloser(strings.NewReader(result.body)),
		Request:    req,
	}, nil
}

func (f *fakeVintedHTTPClient) GetCookies(_ *url.URL) []*http.Cookie {
	return f.cookies
}

func (f *fakeVintedHTTPClient) SetCookies(_ *url.URL, cookies []*http.Cookie) {
	f.cookies = append(f.cookies, cookies...)
}

func (f *fakeVintedHTTPClient) GetFollowRedirect() bool {
	return f.followRedirect
}

func (f *fakeVintedHTTPClient) SetFollowRedirect(follow bool) {
	f.followRedirect = follow
}

func testClient(results ...fakeHTTPResult) (*Client, *fakeVintedHTTPClient) {
	httpClient := &fakeVintedHTTPClient{results: results, followRedirect: true}
	return &Client{
		httpClient: httpClient,
		session:    &session.VintedSession{Domain: "www.vinted.cz"},
	}, httpClient
}

func TestParseUserIDFromJWT_Valid(t *testing.T) {
	// JWT with payload: {"sub": "12345"}
	// base64url("{"sub":"12345"}") = eyJzdWIiOiIxMjM0NSJ9
	token := "header.eyJzdWIiOiIxMjM0NSJ9.signature"

	userID, userIDStr := parseUserIDFromJWT(token)
	if userID != 12345 {
		t.Errorf("userID = %d, want 12345", userID)
	}
	if userIDStr != "12345" {
		t.Errorf("userIDStr = %q, want %q", userIDStr, "12345")
	}
}

func TestParseUserIDFromJWT_PrefersSubjectOverAccountID(t *testing.T) {
	token := "header.eyJhY2NvdW50X2lkIjo2Nzg5MCwic3ViIjoiMTIzNDUifQ.signature"

	userID, userIDStr := parseUserIDFromJWT(token)
	if userID != 12345 {
		t.Errorf("userID = %d, want 12345", userID)
	}
	if userIDStr != "12345" {
		t.Errorf("userIDStr = %q, want %q", userIDStr, "12345")
	}
}

func TestParseUserIDFromJWT_PrefersActorSubject(t *testing.T) {
	token := "header.eyJhY2NvdW50X2lkIjo2Nzg5MCwiYWN0Ijp7InN1YiI6IjU0MzIxIn0sInN1YiI6IjEyMzQ1In0.signature"

	userID, _ := parseUserIDFromJWT(token)
	if userID != 54321 {
		t.Errorf("userID = %d, want 54321", userID)
	}
}

func TestParseUserIDFromJWT_FallsBackToAccountID(t *testing.T) {
	token := "header.eyJhY2NvdW50X2lkIjoiNjc4OTAifQ.signature"

	userID, _ := parseUserIDFromJWT(token)
	if userID != 67890 {
		t.Errorf("userID = %d, want 67890", userID)
	}
}

func TestParseUserIDFromJWT_InvalidToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"no dots", "nodots"},
		{"one dot", "one.dot"},
		{"invalid base64", "a.!!!invalid!!!.c"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userID, _ := parseUserIDFromJWT(tt.token)
			if userID != 0 {
				t.Errorf("parseUserIDFromJWT(%q) = %d, want 0", tt.token, userID)
			}
		})
	}
}

func TestParseUserIDFromJWT_NoSubClaim(t *testing.T) {
	// JWT with payload: {"name": "test"} (no sub)
	// base64url({"name":"test"}) = eyJuYW1lIjoidGVzdCJ9
	token := "header.eyJuYW1lIjoidGVzdCJ9.signature"

	userID, _ := parseUserIDFromJWT(token)
	if userID != 0 {
		t.Errorf("userID = %d, want 0 for missing sub claim", userID)
	}
}

func TestLocale(t *testing.T) {
	tests := []struct {
		domain   string
		expected string
	}{
		{"www.vinted.de", "de-DE"},
		{"www.vinted.fr", "fr-FR"},
		{"www.vinted.es", "es-ES"},
		{"www.vinted.it", "it-IT"},
		{"www.vinted.nl", "nl-NL"},
		{"www.vinted.pl", "pl-PL"},
		{"www.vinted.co.uk", "en-GB"},
		{"www.vinted.ie", "en-IE"},
		{"www.vinted.cz", "cs-CZ"},
		{"www.vinted.com", "en-US"},
		{"www.vinted.xyz", "de-DE"}, // fallback
	}

	for _, tt := range tests {
		t.Run(tt.domain, func(t *testing.T) {
			c := &Client{session: &session.VintedSession{Domain: tt.domain}}
			got := c.locale()
			if got != tt.expected {
				t.Errorf("locale() for %q = %q, want %q", tt.domain, got, tt.expected)
			}
		})
	}
}

func TestPortal(t *testing.T) {
	tests := []struct {
		domain   string
		expected string
	}{
		{"www.vinted.de", "de"},
		{"www.vinted.co.uk", "uk"},
		{"www.vinted.ie", "ie"},
		{"www.vinted.cz", "cz"},
	}

	for _, tt := range tests {
		t.Run(tt.domain, func(t *testing.T) {
			c := &Client{session: &session.VintedSession{Domain: tt.domain}}
			if got := c.portal(); got != tt.expected {
				t.Errorf("portal() for %q = %q, want %q", tt.domain, got, tt.expected)
			}
		})
	}
}

func TestNormalizeFilterOptionsPayload(t *testing.T) {
	payload := filterOptionsPayload{
		Options: []filterOptionEntry{
			{ID: float64(10), Title: "PlayStation 5"},
			{Value: "20", Label: "PlayStation 2"},
			{ID: float64(10), Name: "Duplicate"},
			{ID: float64(30)},
		},
	}

	options := normalizeFilterOptionsPayload(payload)
	if len(options) != 2 {
		t.Fatalf("got %d options, want 2: %#v", len(options), options)
	}
	if options[0].ID != "10" || options[0].Label != "PlayStation 5" {
		t.Errorf("first option = %#v", options[0])
	}
	if options[1].ID != "20" || options[1].Label != "PlayStation 2" {
		t.Errorf("second option = %#v", options[1])
	}
}

func TestNormalizeFilterOptionsPayload_GatewayBrandSearch(t *testing.T) {
	var payload filterOptionsPayload
	err := json.Unmarshal([]byte(`{
		"options": [
			{"id": "671", "title": "Dior", "type": "default"},
			{"id": "15430438", "title": "Christian Dior", "type": "default"}
		],
		"selected_filters": {"code": "brand", "ids": []}
	}`), &payload)
	if err != nil {
		t.Fatalf("unmarshal gateway fixture: %v", err)
	}

	options := normalizeFilterOptionsPayload(payload)
	if len(options) != 2 {
		t.Fatalf("got %d options, want 2: %#v", len(options), options)
	}
	if options[1].ID != "15430438" || options[1].Label != "Christian Dior" {
		t.Errorf("Christian Dior option = %#v", options[1])
	}
}

func TestBuildGatewayFilterSearchURL(t *testing.T) {
	rawURL := buildGatewayFilterSearchURL(
		"www.vinted.de",
		[]string{"1904", "5"},
		"Christian Dior",
		"brand",
	)
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse gateway filter URL: %v", err)
	}

	if parsed.Host != "www.vinted.de" {
		t.Errorf("host = %q, want www.vinted.de", parsed.Host)
	}
	if parsed.Path != "/web/gateway/svc-filters/filters/search" {
		t.Errorf("path = %q", parsed.Path)
	}
	if got := parsed.Query().Get("filter_search_code"); got != "brand" {
		t.Errorf("filter_search_code = %q, want brand", got)
	}
	if got := parsed.Query().Get("filter_search_text"); got != "Christian Dior" {
		t.Errorf("filter_search_text = %q, want Christian Dior", got)
	}
	if got := parsed.Query().Get("attribute_ids[catalog]"); got != "1904,5" {
		t.Errorf("attribute_ids[catalog] = %q, want 1904,5", got)
	}

	unscopedURL := buildGatewayFilterSearchURL(
		"www.vinted.de",
		nil,
		"Celine",
		"brand",
	)
	unscoped, err := url.Parse(unscopedURL)
	if err != nil {
		t.Fatalf("parse unscoped gateway filter URL: %v", err)
	}
	if unscoped.Query().Has("attribute_ids[catalog]") {
		t.Error("unscoped search unexpectedly contains a catalog attribute")
	}
}

func TestBuildCatalogFilterSearchURL(t *testing.T) {
	rawURL := buildCatalogFilterSearchURL(
		"www.vinted.cz",
		[]string{"97", "97", " 5 "},
		"adidas Originals",
		"brand",
	)
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse catalog filter URL: %v", err)
	}
	if parsed.Host != "api.vinted.cz" || parsed.Path != "/svc-filters/filters/search" {
		t.Errorf("endpoint = %s%s", parsed.Host, parsed.Path)
	}
	if got := parsed.Query().Get("filter_search_code"); got != "brand" {
		t.Errorf("filter_search_code = %q", got)
	}
	if got := parsed.Query().Get("filter_search_text"); got != "adidas Originals" {
		t.Errorf("filter_search_text = %q", got)
	}
	if got := parsed.Query().Get("attribute_ids[catalog]"); got != "97,5" {
		t.Errorf("attribute_ids[catalog] = %q", got)
	}

	unscoped, err := url.Parse(buildCatalogFilterSearchURL("www.vinted.cz", nil, "Celine", "brand"))
	if err != nil {
		t.Fatalf("parse unscoped catalog filter URL: %v", err)
	}
	if unscoped.Query().Has("attribute_ids[catalog]") {
		t.Error("unscoped search unexpectedly contains a catalog attribute")
	}
}

func TestFilterServiceHost(t *testing.T) {
	for domain, want := range map[string]string{
		"www.vinted.de":    "api.vinted.de",
		"vinted.fr":        "api.vinted.fr",
		"WWW.VINTED.CO.UK": "api.vinted.co.uk",
		// The US site is the one market whose API host keeps the www label.
		"www.vinted.com": "api.www.vinted.com",
		"vinted.com":     "api.www.vinted.com",
	} {
		if got := filterServiceHost(domain); got != want {
			t.Errorf("filterServiceHost(%q) = %q, want %q", domain, got, want)
		}
	}
}

func TestParseVintedBrandURL(t *testing.T) {
	tests := []struct {
		name     string
		rawURL   string
		wantID   int64
		wantSlug string
		wantErr  bool
	}{
		{name: "brand page", rawURL: "https://www.vinted.cz/brand/194976-adidas-originals", wantID: 194976, wantSlug: "adidas-originals"},
		{name: "catalog brand page", rawURL: "https://www.vinted.cz/catalog/97-watches/brand/23065-lip?order=newest_first", wantID: 23065, wantSlug: "lip"},
		{name: "US brand page", rawURL: "https://www.vinted.com/brand/53-nike", wantID: 53, wantSlug: "nike"},
		{name: "foreign host", rawURL: "https://example.com/brand/194976-adidas-originals", wantErr: true},
		{name: "US lookalike host", rawURL: "https://www.vinted.com.example.org/brand/53-nike", wantErr: true},
		{name: "http", rawURL: "http://www.vinted.cz/brand/194976-adidas-originals", wantErr: true},
		{name: "userinfo", rawURL: "https://user@www.vinted.cz/brand/194976-adidas-originals", wantErr: true},
		{name: "missing slug", rawURL: "https://www.vinted.cz/brand/194976", wantErr: true},
		{name: "item page", rawURL: "https://www.vinted.cz/items/194976-adidas-originals", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, slug, err := ParseVintedBrandURL(tt.rawURL)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got id=%d slug=%q", id, slug)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseVintedBrandURL() error = %v", err)
			}
			if id != tt.wantID || slug != tt.wantSlug {
				t.Fatalf("got id=%d slug=%q, want id=%d slug=%q", id, slug, tt.wantID, tt.wantSlug)
			}
		})
	}
}

func TestValidateBrandPageHTML(t *testing.T) {
	body := []byte(`<!doctype html><html><head><title>adidas Originals | Vinted</title><link href="https://www.vinted.cz/brand/194976-adidas-originals" rel="canonical"></head><body><h1>adidas Originals</h1></body></html>`)
	brand, err := validateBrandPageHTML(body, "www.vinted.cz", 194976)
	if err != nil {
		t.Fatalf("validateBrandPageHTML() error = %v", err)
	}
	if brand.ID != "194976" || brand.Label != "adidas Originals" {
		t.Fatalf("brand = %#v", brand)
	}
}

func TestValidateBrandPageHTMLAcceptsEnglishTaglineTitle(t *testing.T) {
	body := []byte(`<!doctype html><html><head><title>Nike | Explore Second-Hand Sneakers &amp; Sportswear | Vinted</title><link rel="canonical" href="https://www.vinted.com/brand/53-nike"></head><body><h1>Nike</h1></body></html>`)
	brand, err := validateBrandPageHTML(body, "www.vinted.com", 53)
	if err != nil {
		t.Fatalf("validateBrandPageHTML() error = %v", err)
	}
	if brand.ID != "53" || brand.Label != "Nike" || brand.CanonicalURL != "https://www.vinted.com/brand/53-nike" {
		t.Fatalf("brand = %#v", brand)
	}
}

func TestBrandLabelFromPageTitle(t *testing.T) {
	for title, want := range map[string]string{
		"adidas Originals | Vinted":                    "adidas Originals",
		"Nike | Explore Second-Hand Sneakers | Vinted": "Nike",
		"Nike | Explore Second-Hand Sneakers":          "",
		"Explore Second-Hand Sneakers | Nike | Vinted": "Explore Second-Hand Sneakers",
		"| Vinted": "",
		"Nike":     "",
	} {
		if got := brandLabelFromPageTitle(title); got != want {
			t.Errorf("brandLabelFromPageTitle(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestValidateBrandPageHTMLRejectsInvalidEvidence(t *testing.T) {
	valid := `<!doctype html><html><head><title>LIP | Vinted</title><link rel="canonical" href="https://www.vinted.cz/brand/23065-lip"></head><body><h1>LIP</h1></body></html>`
	tests := []struct {
		name string
		body string
	}{
		{name: "canonical ID mismatch", body: strings.Replace(valid, "23065-lip", "999-lip", 1)},
		{name: "cross domain canonical", body: strings.Replace(valid, "www.vinted.cz", "example.com", 1)},
		{name: "missing title", body: strings.Replace(valid, "<title>LIP | Vinted</title>", "", 1)},
		{name: "label mismatch", body: strings.Replace(valid, "<h1>LIP</h1>", "<h1>Other</h1>", 1)},
		{name: "foreign site title", body: strings.Replace(valid, "LIP | Vinted", "LIP | Example", 1)},
		{name: "tagline before brand", body: strings.Replace(valid, "LIP | Vinted", "Other | LIP | Vinted", 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := validateBrandPageHTML([]byte(tt.body), "www.vinted.cz", 23065); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestSearchBrandsWarmsTheHomepageAndAsksTheFilterService(t *testing.T) {
	client, transport := testClient(
		fakeHTTPResult{status: 200, body: `<meta name="csrf-token" content="csrf">`},
		fakeHTTPResult{status: 200, body: `{"options":[{"id":194976,"title":"adidas Originals"}]}`},
	)

	brands, err := client.SearchBrands([]string{"97"}, "adidas")
	if err != nil {
		t.Fatalf("SearchBrands() error = %v", err)
	}
	if len(brands) != 1 || brands[0].ID != "194976" || brands[0].Label != "adidas Originals" {
		t.Fatalf("SearchBrands() = %#v", brands)
	}
	if len(transport.requests) != 2 {
		t.Fatalf("request count = %d, want 2", len(transport.requests))
	}
	warmup, search := transport.requests[0], transport.requests[1]
	if warmup.URL.Host != "www.vinted.cz" || warmup.URL.Path != "/" {
		t.Errorf("warmup = %s%s, want the marketplace homepage", warmup.URL.Host, warmup.URL.Path)
	}
	if search.URL.Host != "api.vinted.cz" || search.URL.Path != "/svc-filters/filters/search" {
		t.Errorf("search = %s%s", search.URL.Host, search.URL.Path)
	}
	for header, want := range map[string]string{
		"X-Csrf-Token":   "csrf",
		"Origin":         "https://www.vinted.cz",
		"Sec-Fetch-Site": "same-site",
		"Platform":       "web",
		"X-Next-App":     "marketplace-web",
	} {
		if got := search.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestFilterServiceReceivesTheMarketplaceSession(t *testing.T) {
	sess := &session.VintedSession{Domain: "www.vinted.com"}
	client, err := NewClient(sess)
	if err != nil {
		t.Fatal(err)
	}
	marketplaceURL, _ := url.Parse("https://www.vinted.com/")
	filterURL, _ := url.Parse("https://api.www.vinted.com/")
	otherMarketURL, _ := url.Parse("https://api.vinted.de/")
	client.httpClient.SetCookies(marketplaceURL, []*http.Cookie{{Name: "anon_id", Value: "synthetic-anon"}})
	if got := client.httpClient.GetCookies(filterURL); len(got) != 0 {
		t.Fatalf("filter host already has %d cookies before the hand-off", len(got))
	}

	client.shareSessionWithFilterService()

	got := client.httpClient.GetCookies(filterURL)
	if len(got) != 1 || got[0].Name != "anon_id" || got[0].Value != "synthetic-anon" {
		t.Fatalf("filter host cookies = %#v", got)
	}
	if leaked := client.httpClient.GetCookies(otherMarketURL); len(leaked) != 0 {
		t.Fatalf("session reached another market: %#v", leaked)
	}
}

func TestSearchPlatformsAsksTheFilterService(t *testing.T) {
	client, transport := testClient(
		fakeHTTPResult{status: 200, body: "warmup"},
		fakeHTTPResult{status: 200, body: `{"filter_code":"video_game_platform","options":[{"id":"1277","title":"PlayStation 5"},{"id":"1278","title":"Xbox Series X"}]}`},
	)

	platforms, err := client.SearchPlatforms(nil, "ps5")
	if err != nil {
		t.Fatalf("SearchPlatforms() error = %v", err)
	}
	if len(platforms) != 1 || platforms[0].ID != "1277" || platforms[0].Label != "PlayStation 5" {
		t.Fatalf("SearchPlatforms() = %#v", platforms)
	}
	request := transport.requests[len(transport.requests)-1]
	if request.URL.Host != "api.vinted.cz" || request.URL.Path != "/svc-filters/filters/facets" {
		t.Errorf("facets = %s%s", request.URL.Host, request.URL.Path)
	}
	if got := request.URL.Query().Get("filter_code"); got != "video_game_platform" {
		t.Errorf("filter_code = %q", got)
	}
	if got := request.URL.Query().Get("attribute_ids[catalog]"); got != "3002" {
		t.Errorf("attribute_ids[catalog] = %q, want the video game catalogue", got)
	}
	if got := request.Header.Get("Sec-Fetch-Site"); got != "same-site" {
		t.Errorf("Sec-Fetch-Site = %q, want same-site", got)
	}
}

func TestSearchBrandsRetriesOnceAfterUnauthorized(t *testing.T) {
	client, transport := testClient(
		fakeHTTPResult{status: 200, body: "warmup"},
		fakeHTTPResult{status: 401, body: `{}`},
		fakeHTTPResult{status: 200, body: "retry warmup"},
		fakeHTTPResult{status: 200, body: `{"options":[{"id":"23065","label":"LIP"}]}`},
	)

	brands, err := client.SearchBrands(nil, "lip")
	if err != nil {
		t.Fatalf("SearchBrands() error = %v", err)
	}
	if len(brands) != 1 || brands[0].ID != "23065" {
		t.Fatalf("SearchBrands() = %#v", brands)
	}
	if len(transport.requests) != 4 {
		t.Fatalf("request count = %d, want 4", len(transport.requests))
	}
	if transport.requests[2].URL.Path != "/" || transport.requests[3].URL.Path != "/svc-filters/filters/search" {
		t.Fatalf("retry paths = %q, %q", transport.requests[2].URL.Path, transport.requests[3].URL.Path)
	}
}

func TestSearchBrandsFallsBackOnTransportAndSchemaErrors(t *testing.T) {
	tests := []struct {
		name    string
		primary fakeHTTPResult
	}{
		{name: "transport", primary: fakeHTTPResult{err: errors.New("connection reset")}},
		{name: "schema", primary: fakeHTTPResult{status: 200, body: `{"unexpected":true}`}},
		{name: "server status", primary: fakeHTTPResult{status: 503, body: `{"error":"unavailable"}`}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, transport := testClient(
				fakeHTTPResult{status: 200, body: "warmup"},
				test.primary,
				fakeHTTPResult{status: 200, body: `{"options":[{"id":"77","title":"Fallback Brand"}]}`},
			)

			brands, err := client.SearchBrands(nil, "fallback")
			if err != nil {
				t.Fatalf("SearchBrands() error = %v", err)
			}
			if len(brands) != 1 || brands[0].Label != "Fallback Brand" {
				t.Fatalf("SearchBrands() = %#v", brands)
			}
			if got := transport.requests[len(transport.requests)-1].URL.Path; got != "/web/gateway/svc-filters/filters/search" {
				t.Errorf("fallback path = %q", got)
			}
		})
	}
}

func TestSearchBrandsDoesNotFallbackForSuccessfulEmptyResponse(t *testing.T) {
	client, transport := testClient(
		fakeHTTPResult{status: 200, body: "warmup"},
		fakeHTTPResult{status: 200, body: `{"options":[]}`},
	)

	brands, err := client.SearchBrands(nil, "no-match")
	if err != nil {
		t.Fatalf("SearchBrands() error = %v", err)
	}
	if len(brands) != 0 {
		t.Fatalf("SearchBrands() = %#v, want empty", brands)
	}
	if len(transport.requests) != 2 {
		t.Fatalf("request count = %d, want 2", len(transport.requests))
	}
}

func TestCatalogFilterSearchRejectsOversizedResponse(t *testing.T) {
	client, _ := testClient(fakeHTTPResult{
		status: 200,
		body:   strings.Repeat("x", maxFilterSearchResponseBytes+1),
	})
	client.warmedUp = true

	_, err := client.searchCatalogFilterOptions(nil, "large", "brand")
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("error = %v, want response size error", err)
	}
}

func TestResolveBrandPageRejectsInvalidUpstreamEvidence(t *testing.T) {
	validHTML := `<html><head><title>LIP | Vinted</title><link rel="canonical" href="https://www.vinted.cz/brand/23065-lip"></head><body><h1>LIP</h1></body></html>`
	tests := []struct {
		name       string
		pageResult fakeHTTPResult
		wantError  string
	}{
		{
			name:       "not found",
			pageResult: fakeHTTPResult{status: 404, body: "not found"},
			wantError:  "HTTP 404",
		},
		{
			name: "cross domain redirect",
			pageResult: fakeHTTPResult{
				status:  302,
				headers: http.Header{"Location": {"https://www.vinted.fr/brand/23065-lip"}},
			},
			wantError: "outside the selected region",
		},
		{
			name:       "evidence beyond inspection limit",
			pageResult: fakeHTTPResult{status: 200, body: strings.Repeat("x", maxBrandPageInspectionBytes) + validHTML},
			wantError:  "official title",
		},
		{
			name:       "canonical mismatch",
			pageResult: fakeHTTPResult{status: 200, body: strings.Replace(validHTML, "23065-lip", "99-wrong", 1)},
			wantError:  "canonical ID",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, _ := testClient(
				fakeHTTPResult{status: 200, body: "warmup"},
				test.pageResult,
			)
			_, err := client.ResolveBrandPage("https://www.vinted.cz/brand/23065-lip")
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("error = %v, want %q", err, test.wantError)
			}
		})
	}
}

func TestResolveBrandPageAcceptsLargePageWhenEvidenceIsInBoundedPrefix(t *testing.T) {
	validHTML := `<html><head><title>Under Armour | Vinted</title><link rel="canonical" href="https://www.vinted.cz/brand/52035-under-armour"></head><body><h1>Under Armour</h1>`
	client, _ := testClient(
		fakeHTTPResult{status: 200, body: "warmup"},
		fakeHTTPResult{
			status: 200,
			body:   validHTML + strings.Repeat("x", maxBrandPageInspectionBytes),
		},
	)

	brand, err := client.ResolveBrandPage("https://www.vinted.cz/brand/52035-under-armour")
	if err != nil {
		t.Fatalf("ResolveBrandPage() error = %v", err)
	}
	if brand.ID != "52035" || brand.Label != "Under Armour" {
		t.Fatalf("ResolveBrandPage() = %#v", brand)
	}
}

func TestPlatformOptionMatches(t *testing.T) {
	tests := []struct {
		label string
		query string
		want  bool
	}{
		{label: "PlayStation 2", query: "PS2", want: true},
		{label: "PlayStation 5 Pro", query: "ps5", want: true},
		{label: "Nintendo 64", query: "N64", want: true},
		{label: "Nintendo Entertainment System", query: "NES", want: true},
		{label: "Nintendo Game Boy Advance", query: "GBA", want: true},
		{label: "Xbox Series S & X", query: "series", want: true},
		{label: "Steam Deck", query: "switch", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.label+"/"+tt.query, func(t *testing.T) {
			if got := platformOptionMatches(tt.label, tt.query); got != tt.want {
				t.Errorf("platformOptionMatches(%q, %q) = %v, want %v", tt.label, tt.query, got, tt.want)
			}
		})
	}
}

func TestDomainForPortal(t *testing.T) {
	if got := domainForPortal("ie"); got != "www.vinted.ie" {
		t.Errorf("domainForPortal(\"ie\") = %q, want %q", got, "www.vinted.ie")
	}
}

func TestDomainForRegion(t *testing.T) {
	if got, ok := DomainForRegion(" CZ "); !ok || got != "www.vinted.cz" {
		t.Errorf("DomainForRegion(\" CZ \") = %q, %v; want %q, true", got, ok, "www.vinted.cz")
	}
	if got, ok := DomainForRegion("us"); !ok || got != "www.vinted.com" {
		t.Errorf("DomainForRegion(\"us\") = %q, %v; want %q, true", got, ok, "www.vinted.com")
	}
	if got, ok := DomainForRegion("unknown"); ok || got != "" {
		t.Errorf("DomainForRegion(\"unknown\") = %q, %v; want empty, false", got, ok)
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxLen   int
		expected string
	}{
		{"short string", "hello", 10, "hello"},
		{"exact length", "hello", 5, "hello"},
		{"truncated", "hello world", 5, "hello..."},
		{"empty", "", 5, ""},
		{"one char max", "hello", 1, "h..."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncate(tt.input, tt.maxLen)
			if got != tt.expected {
				t.Errorf("truncate(%q, %d) = %q, want %q", tt.input, tt.maxLen, got, tt.expected)
			}
		})
	}
}

func TestMinInt(t *testing.T) {
	tests := []struct {
		a, b, expected int
	}{
		{1, 2, 1},
		{5, 3, 3},
		{0, 0, 0},
		{-1, 1, -1},
	}

	for _, tt := range tests {
		got := minInt(tt.a, tt.b)
		if got != tt.expected {
			t.Errorf("minInt(%d, %d) = %d, want %d", tt.a, tt.b, got, tt.expected)
		}
	}
}

func TestGetAccessToken(t *testing.T) {
	sess := &session.VintedSession{AccessToken: "test-token-123"}
	c := &Client{session: sess}

	if got := c.GetAccessToken(); got != "test-token-123" {
		t.Errorf("GetAccessToken() = %q, want %q", got, "test-token-123")
	}
}

func TestGetDomain(t *testing.T) {
	sess := &session.VintedSession{Domain: "www.vinted.de"}
	c := &Client{session: sess}

	if got := c.GetDomain(); got != "www.vinted.de" {
		t.Errorf("GetDomain() = %q, want %q", got, "www.vinted.de")
	}
}

func TestGetSession(t *testing.T) {
	sess := &session.VintedSession{
		UserID:      "user-1",
		AccessToken: "token",
		Domain:      "www.vinted.fr",
	}
	c := &Client{session: sess}

	got := c.GetSession()
	if got.UserID != "user-1" {
		t.Errorf("GetSession().UserID = %q, want %q", got.UserID, "user-1")
	}
	if got.Domain != "www.vinted.fr" {
		t.Errorf("GetSession().Domain = %q, want %q", got.Domain, "www.vinted.fr")
	}
}

func TestSerializeCookies(t *testing.T) {
	cookies := []*http.Cookie{
		{Name: "access_token_web", Value: "access"},
		{Name: "anon_id", Value: "anon-1"},
		{Name: "foo", Value: "bar"},
		{Name: "anon_id", Value: "anon-2"},
		{Name: "refresh_token_web", Value: "refresh"},
	}

	got := serializeCookies(cookies)
	want := "anon_id=anon-2; foo=bar"
	if got != want {
		t.Fatalf("serializeCookies() = %q, want %q", got, want)
	}
}

func TestAuthCookieDomains(t *testing.T) {
	want := []string{"", ".www.vinted.co.uk", ".vinted.co.uk"}
	for _, input := range []string{"www.vinted.co.uk", "vinted.co.uk", ".vinted.co.uk"} {
		got := authCookieDomains(input)
		if len(got) != len(want) {
			t.Fatalf("authCookieDomains(%q) = %#v, want %#v", input, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("authCookieDomains(%q)[%d] = %q, want %q", input, i, got[i], want[i])
			}
		}
	}
}

func TestInjectAuthCookieReplacesAllVintedScopes(t *testing.T) {
	tests := []struct {
		name         string
		accessToken  string
		refreshToken string
	}{
		{name: "browser access token without refresh", accessToken: "browser-access"},
		{name: "manual access and refresh tokens", accessToken: "manual-access", refreshToken: "manual-refresh"},
		{name: "refresh-only session", refreshToken: "manual-refresh"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, transport := testClient()
			client.session.AccessToken = tt.accessToken
			client.session.RefreshToken = tt.refreshToken

			client.injectAuthCookie()

			for _, domain := range []string{"", ".www.vinted.cz", ".vinted.cz"} {
				assertEffectiveCookie(t, transport.cookies, "access_token_web", domain, tt.accessToken)
				assertEffectiveCookie(t, transport.cookies, "refresh_token_web", domain, tt.refreshToken)
			}
		})
	}
}

func TestInjectAuthCookieReplacesAnonymousCookiesInRealJar(t *testing.T) {
	tests := []struct {
		name         string
		refreshToken string
	}{
		{name: "extension session removes anonymous refresh"},
		{name: "manual session replaces anonymous refresh", refreshToken: "manual-refresh"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, err := NewClient(&session.VintedSession{
				Domain:       "www.vinted.cz",
				AccessToken:  "browser-access",
				RefreshToken: tt.refreshToken,
			})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}

			domainURL, _ := url.Parse("https://www.vinted.cz/")
			client.httpClient.SetCookies(domainURL, []*http.Cookie{
				{Name: "access_token_web", Value: "anonymous-access", Domain: ".vinted.cz", Path: "/"},
				{Name: "refresh_token_web", Value: "anonymous-refresh", Domain: ".www.vinted.cz", Path: "/"},
			})

			client.injectAuthCookie()

			accessCount := 0
			refreshCount := 0
			for _, cookie := range client.httpClient.GetCookies(domainURL) {
				switch cookie.Name {
				case "access_token_web":
					accessCount++
					if cookie.Value != "browser-access" {
						t.Fatalf("access cookie retained value %q", cookie.Value)
					}
				case "refresh_token_web":
					refreshCount++
					if cookie.Value != tt.refreshToken {
						t.Fatalf("refresh cookie retained value %q, want %q", cookie.Value, tt.refreshToken)
					}
				}
			}
			if accessCount == 0 {
				t.Fatal("no access cookie remained in real cookie jar")
			}
			if tt.refreshToken == "" && refreshCount != 0 {
				t.Fatalf("real cookie jar retained %d anonymous refresh cookies", refreshCount)
			}
			if tt.refreshToken != "" && refreshCount == 0 {
				t.Fatal("manual refresh token was not written to real cookie jar")
			}
		})
	}
}

func TestWarmUpRestoresBrowserAuthCookiesAfterAnonymousBootstrap(t *testing.T) {
	client, transport := testClient(fakeHTTPResult{
		status: 200,
		body:   `<meta name="csrf-token" content="csrf">`,
		cookies: []*http.Cookie{
			{Name: "access_token_web", Value: "anonymous-access", Domain: ".vinted.cz", Path: "/"},
			{Name: "refresh_token_web", Value: "anonymous-refresh", Domain: ".www.vinted.cz", Path: "/"},
		},
	})
	client.session.AccessToken = "browser-access"

	if err := client.WarmUp(); err != nil {
		t.Fatalf("WarmUp() error = %v", err)
	}

	for _, domain := range []string{"", ".www.vinted.cz", ".vinted.cz"} {
		assertEffectiveCookie(t, transport.cookies, "access_token_web", domain, "browser-access")
		assertEffectiveCookie(t, transport.cookies, "refresh_token_web", domain, "")
	}
	if strings.Contains(client.session.CookieHeader, "access_token_web") || strings.Contains(client.session.CookieHeader, "refresh_token_web") {
		t.Fatalf("CookieHeader persisted auth cookies: %q", client.session.CookieHeader)
	}
}

func assertEffectiveCookie(t *testing.T, cookies []*http.Cookie, name, domain, want string) {
	t.Helper()
	got := ""
	found := false
	for _, cookie := range cookies {
		if cookie == nil || cookie.Name != name || cookie.Domain != domain || cookie.Path != "/" {
			continue
		}
		found = true
		if cookie.MaxAge < 0 {
			got = ""
			continue
		}
		got = cookie.Value
	}
	if !found {
		t.Fatalf("cookie %s domain=%q not written", name, domain)
	}
	if got != want {
		t.Fatalf("cookie %s domain=%q = %q, want %q", name, domain, got, want)
	}
}

func TestCanReuseWarmup(t *testing.T) {
	c := &Client{
		session: &session.VintedSession{
			CsrfToken: "csrf",
			WarmedAt:  time.Now().UTC().Format(time.RFC3339),
		},
		csrfToken: "csrf",
	}

	if !c.canReuseWarmup() {
		t.Fatal("canReuseWarmup() = false, want true for fresh cached warmup")
	}

	c.session.WarmedAt = time.Now().UTC().Add(-warmupReuseWindow - time.Minute).Format(time.RFC3339)
	if c.canReuseWarmup() {
		t.Fatal("canReuseWarmup() = true, want false for stale cached warmup")
	}
}

func TestGetNotificationsUsesAPIHost(t *testing.T) {
	client, transport := testClient(fakeHTTPResult{
		status:  200,
		body:    `{"notifications":[{"id":"notification-1","body":"Test","link":"/inbox"}],"pagination":{}}`,
		headers: http.Header{"Content-Type": {"application/json"}},
	})
	client.warmedUp = true

	result, err := client.doGetNotifications(2, 7)
	if err != nil {
		t.Fatalf("doGetNotifications() error = %v", err)
	}
	if len(result.Notifications) != 1 {
		t.Fatalf("notifications = %d, want 1", len(result.Notifications))
	}
	if len(transport.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(transport.requests))
	}

	request := transport.requests[0]
	if request.URL.Host != "api.vinted.cz" {
		t.Fatalf("host = %q, want %q", request.URL.Host, "api.vinted.cz")
	}
	if got := request.Header.Get("Origin"); got != "https://www.vinted.cz" {
		t.Fatalf("Origin = %q, want https://www.vinted.cz", got)
	}
	if got := request.Header.Get("Sec-Fetch-Site"); got != "same-site" {
		t.Fatalf("Sec-Fetch-Site = %q, want same-site", got)
	}
	if request.URL.Path != "/inbox-notifications/v1/notifications" {
		t.Fatalf("path = %q", request.URL.Path)
	}
	if request.URL.Query().Get("page") != "2" || request.URL.Query().Get("per_page") != "7" {
		t.Fatalf("query = %q", request.URL.RawQuery)
	}
	if got := request.Header.Get("Platform"); got != "web" {
		t.Fatalf("Platform = %q, want web", got)
	}
	if got := request.Header.Get("X-Next-App"); got != "marketplace-web" {
		t.Fatalf("X-Next-App = %q, want marketplace-web", got)
	}
}

func TestGetNotificationsSanitizesHTMLForbiddenResponse(t *testing.T) {
	client, transport := testClient(fakeHTTPResult{
		status:  403,
		body:    "<!doctype html><html><body>sensitive challenge markup</body></html>",
		headers: http.Header{"Content-Type": {"text/html; charset=utf-8"}},
	})
	client.warmedUp = true
	client.session.RefreshToken = "synthetic-refresh"

	_, err := client.GetNotifications(1, 5)
	if err == nil {
		t.Fatal("GetNotifications() error = nil, want error")
	}
	if got := UpstreamStatus(err); got != 403 {
		t.Fatalf("UpstreamStatus = %d, want 403", got)
	}
	if len(transport.requests) != 1 {
		t.Fatalf("requests = %d, want 1 (no refresh or retry on 403)", len(transport.requests))
	}
	for _, leaked := range []string{"doctype", "sensitive", "<html"} {
		if strings.Contains(strings.ToLower(err.Error()), leaked) {
			t.Fatalf("sanitized error leaked %q: %v", leaked, err)
		}
	}
}

func TestLinkedCheckoutContextDoesNotRequireHomepageAfterWarmupWindow(t *testing.T) {
	c, transport := testClient()
	c.session.BrowserLinked = true
	c.session.UserAgent = "synthetic-browser"
	c.session.CookieHeader = "datadome=synthetic-context; anon_id=synthetic-anon"
	c.session.WarmedAt = time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	c.csrfToken = "synthetic-csrf"
	if err := c.WarmUp(); err != nil || len(transport.requests) != 0 {
		t.Fatal("native checkout context was replaced by server homepage warmup")
	}
	c.session.BrowserLinked = false
	if c.canReuseWarmup() {
		t.Fatal("ordinary stale warmup stopped expiring")
	}
}
