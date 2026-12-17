package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"

	"vintrack-vinted/internal/session"
	"vintrack-vinted/internal/vinted"
)

// These tests run the extension sync against a scripted in-memory transport
// and an isolated Redis process. No request leaves the process, and every
// member, token and account value is synthetic.

const (
	syncWarmupPage    = `<html><head><meta name="csrf-token" content="synthetic-csrf"></head></html>`
	syncAccessOK      = `{"code":0,"user":{"id":42,"login":"synthetic-member"}}`
	syncProfileOK     = `{"code":0,"user":{"id":42,"login":"synthetic-member"}}`
	syncInvalidToken  = `{"code":100,"message_code":"invalid_authentication_token"}`
	syncWarmupRequest = "GET /"
	syncAccessRequest = "GET /api/v2/users/current"
)

type extensionSyncEnv struct {
	t         *testing.T
	manager   *session.Manager
	server    *Server
	transport *serverCheckoutTransport
	link      *session.BrowserLink
	clients   int
}

func newExtensionSyncEnv(t *testing.T, linked bool) *extensionSyncEnv {
	t.Helper()
	env := &extensionSyncEnv{t: t, manager: newSessionTestManager(t), transport: &serverCheckoutTransport{}}
	env.server = &Server{sessions: env.manager, newExtensionSyncClient: func(sess *session.VintedSession) (*vinted.Client, error) {
		env.clients++
		return vinted.NewClientWithTransport(sess, env.transport)
	}}
	if linked {
		if err := env.manager.Store(keepAliveSession("member")); err != nil {
			t.Fatal(err)
		}
	}
	link, err := env.manager.CreateBrowserLink("member", browserLinkTTL)
	if err != nil {
		t.Fatal(err)
	}
	env.link = link
	return env
}

type extensionSyncAnswer struct {
	code   int
	header http.Header
	fields map[string]interface{}
}

// sync delivers a browser token that differs from the stored one, so the
// redundant-sync shortcut never applies.
func (e *extensionSyncEnv) sync(token string) extensionSyncAnswer {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.server.completeExtensionSync(rec, e.link, extensionSyncCompleteRequest{
		LinkToken: e.link.Token, AccessToken: token, Domain: "www.vinted.de",
	})
	answer := extensionSyncAnswer{code: rec.Code, header: rec.Header()}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer.fields); err != nil {
		e.t.Fatalf("answer is not JSON: %s", rec.Body.String())
	}
	return answer
}

func (e *extensionSyncEnv) stored() *session.VintedSession {
	e.t.Helper()
	sess, err := e.manager.Get("member")
	if err != nil {
		e.t.Fatal(err)
	}
	return sess
}

func (a extensionSyncAnswer) deferred(status, reason string) bool {
	return a.code == http.StatusServiceUnavailable && a.fields["status"] == status && a.fields["reason"] == reason &&
		a.header.Get("Retry-After") != "" && a.fields["retry_after_seconds"].(float64) >= 1
}

func TestExtensionSyncRateLimitedWarmupAsksVintedOnceAndKeepsTheSession(t *testing.T) {
	env := newExtensionSyncEnv(t, true)
	before := env.stored()
	env.transport.script(serverCheckoutStep{status: http.StatusTooManyRequests, header: fhttp.Header{"Retry-After": {"300"}}})

	answer := env.sync("synthetic-renewed-1")
	if !answer.deferred("vinted_unavailable", "rate_limited") {
		t.Fatalf("rate-limited warmup: HTTP %d %v", answer.code, answer.fields)
	}
	if answer.fields["retry_after_seconds"] != float64(300) || answer.header.Get("Retry-After") != "300" {
		t.Fatalf("Retry-After was not passed on: %v header=%q", answer.fields, answer.header.Get("Retry-After"))
	}
	if sent := env.transport.since(0); !reflect.DeepEqual(sent, []string{syncWarmupRequest}) {
		t.Fatalf("a rate-limited warmup was followed by more requests: %v", sent)
	}
	if strings.Contains(answer.fields["error"].(string), "token") {
		t.Fatalf("a rate limit was reported as a token problem: %v", answer.fields["error"])
	}

	// While paused, another renewed token is answered without Vinted.
	again := env.sync("synthetic-renewed-2")
	if !again.deferred("vinted_unavailable", "rate_limited") {
		t.Fatalf("paused sync: HTTP %d %v", again.code, again.fields)
	}
	if env.transport.sent() != 1 || env.clients != 1 {
		t.Fatalf("paused sync contacted Vinted: requests=%d clients=%d", env.transport.sent(), env.clients)
	}
	if after := env.stored(); !reflect.DeepEqual(before, after) {
		t.Fatalf("stored session changed: before=%+v after=%+v", before, after)
	}
}

