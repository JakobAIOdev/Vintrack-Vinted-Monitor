package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vintrack-worker/internal/proxy"
)

func TestNormalizeFreeProxyLineRejectsNonPublicHosts(t *testing.T) {
	for _, line := range []string{
		"10.0.0.5:8080",
		"redis:6379",
		"127.0.0.1:3128",
		"169.254.169.254:80",
		"socks5://192.168.1.10:1080",
		"http://localhost:8080",
		"http://[::1]:8080",
		"http://postgres.internal:5432",
	} {
		if _, _, _, _, ok := normalizeFreeProxyLine(line, "http"); ok {
			t.Errorf("normalizeFreeProxyLine(%q) accepted a non-public host", line)
		}
	}

	proxyURL, scheme, host, port, ok := normalizeFreeProxyLine("8.8.4.4:3128", "http")
	if !ok {
		t.Fatal("normalizeFreeProxyLine rejected a public host")
	}
	if proxyURL != "http://8.8.4.4:3128" || scheme != "http" || host != "8.8.4.4" || port != 3128 {
		t.Fatalf("unexpected normalization: %q %q %q %d", proxyURL, scheme, host, port)
	}
}

func TestTrimTruncatedFeed(t *testing.T) {
	under := []byte("1.2.3.4:80\n5.6.7.8:80")
	if got, truncated := trimTruncatedFeed(under, 64); truncated || !bytes.Equal(got, under) {
		t.Fatalf("under-limit body changed: %q truncated=%v", got, truncated)
	}
	exact := []byte("1.2.3.4:80\n")
	if got, truncated := trimTruncatedFeed(exact, len(exact)); truncated || !bytes.Equal(got, exact) {
		t.Fatalf("exact-limit body changed: %q truncated=%v", got, truncated)
	}

	// limit+1 bytes were read; the cut at limit lands inside "5.6.7.8:8080".
	over := []byte("1.2.3.4:80\n5.6.7.8:8080\n")
	got, truncated := trimTruncatedFeed(over, 16)
	if !truncated || string(got) != "1.2.3.4:80\n" {
		t.Fatalf("mid-line cut = %q truncated=%v, want last complete line", got, truncated)
	}

	single := []byte(strings.Repeat("9", 40))
	got, truncated = trimTruncatedFeed(single, 20)
	if !truncated || len(got) != 0 {
		t.Fatalf("over-long single line = %q truncated=%v, want empty", got, truncated)
	}
}

func TestFetchFreeProxyListDropsPartialTail(t *testing.T) {
	line := "1.2.3.4:80\n"
	body := strings.Repeat(line, freeProxyFeedMaxBytes/len(line)+10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	got, err := fetchFreeProxyList(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(got) > freeProxyFeedMaxBytes {
		t.Fatalf("body length %d exceeds limit", len(got))
	}
	if len(got) == 0 || got[len(got)-1] != '\n' {
		t.Fatal("truncated feed does not end with a complete line")
	}
	for _, entry := range strings.Split(strings.TrimSuffix(string(got), "\n"), "\n") {
		if entry+"\n" != line {
			t.Fatalf("unexpected partial entry %q", entry)
		}
	}
}

func TestRefreshFreeProxiesContextKeepsPoolsOnCancelledParent(t *testing.T) {
	pools := proxy.NewRegionPools()
	pools.Replace("de", "http://8.8.8.8:8080")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// A nil store proves the guard returns before any query is attempted.
	refreshFreeProxiesContext(ctx, nil, pools)

	if got := pools.Manager("de").Count(); got != 1 {
		t.Fatalf("region manager count = %d after cancelled refresh, want 1", got)
	}
}
