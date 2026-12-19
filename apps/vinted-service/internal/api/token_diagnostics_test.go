package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"

	"vintrack-vinted/internal/session"
)

func TestAccessTokenDiagnosticsReportsOnlyExpiryTiming(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tests := []struct {
		name  string
		token string
		want  string
	}{
		{name: "not a JWT", token: "synthetic-opaque-token", want: "token_jwt=false"},
		{name: "undecodable payload", token: "a.%%%.c", want: "token_jwt=false"},
		{name: "no exp", token: syntheticJWT(t, map[string]interface{}{"sub": "4242"}), want: "token_jwt=true token_has_exp=false"},
		{name: "valid with iat", token: syntheticJWT(t, map[string]interface{}{"sub": "4242", "iat": now.Unix() - 300, "exp": now.Unix() + 7170}),
			want: "token_jwt=true token_has_exp=true token_expired=false token_expires_in_min=120 token_age_min=5"},
		{name: "expired", token: syntheticJWT(t, map[string]interface{}{"exp": now.Unix() - 5400}),
			want: "token_jwt=true token_has_exp=true token_expired=true token_expires_in_min=-90"},
		{name: "expired with iat", token: syntheticJWT(t, map[string]interface{}{"iat": now.Unix() - 9000, "exp": now.Unix() - 1790}),
			want: "token_jwt=true token_has_exp=true token_expired=true token_expires_in_min=-30 token_age_min=150"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := accessTokenDiagnostics(tt.token, now)
			if got != tt.want {
				t.Fatalf("diagnostics = %q, want %q", got, tt.want)
			}
			if strings.Contains(got, "4242") || strings.Contains(got, "synthetic") {
				t.Fatalf("diagnostics leaked a claim or the token: %q", got)
			}
		})
	}
}

func TestExtensionSyncDomainDiagnostics(t *testing.T) {
	linked := &session.VintedSession{Domain: "www.vinted.de"}
	if got := extensionSyncDomainDiagnostics(linked, "www.vinted.de"); got != "linked_domain_match=true" {
		t.Fatalf("same domain: %q", got)
	}
	if got := extensionSyncDomainDiagnostics(linked, "www.vinted.fr"); got != "linked_domain_match=false" {
		t.Fatalf("other domain: %q", got)
	}
	if got := extensionSyncDomainDiagnostics(nil, "www.vinted.de"); got != "linked_domain_match=none" {
		t.Fatalf("no session: %q", got)
	}
}

func TestExtensionSyncRejectsAnExpiredTokenWithoutAskingVinted(t *testing.T) {
	expired := syntheticJWT(t, map[string]interface{}{"sub": "42", "exp": time.Now().Add(-time.Hour).Unix()})

	env := newExtensionSyncEnv(t, true)
	before := env.stored()
	answer := env.sync(expired)
	if answer.code != http.StatusOK || answer.fields["status"] != "ignored_invalid_browser_session" {
		t.Fatalf("expired token with a linked session: HTTP %d %v", answer.code, answer.fields)
	}
	if env.transport.sent() != 0 || env.clients != 0 {
		t.Fatalf("expired token contacted Vinted: requests=%d clients=%d", env.transport.sent(), env.clients)
	}
	if after := env.stored(); after == nil || after.AccessToken != before.AccessToken || after.Status != before.Status {
		t.Fatalf("stored session changed: before=%+v after=%+v", before, after)
	}

	env = newExtensionSyncEnv(t, false)
	answer = env.sync(expired)
	message, _ := answer.fields["error"].(string)
	if answer.code != http.StatusUnauthorized || !strings.HasPrefix(message, "invalid browser token sync:") {
		t.Fatalf("expired token without a linked session: HTTP %d %v", answer.code, answer.fields)
	}
	if env.transport.sent() != 0 || env.clients != 0 {
		t.Fatalf("expired token contacted Vinted: requests=%d clients=%d", env.transport.sent(), env.clients)
	}
	if env.stored() != nil {
		t.Fatal("an expired token was stored")
	}
}

func TestExtensionSyncStopsAtARedirectLoopingWarmup(t *testing.T) {
	env := newExtensionSyncEnv(t, true)
	before := env.stored()
	env.transport.script(
		serverCheckoutStep{status: http.StatusFound, header: fhttp.Header{"Location": {"/session-refresh?ref_url=%2F"}}},
		serverCheckoutStep{status: http.StatusFound, header: fhttp.Header{"Location": {"/"}}},
	)

	answer := env.sync("synthetic-renewed")
	if !answer.deferred("vinted_unavailable", "upstream_error") {
		t.Fatalf("redirect-looping warmup: HTTP %d %v", answer.code, answer.fields)
	}
	if env.transport.sent() != 2 || env.transport.count(syncAccessRequest) != 0 {
		t.Fatalf("requests = %v, want the two warmup redirects only", env.transport.since(0))
	}
	if after := env.stored(); after == nil || after.AccessToken != before.AccessToken {
		t.Fatalf("stored session changed: before=%+v after=%+v", before, after)
	}
}