func TestExtensionSyncUndecidedValidationIsNotATokenRejection(t *testing.T) {
	tests := []struct {
		name     string
		steps    []serverCheckoutStep
		reason   string
		wantSent []string
	}{
		{name: "challenged warmup", reason: "denied", wantSent: []string{syncWarmupRequest},
			steps: []serverCheckoutStep{{status: http.StatusForbidden, body: serverCaptchaBody}}},
		{name: "rate-limited validation", reason: "rate_limited", wantSent: []string{syncWarmupRequest, syncAccessRequest},
			steps: []serverCheckoutStep{{status: 200, body: syncWarmupPage}, {status: http.StatusTooManyRequests}}},
		{name: "edge denial", reason: "denied", wantSent: []string{syncWarmupRequest, syncAccessRequest},
			steps: []serverCheckoutStep{{status: 200, body: syncWarmupPage}, {status: http.StatusForbidden, body: serverPlainForbiddenPage}}},
		{name: "API refusal", reason: "denied", wantSent: []string{syncWarmupRequest, syncAccessRequest},
			steps: []serverCheckoutStep{{status: 200, body: syncWarmupPage}, {status: http.StatusForbidden, body: serverAPIRefusal}}},
		{name: "server error", reason: "upstream_error", wantSent: []string{syncWarmupRequest, syncAccessRequest},
			steps: []serverCheckoutStep{{status: 200, body: syncWarmupPage}, {status: http.StatusBadGateway}}},
		{name: "no answer", reason: "upstream_error", wantSent: []string{syncWarmupRequest, syncAccessRequest},
			steps: []serverCheckoutStep{{status: 200, body: syncWarmupPage}, {err: errors.New("synthetic: connection reset")}}},
	}
	for _, tt := range tests {
		for _, linked := range []bool{true, false} {
			t.Run(tt.name, func(t *testing.T) {
				env := newExtensionSyncEnv(t, linked)
				before := env.stored()
				env.transport.script(tt.steps...)

				answer := env.sync("synthetic-renewed")
				if !answer.deferred("vinted_unavailable", tt.reason) {
					t.Fatalf("linked=%v: HTTP %d %v", linked, answer.code, answer.fields)
				}
				if sent := env.transport.since(0); !reflect.DeepEqual(sent, tt.wantSent) {
					t.Fatalf("requests = %v, want %v", sent, tt.wantSent)
				}
				if strings.Contains(answer.fields["error"].(string), "synthetic") {
					t.Fatalf("upstream text was returned: %v", answer.fields["error"])
				}
				if after := env.stored(); !reflect.DeepEqual(before, after) {
					t.Fatalf("stored session changed: before=%+v after=%+v", before, after)
				}
			})
		}
	}
}

func TestExtensionSyncRejectedTokenStillAsksTheBrowserForANewOne(t *testing.T) {
	rejected := []serverCheckoutStep{{status: 200, body: syncWarmupPage}, {status: http.StatusUnauthorized, body: syncInvalidToken}}

	env := newExtensionSyncEnv(t, true)
	before := env.stored()
	env.transport.script(rejected...)
	answer := env.sync("synthetic-renewed")
	if answer.code != http.StatusOK || answer.fields["status"] != "ignored_invalid_browser_session" {
		t.Fatalf("rejected token with a linked session: HTTP %d %v", answer.code, answer.fields)
	}
	if after := env.stored(); !reflect.DeepEqual(before, after) {
		t.Fatalf("stored session changed: before=%+v after=%+v", before, after)
	}

	env = newExtensionSyncEnv(t, false)
	env.transport.script(rejected...)
	answer = env.sync("synthetic-renewed")
	message, _ := answer.fields["error"].(string)
	if answer.code != http.StatusUnauthorized || !strings.HasPrefix(message, "invalid browser token sync:") {
		t.Fatalf("rejected token without a linked session: HTTP %d %v", answer.code, answer.fields)
	}
	if env.stored() != nil {
		t.Fatal("a rejected token was stored")
	}
}

func TestExtensionSyncBudgetStopsALoopingBrowserWithoutAskingVinted(t *testing.T) {
	env := newExtensionSyncEnv(t, true)
	before := env.stored()
	for i := 0; i < extensionSyncValidationLimit; i++ {
		env.transport.script(serverCheckoutStep{status: 200, body: syncWarmupPage}, serverCheckoutStep{status: http.StatusUnauthorized, body: syncInvalidToken})
		if answer := env.sync("synthetic-renewed"); answer.fields["status"] != "ignored_invalid_browser_session" {
			t.Fatalf("sync %d within the budget: HTTP %d %v", i+1, answer.code, answer.fields)
		}
	}
	sent, clients := env.transport.sent(), env.clients

	for i := 0; i < 5; i++ {
		answer := env.sync("synthetic-renewed")
		if !answer.deferred("sync_throttled", "throttled") {
			t.Fatalf("sync beyond the budget: HTTP %d %v", answer.code, answer.fields)
		}
		if seconds := answer.fields["retry_after_seconds"].(float64); seconds > extensionSyncValidationWindow.Seconds() {
			t.Fatalf("throttle outlasts its window: %v", seconds)
		}
	}
	if env.transport.sent() != sent || env.clients != clients {
		t.Fatalf("throttled syncs contacted Vinted: requests %d -> %d, clients %d -> %d", sent, env.transport.sent(), clients, env.clients)
	}
	if after := env.stored(); !reflect.DeepEqual(before, after) {
		t.Fatalf("stored session changed: before=%+v after=%+v", before, after)
	}
}

