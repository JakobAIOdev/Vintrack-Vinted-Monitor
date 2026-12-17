package vinted

import (
	"errors"
	"fmt"
	"testing"

	http "github.com/bogdanfinn/fhttp"
)

func TestShouldAttemptTokenRefreshOnlyForAuthenticationFailures(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "auth error", err: &AuthError{Step: "like", StatusCode: 401}, want: true},
		{name: "wrapped auth error", err: fmt.Errorf("like: %w", &AuthError{Step: "like", StatusCode: 401}), want: true},
		{name: "upstream 401", err: &UpstreamHTTPError{Operation: "like", StatusCode: 401}, want: true},
		{name: "api 403", err: &UpstreamHTTPError{Operation: "like", StatusCode: 403, APIError: true}, want: false},
		{name: "edge 403", err: &UpstreamHTTPError{Operation: "like", StatusCode: 403}, want: false},
		{name: "challenge", err: &DataDomeChallengeError{Step: "like", StatusCode: 403}, want: false},
		{name: "upstream 429", err: &UpstreamHTTPError{Operation: "like", StatusCode: 429}, want: false},
		{name: "untyped 403", err: errors.New("x failed (HTTP 403): denied"), want: false},
		{name: "untyped 401", err: errors.New("x failed (HTTP 401): expired"), want: true},
		{name: "network", err: errors.New("x request failed: connection reset"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldAttemptTokenRefresh(tt.err); got != tt.want {
				t.Fatalf("shouldAttemptTokenRefresh = %v, want %v", got, tt.want)
			}
		})
	}
}

func countRequests(transport *fakeVintedHTTPClient, path string) int {
	count := 0
	for _, req := range transport.requests {
		if req.URL.Path == path {
			count++
		}
	}
	return count
}

func TestLikeDeniedWith403IsNotRefreshedOrRepeated(t *testing.T) {
	client, transport := testClient(fakeHTTPResult{status: 403, body: `{"code":106,"message_code":"access_denied"}`})
	client.session.AccessToken = "synthetic-access"
	client.session.RefreshToken = "synthetic-refresh"
	client.warmedUp = true

	err := client.LikeItem(123)
	if err == nil {
		t.Fatal("denied like reported success")
	}
	if got := countRequests(transport, "/api/v2/user_favourites/toggle"); got != 1 {
		t.Fatalf("toggle requests = %d, want 1", got)
	}
	if got := countRequests(transport, "/web/api/auth/refresh"); got != 0 {
		t.Fatalf("refresh requests = %d, want 0", got)
	}
	if len(transport.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(transport.requests))
	}
	if UpstreamStatus(err) != http.StatusForbidden {
		t.Fatalf("error is not typed: %v", err)
	}
}

func TestLikeWithExpiredTokenRefreshesOnceAndRepeatsOnce(t *testing.T) {
	refreshed := []*http.Cookie{{Name: "access_token_web", Value: "synthetic-new-access"}}
	client, transport := testClient(
		fakeHTTPResult{status: 401, body: `{"code":100,"message":"invalid_authentication_token"}`},
		fakeHTTPResult{status: 200, body: `{}`, cookies: refreshed}, // warmup before refresh
		fakeHTTPResult{status: 200, body: `{}`, cookies: refreshed}, // refresh
		fakeHTTPResult{status: 200, body: `{}`, cookies: refreshed}, // warmup before repeat
		fakeHTTPResult{status: 200, body: `{}`, cookies: refreshed}, // repeat
	)
	client.session.AccessToken = "synthetic-access"
	client.session.RefreshToken = "synthetic-refresh"
	client.warmedUp = true

	if err := client.LikeItem(123); err != nil {
		t.Fatalf("like after refresh failed: %v", err)
	}
	if got := countRequests(transport, "/web/api/auth/refresh"); got != 1 {
		t.Fatalf("refresh requests = %d, want 1", got)
	}
	if got := countRequests(transport, "/api/v2/user_favourites/toggle"); got != 2 {
		t.Fatalf("toggle requests = %d, want 2", got)
	}
}

func TestUnlikeErrorDoesNotCarryUpstreamBody(t *testing.T) {
	client, _ := testClient(fakeHTTPResult{status: 500, body: `{"message":"synthetic-private-response"}`})
	client.session.AccessToken = "synthetic-access"
	client.warmedUp = true

	err := client.UnlikeItem(123)
	if err == nil || UpstreamStatus(err) != 500 {
		t.Fatalf("err = %v, want typed HTTP 500", err)
	}
	if got := err.Error(); got != "unlike failed (HTTP 500)" {
		t.Fatalf("error text = %q", got)
	}
}