func TestExtensionSyncAcceptedTokenIsStoredAndEndsThePauseHistory(t *testing.T) {
	env := newExtensionSyncEnv(t, true)
	// An earlier pause that has run out still counts towards the next one.
	if _, err := env.manager.PauseExtensionSync("member", "rate_limited", time.Millisecond, time.Minute); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	env.transport.script(serverCheckoutStep{status: 200, body: syncWarmupPage}, serverCheckoutStep{status: 200, body: syncAccessOK}, serverCheckoutStep{status: 200, body: syncProfileOK})

	answer := env.sync("synthetic-renewed")
	if answer.code != http.StatusOK || answer.fields["status"] != "completed" {
		t.Fatalf("accepted token: HTTP %d %v", answer.code, answer.fields)
	}
	if got := env.stored(); got == nil || got.AccessToken != "synthetic-renewed" || got.Status != "active" || got.VintedUserID != 42 {
		t.Fatalf("accepted token was not stored: %+v", got)
	}
	pause, err := env.manager.PauseExtensionSync("member", "rate_limited", time.Second, time.Minute)
	if err != nil || pause != time.Second {
		t.Fatalf("pause after a success = %v, %v; want the first pause again", pause, err)
	}
}

func TestExtensionSyncPauseDoublesUpToTheLongest(t *testing.T) {
	m := newSessionTestManager(t)
	for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute} {
		pause, err := m.PauseExtensionSync("member", "rate_limited", time.Minute, 5*time.Minute)
		if err != nil || pause != want {
			t.Fatalf("pause = %v, %v; want %v", pause, err, want)
		}
		reason, remaining, err := m.ExtensionSyncPause("member")
		if err != nil || reason != "rate_limited" || remaining <= want-5*time.Second || remaining > want {
			t.Fatalf("stored pause = %q %v, %v; want about %v", reason, remaining, err, want)
		}
	}
	if reason, remaining, err := m.ExtensionSyncPause("other-member"); err != nil || reason != "" || remaining != 0 {
		t.Fatalf("pause leaked to another member: %q %v %v", reason, remaining, err)
	}
}

func TestExtensionSyncPauseForClassifiesOnlyCredentialRejectionsAsTokenProblems(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		reason string
		pause  time.Duration
	}{
		{name: "invalid token", err: &vinted.AuthError{StatusCode: http.StatusUnauthorized}},
		{name: "wrapped invalid token", err: errors.Join(errors.New("account warmup"), &vinted.AuthError{StatusCode: http.StatusForbidden})},
		{name: "plain 401", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusUnauthorized}},
		{name: "rate limit", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusTooManyRequests}, reason: "rate_limited", pause: extensionSyncRateLimitPause},
		{name: "rate limit with a short wait", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusTooManyRequests, RetryAfter: time.Second}, reason: "rate_limited", pause: extensionSyncRateLimitPause},
		{name: "rate limit with a wait", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusTooManyRequests, RetryAfter: 4 * time.Minute}, reason: "rate_limited", pause: 4 * time.Minute},
		{name: "rate limit with an excessive wait", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusTooManyRequests, RetryAfter: 24 * time.Hour}, reason: "rate_limited", pause: extensionSyncLongestPause},
		{name: "rate-limit challenge", err: &vinted.DataDomeChallengeError{StatusCode: http.StatusTooManyRequests}, reason: "rate_limited", pause: extensionSyncRateLimitPause},
		{name: "challenge", err: &vinted.DataDomeChallengeError{StatusCode: http.StatusForbidden}, reason: "denied", pause: extensionSyncDenialPause},
		{name: "challenge on 401", err: &vinted.DataDomeChallengeError{StatusCode: http.StatusUnauthorized}, reason: "denied", pause: extensionSyncDenialPause},
		{name: "edge 403", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusForbidden}, reason: "denied", pause: extensionSyncDenialPause},
		{name: "API 403", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusForbidden, APIError: true}, reason: "denied", pause: extensionSyncDenialPause},
		{name: "server error", err: &vinted.UpstreamHTTPError{StatusCode: http.StatusServiceUnavailable}, reason: "upstream_error", pause: extensionSyncTransientPause},
		{name: "no answer", err: errors.New("synthetic: timeout"), reason: "upstream_error", pause: extensionSyncTransientPause},
	}
	for _, tt := range tests {
		if reason, pause := extensionSyncPauseFor(tt.err); reason != tt.reason || pause != tt.pause {
			t.Errorf("%s: got %q %v, want %q %v", tt.name, reason, pause, tt.reason, tt.pause)
		}
	}
}
