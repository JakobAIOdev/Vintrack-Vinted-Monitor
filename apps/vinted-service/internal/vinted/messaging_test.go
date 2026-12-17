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

// All conversations, users, messages and tokens below are synthetic. No test
// sends a request outside the process.

const (
	syntheticConversationID = "0b7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a"
	syntheticOtherID        = "1c8f7a5f-4b2e-4d66-8b3c-7a2f3e4d5c6b"
)

type messagingFakeResult struct {
	status  int
	body    string
	headers http.Header
	cookies []*http.Cookie
}

type messagingFake struct {
	results         []messagingFakeResult
	requests        []*http.Request
	bodies          []string
	followAtRequest []bool
	follow          bool
	cookies         []*http.Cookie
}

func (f *messagingFake) Do(req *http.Request) (*http.Response, error) {
	f.requests = append(f.requests, req)
	f.followAtRequest = append(f.followAtRequest, f.follow)
	body := ""
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		body = string(raw)
	}
	f.bodies = append(f.bodies, body)
	if len(f.results) == 0 {
		return nil, errors.New("unexpected HTTP request")
	}
	result := f.results[0]
	f.results = f.results[1:]
	f.cookies = append(f.cookies, result.cookies...)
	headers := result.headers
	if headers == nil {
		headers = http.Header{}
	}
	return &http.Response{StatusCode: result.status, Header: headers, Body: io.NopCloser(strings.NewReader(result.body)), Request: req}, nil
}

func (f *messagingFake) GetCookies(_ *url.URL) []*http.Cookie { return f.cookies }
func (f *messagingFake) SetCookies(_ *url.URL, cookies []*http.Cookie) {
	f.cookies = append(f.cookies, cookies...)
}
func (f *messagingFake) GetFollowRedirect() bool       { return f.follow }
func (f *messagingFake) SetFollowRedirect(follow bool) { f.follow = follow }

// messagingClient reuses a recent warmup so the only requests are messaging
// requests.
func messagingClient(results ...messagingFakeResult) (*Client, *messagingFake) {
	fake := &messagingFake{results: results, follow: true}
	return &Client{
		httpClient: fake,
		session: &session.VintedSession{
			Domain:    "www.vinted.de",
			CsrfToken: "synthetic-csrf",
			WarmedAt:  time.Now().UTC().Format(time.RFC3339),
		},
	}, fake
}

func TestValidConversationID(t *testing.T) {
	for _, id := range []string{syntheticConversationID, strings.ToUpper(syntheticConversationID)} {
		if !ValidConversationID(id) {
			t.Errorf("ValidConversationID(%q) = false", id)
		}
	}
	for _, id := range []string{
		"", "12345", "../inbox", syntheticConversationID + "/replies", syntheticConversationID + "?x=1",
		" " + syntheticConversationID, "0b7e6f4e3a1d4c559a2b6f1e2d3c4b5a", "zb7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a",
	} {
		if ValidConversationID(id) {
			t.Errorf("ValidConversationID(%q) = true", id)
		}
	}
}

func TestMessagingAPIHostIsDerivedFromAllowlistedMarketsOnly(t *testing.T) {
	for domain, want := range map[string]string{
		"www.vinted.de":    "api.vinted.de",
		"vinted.fr":        "api.vinted.fr",
		"www.vinted.co.uk": "api.vinted.co.uk",
		"www.vinted.si":    "api.vinted.si",
	} {
		got, err := messagingAPIHost(domain)
		if err != nil || got != want {
			t.Errorf("messagingAPIHost(%q) = %q, %v; want %q", domain, got, err, want)
		}
	}
	for _, domain := range []string{"", "example.com", "www.vinted.de.example.com", "api.vinted.de", "vinted.invalid"} {
		if got, err := messagingAPIHost(domain); err == nil {
			t.Errorf("messagingAPIHost(%q) = %q, want an error", domain, got)
		}
	}
}

func TestGetInboxReadsTheMessagingAPIAndMapsTheContract(t *testing.T) {
	client, fake := messagingClient(messagingFakeResult{status: 200, body: `{
		"available_filters": [], "current_filters": {}, "current_sort": "recent",
		"conversations": [
			{
				"id": "` + syntheticConversationID + `",
				"conversation_type": "item",
				"created_at": "2026-12-01T10:00:00+01:00",
				"is_unread_by_current_user": true,
				"data": {"inventory_items": [{"id": 7, "title": "Synthetic jacket", "photos": [{"url": "https://images.example.test/item.jpg"}]}]},
				"last_message": {"conversation_id": "` + syntheticConversationID + `", "created_at": "2026-12-02T09:00:00+01:00", "data": {"content": "Synthetic last message", "is_message_content_hidden": false}, "message_type": "legacy_reply", "sender_id": "42"},
				"opposite_users": [{"type": "member", "data": {"id": 77, "login_name": "synthetic-seller", "photo": {"url": "https://images.example.test/avatar.jpg"}}}]
			},
			{
				"id": "` + syntheticOtherID + `",
				"created_at": "2026-11-01T10:00:00Z",
				"is_unread_by_current_user": false,
				"data": {"inventory_items": [{"title": "Fallback title", "photos": []}, {"title": "Second"}]},
				"last_message": {"created_at": "2026-11-02T10:00:00Z", "data": {"content": "hidden text", "is_message_content_hidden": true}},
				"opposite_users": [{"type": "member", "data": {"id": "78", "login_name": "other-member", "photo": "javascript:alert(1)"}}]
			},
			{"id": "../not-a-uuid", "opposite_users": []}
		],
		"pagination": {"has_next": true, "has_prev": false, "next_cursor": "synthetic-cursor"}
	}`})

	inbox, err := client.GetInbox(25, "")
	if err != nil {
		t.Fatalf("GetInbox() error = %v", err)
	}
	if len(fake.requests) != 1 {
		t.Fatalf("request count = %d, want 1", len(fake.requests))
	}
	req := fake.requests[0]
	if req.Method != "GET" || req.URL.Host != "api.vinted.de" || req.URL.Path != "/messaging/main/inbox" || req.URL.RawQuery != "per_page=25" {
		t.Fatalf("request = %s %s", req.Method, req.URL)
	}
	for header, want := range map[string]string{
		"Origin":         "https://www.vinted.de",
		"Referer":        "https://www.vinted.de/inbox",
		"Sec-Fetch-Site": "same-site",
		"Sec-Fetch-Mode": "cors",
		"X-Csrf-Token":   "synthetic-csrf",
		"User-Agent":     defaultUserAgent,
	} {
		if got := req.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if fake.followAtRequest[0] || !fake.follow {
		t.Fatal("redirects must be off during the messaging request and restored after it")
	}

	if !inbox.Pagination.HasNext || inbox.Pagination.PerPage != 25 {
		t.Fatalf("pagination = %#v", inbox.Pagination)
	}
	if len(inbox.Conversations) != 2 {
		t.Fatalf("conversations = %d, want the 2 with a UUID", len(inbox.Conversations))
	}
	first := inbox.Conversations[0]
	if first.ID != syntheticConversationID || !first.Unread || first.ItemCount != 1 ||
		first.Description != "Synthetic last message" || first.UpdatedAt != "2026-12-02T09:00:00+01:00" ||
		first.OppositeUser.ID != 77 || first.OppositeUser.Login != "synthetic-seller" ||
		first.OppositeUser.Photo == nil || first.OppositeUser.Photo.URL != "https://images.example.test/avatar.jpg" ||
		len(first.ItemPhotos) != 1 || first.ItemPhotos[0].URL != "https://images.example.test/item.jpg" {
		t.Fatalf("first conversation = %#v", first)
	}
	second := inbox.Conversations[1]
	if second.Description != "Fallback title" || second.Unread || second.ItemCount != 2 ||
		second.OppositeUser.ID != 78 || second.OppositeUser.Photo != nil || len(second.ItemPhotos) != 0 {
		t.Fatalf("second conversation = %#v", second)
	}

	encoded, _ := json.Marshal(inbox)
	if strings.Contains(string(encoded), "hidden text") {
		t.Fatalf("contract leaked hidden content: %s", encoded)
	}
	if inbox.Pagination.NextCursor != "synthetic-cursor" {
		t.Fatalf("next_cursor = %q", inbox.Pagination.NextCursor)
	}
}

func TestGetInboxBoundsPerPage(t *testing.T) {
	for _, perPage := range []int{0, -1, 101} {
		client, fake := messagingClient(messagingFakeResult{status: 200, body: `{"conversations":[],"pagination":{"has_next":false}}`})
		inbox, err := client.GetInbox(perPage, "")
		if err != nil {
			t.Fatal(err)
		}
		if fake.requests[0].URL.RawQuery != "per_page=20" || inbox.Pagination.PerPage != 20 || inbox.Conversations == nil {
			t.Fatalf("per_page %d -> %s, %#v", perPage, fake.requests[0].URL.RawQuery, inbox)
		}
	}
}

func TestGetConversationMapsMessageTypes(t *testing.T) {
	client, fake := messagingClient(messagingFakeResult{status: 200, body: `{
		"id": "` + syntheticConversationID + `",
		"core_id_deprecated": 987654321,
		"allow_reply": true,
		"opposite_users": [{"type": "member", "data": {"id": 77, "login_name": "synthetic-seller"}}],
		"pagination": {"has_next": true, "has_prev": false},
		"messages": [
			{"id": "m1", "created_at": "2026-12-01T10:00:00Z", "message_type": "legacy_reply", "sender_id": "77",
			 "data": {"entity_type": "message", "created_at_ts": "x", "entity": {"id": 1, "body": "Hello from the seller", "user_id": 77, "is_hidden": false,
			   "photos": [{"url": "https://images.example.test/a.jpg"}, {"full_size_url": "http://insecure.example.test/b.jpg"}]}}},
			{"id": "m2", "created_at": "2026-12-01T10:01:00Z", "message_type": "legacy_reply", "sender_id": "42",
			 "data": {"entity_type": "message", "entity": {"body": "secret", "user_id": 42, "is_hidden": true}}},
			{"id": "m3", "created_at": "2026-12-01T10:02:00Z", "message_type": "legacy_offer_request", "sender_id": "42",
			 "data": {"entity_type": "offer_request_message", "entity": {"body": "Would you take this?", "user_id": 42, "price": "12.00", "currency": "EUR",
			   "price_label": "12,00 €", "original_price": "15.00", "original_price_label": "15,00 €", "status": "pending", "status_title": "Offer pending", "title": "Offer"}}},
			{"id": "m4", "created_at": "2026-12-01T10:03:00Z", "message_type": "legacy_status", "sender_id": "",
			 "data": {"entity_type": "status_message", "entity": {"title": "Offer declined", "template": "%{user} declined", "interpolation_values": []}}},
			{"id": "m5", "created_at": "2026-12-01T10:04:00Z", "message_type": "legacy_action",
			 "data": {"entity_type": "action_message", "entity": {"title": "", "template": "Please ship the item", "email": "x@example.test", "actions": []}}},
			{"id": "m6", "created_at": "2026-12-01T10:05:00Z", "message_type": "future_type", "data": {"entity": {"body": "ignored"}}},
			{"id": "m7", "created_at": "2026-12-01T10:06:00Z", "message_type": "legacy_offer_request", "sender_id": 77,
			 "data": {"entity": {"user_id": "77", "price": {"amount": "10.0", "currency_code": "EUR"}}}}
		]
	}`})

	detail, err := client.GetConversation(syntheticConversationID)
	if err != nil {
		t.Fatalf("GetConversation() error = %v", err)
	}
	req := fake.requests[0]
	if req.Method != "GET" || req.URL.Host != "api.vinted.de" || req.URL.Path != "/messaging/main/conversations/"+syntheticConversationID || req.URL.RawQuery != "" {
		t.Fatalf("request = %s %s", req.Method, req.URL)
	}
	if detail.Conversation.ID != syntheticConversationID || detail.Conversation.LegacyID != 987654321 || !detail.Conversation.AllowReply ||
		detail.Conversation.OppositeUser == nil || detail.Conversation.OppositeUser.Login != "synthetic-seller" || !detail.HasMoreMessages {
		t.Fatalf("conversation = %#v", detail.Conversation)
	}
	if len(detail.Messages) != 6 {
		t.Fatalf("messages = %d, want 6: %#v", len(detail.Messages), detail.Messages)
	}

	reply := detail.Messages[0]
	if reply.Kind != MessageKindMessage || reply.Body != "Hello from the seller" || reply.UserID != 77 || reply.IsSystem ||
		len(reply.Photos) != 1 || reply.Photos[0].URL != "https://images.example.test/a.jpg" || reply.ID != "m1" {
		t.Fatalf("reply = %#v", reply)
	}
	hidden := detail.Messages[1]
	if !hidden.IsHidden || hidden.Body != "" || hidden.UserID != 42 {
		t.Fatalf("hidden = %#v", hidden)
	}
	offer := detail.Messages[2]
	if offer.Kind != MessageKindOffer || offer.Body != "Would you take this?" || offer.UserID != 42 || offer.Offer == nil ||
		offer.Offer.Price != "12,00 €" || offer.Offer.OriginalPrice != "15,00 €" || offer.Offer.Status != "pending" ||
		offer.Offer.StatusTitle != "Offer pending" || offer.Offer.Title != "Offer" {
		t.Fatalf("offer = %#v", offer)
	}
	status := detail.Messages[3]
	if status.Kind != MessageKindStatus || !status.IsSystem || status.Body != "Offer declined" || status.UserID != 0 {
		t.Fatalf("status = %#v", status)
	}
	action := detail.Messages[4]
	if action.Kind != MessageKindStatus || action.Body != "Please ship the item" {
		t.Fatalf("action = %#v", action)
	}
	structured := detail.Messages[5]
	if structured.Offer == nil || structured.Offer.Price != "10.0 EUR" || structured.UserID != 77 {
		t.Fatalf("structured offer = %#v", structured)
	}

	encoded, _ := json.Marshal(detail)
	for _, leak := range []string{"secret", "x@example.test", "ignored", "insecure.example.test"} {
		if strings.Contains(string(encoded), leak) {
			t.Fatalf("contract contains %q: %s", leak, encoded)
		}
	}
}

func TestGetConversationRejectsAnotherConversation(t *testing.T) {
	client, _ := messagingClient(messagingFakeResult{status: 200, body: `{"id":"` + syntheticOtherID + `","messages":[]}`})
	if _, err := client.GetConversation(syntheticConversationID); err == nil {
		t.Fatal("a response for another conversation was accepted")
	}
}

func TestMessagingRejectsInvalidConversationIDsBeforeAnyRequest(t *testing.T) {
	for _, id := range []string{"", "123456", "../../api/v2/users/current", syntheticConversationID + "/../x"} {
		client, fake := messagingClient()
		if _, err := client.GetConversation(id); !errors.Is(err, ErrInvalidConversationID) {
			t.Errorf("GetConversation(%q) error = %v", id, err)
		}
		if err := client.ReplyToConversation(id, "synthetic"); !errors.Is(err, ErrInvalidConversationID) {
			t.Errorf("ReplyToConversation(%q) error = %v", id, err)
		}
		if len(fake.requests) != 0 {
			t.Fatalf("%d requests sent for invalid id %q", len(fake.requests), id)
		}
	}
}

func TestReplyToConversationPostsToTheMessagingAPI(t *testing.T) {
	client, fake := messagingClient(messagingFakeResult{status: 200, body: `{"id":"synthetic-reply"}`})
	if err := client.ReplyToConversation(syntheticConversationID, "Synthetic reply"); err != nil {
		t.Fatalf("ReplyToConversation() error = %v", err)
	}
	if len(fake.requests) != 1 {
		t.Fatalf("request count = %d", len(fake.requests))
	}
	req := fake.requests[0]
	if req.Method != "POST" || req.URL.Host != "api.vinted.de" || req.URL.Path != "/messaging/main/conversations/"+syntheticConversationID+"/replies" {
		t.Fatalf("request = %s %s", req.Method, req.URL)
	}
	if req.Header.Get("Content-Type") != "application/json" || req.Header.Get("Sec-Fetch-Site") != "same-site" || req.Header.Get("Origin") != "https://www.vinted.de" {
		t.Fatalf("headers = %v", req.Header)
	}
	var body map[string]interface{}
	if err := json.Unmarshal([]byte(fake.bodies[0]), &body); err != nil {
		t.Fatal(err)
	}
	if body["content"] != "Synthetic reply" || body["message_type"] != "legacy_reply" || len(body) != 3 {
		t.Fatalf("body = %v", body)
	}
	if photos, ok := body["photo_temp_uuids"].([]interface{}); !ok || len(photos) != 0 {
		t.Fatalf("photo_temp_uuids = %#v", body["photo_temp_uuids"])
	}
}

func TestMessagingFailuresAreTypedAndSanitized(t *testing.T) {
	tests := []struct {
		name     string
		result   messagingFakeResult
		status   int
		requests int
	}{
		{"retired html 404", messagingFakeResult{status: 404, body: "<html>synthetic private page</html>", headers: http.Header{"Content-Type": {"text/html"}}}, 404, 1},
		{"forbidden is not retried", messagingFakeResult{status: 403, body: `{"code":106,"message":"synthetic private text","message_code":"access_denied"}`}, 403, 1},
		{"rate limited", messagingFakeResult{status: 429, body: `{"message":"synthetic private text"}`, headers: http.Header{"Retry-After": {"30"}}}, 429, 1},
		{"redirect is not followed", messagingFakeResult{status: 302, body: "", headers: http.Header{"Location": {"https://example.test/elsewhere"}}}, 302, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, fake := messagingClient(tt.result)
			client.session.RefreshToken = "synthetic-refresh"
			_, err := client.GetInbox(20, "")
			if err == nil {
				t.Fatal("error expected")
			}
			if got := UpstreamStatus(err); got != tt.status {
				t.Fatalf("UpstreamStatus = %d, want %d (%v)", got, tt.status, err)
			}
			if strings.Contains(err.Error(), "synthetic private") {
				t.Fatalf("error leaks upstream text: %v", err)
			}
			if len(fake.requests) != tt.requests {
				t.Fatalf("requests = %d, want %d", len(fake.requests), tt.requests)
			}
			if tt.status == 429 && UpstreamRetryAfter(err) != 30*time.Second {
				t.Fatalf("Retry-After = %v", UpstreamRetryAfter(err))
			}
		})
	}
}

func TestMessagingRejectsOversizedResponses(t *testing.T) {
	client, _ := messagingClient(messagingFakeResult{status: 200, body: `{"conversations":[` + strings.Repeat(" ", maxMessagingResponseBytes) + `]}`})
	if _, err := client.GetInbox(20, ""); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized response error = %v", err)
	}
}

func TestMessagingRejectsMalformedPayloads(t *testing.T) {
	client, _ := messagingClient(messagingFakeResult{status: 200, body: `<html>challenge</html>`})
	if _, err := client.GetInbox(20, ""); err == nil {
		t.Fatal("malformed inbox accepted")
	}
}

func TestMessagingHostReceivesTheSessionLikeABrowser(t *testing.T) {
	client, err := NewClient(&session.VintedSession{
		Domain:       "www.vinted.de",
		AccessToken:  "synthetic-access",
		RefreshToken: "synthetic-refresh",
	})
	if err != nil {
		t.Fatal(err)
	}
	marketplaceURL, _ := url.Parse("https://www.vinted.de/")
	apiURL, _ := url.Parse("https://api.vinted.de/")
	client.httpClient.SetCookies(marketplaceURL, []*http.Cookie{{Name: "anon_id", Value: "synthetic-anon", Path: "/"}})
	client.injectAuthCookie()

	host, err := messagingAPIHost(client.session.Domain)
	if err != nil {
		t.Fatal(err)
	}
	client.shareSessionWithAPIHost(host)

	counts := map[string]int{}
	values := map[string]string{}
	for _, cookie := range client.httpClient.GetCookies(apiURL) {
		counts[cookie.Name]++
		values[cookie.Name] = cookie.Value
	}
	if counts["access_token_web"] != 1 || values["access_token_web"] != "synthetic-access" {
		t.Fatalf("api host access cookie count=%d", counts["access_token_web"])
	}
	if counts["refresh_token_web"] != 1 || counts["anon_id"] != 1 || values["anon_id"] != "synthetic-anon" {
		t.Fatalf("api host cookies = %v", counts)
	}

	for _, other := range []string{"https://api.vinted.fr/", "https://example.test/", "https://vinted.de.example.test/"} {
		otherURL, _ := url.Parse(other)
		if leaked := client.httpClient.GetCookies(otherURL); len(leaked) != 0 {
			t.Fatalf("session reached %s: %d cookies", other, len(leaked))
		}
	}
}

const syntheticInquiryAnswer = `{"conversation_id":"` + syntheticConversationID + `","inquiry_id":"synthetic-inquiry","transaction_id":"synthetic-transaction"}`

func requestPaths(fake *messagingFake) []string {
	paths := make([]string, 0, len(fake.requests))
	for _, req := range fake.requests {
		paths = append(paths, req.Method+" "+req.URL.Host+req.URL.Path)
	}
	return paths
}

func TestSendMessageStartsAnInquiryAndSendsTheTextOnce(t *testing.T) {
	client, fake := messagingClient(
		messagingFakeResult{status: 200, body: syntheticInquiryAnswer},
		messagingFakeResult{status: 200, body: `{}`},
	)
	conversationID, err := client.SendMessage(123456789, 987654, "Synthetic first message")
	if err != nil || conversationID != syntheticConversationID {
		t.Fatalf("SendMessage() = %q, %v", conversationID, err)
	}
	want := []string{
		"POST api.vinted.de/messaging/main/inquiries",
		"POST api.vinted.de/messaging/main/conversations/" + syntheticConversationID + "/replies",
	}
	if got := requestPaths(fake); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v", got, want)
	}

	inquiry := fake.requests[0]
	if inquiry.Header.Get("Content-Type") != "application/json" || inquiry.Header.Get("Origin") != "https://www.vinted.de" ||
		inquiry.Header.Get("Referer") != "https://www.vinted.de/items/123456789" || inquiry.Header.Get("Sec-Fetch-Site") != "same-site" {
		t.Fatalf("inquiry headers = %v", inquiry.Header)
	}
	if fake.followAtRequest[0] || fake.followAtRequest[1] {
		t.Fatal("redirects followed during a messaging mutation")
	}
	// The ids travel as JSON strings, exactly as the web app sends them.
	var inquiryBody map[string]json.RawMessage
	if err := json.Unmarshal([]byte(fake.bodies[0]), &inquiryBody); err != nil {
		t.Fatal(err)
	}
	if len(inquiryBody) != 2 || string(inquiryBody["item_ids"]) != `["123456789"]` || string(inquiryBody["receiver_id"]) != `"987654"` {
		t.Fatalf("inquiry body = %s", fake.bodies[0])
	}

	var replyBody map[string]interface{}
	if err := json.Unmarshal([]byte(fake.bodies[1]), &replyBody); err != nil {
		t.Fatal(err)
	}
	if replyBody["content"] != "Synthetic first message" || replyBody["message_type"] != "legacy_reply" || len(replyBody) != 3 {
		t.Fatalf("reply body = %v", replyBody)
	}
}

func TestSendAutomaticMessageUsesTheSameTwoRequests(t *testing.T) {
	client, fake := messagingClient(
		messagingFakeResult{status: 200, body: syntheticInquiryAnswer},
		messagingFakeResult{status: 200, body: `{}`},
	)
	if err := client.SendAutomaticMessage(123456789, 987654, "Synthetic"); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 || !strings.HasSuffix(fake.requests[0].URL.Path, "/inquiries") || !strings.HasSuffix(fake.requests[1].URL.Path, "/replies") {
		t.Fatalf("requests = %v", requestPaths(fake))
	}
}

func TestSendMessageRejectsInvalidTargetsBeforeAnyRequest(t *testing.T) {
	for _, ids := range [][2]int64{{0, 1}, {1, 0}, {-5, 1}, {1, -5}} {
		client, fake := messagingClient()
		if _, err := client.SendMessage(ids[0], ids[1], "Synthetic"); err == nil {
			t.Fatalf("SendMessage(%d, %d) accepted", ids[0], ids[1])
		}
		if err := client.SendAutomaticMessage(ids[0], ids[1], "Synthetic"); err == nil {
			t.Fatalf("SendAutomaticMessage(%d, %d) accepted", ids[0], ids[1])
		}
		if len(fake.requests) != 0 {
			t.Fatalf("%d requests for invalid target", len(fake.requests))
		}
	}
}

func TestSendMessageNeverRepliesWithoutAValidConversationID(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"conversation_id":""}`,
		`{"conversation_id":12345}`,
		`{"conversation_id":"../../api/v2/users/current"}`,
		`{"conversation_id":"` + syntheticConversationID + `/replies"}`,
		`<html>synthetic</html>`,
	} {
		client, fake := messagingClient(messagingFakeResult{status: 200, body: body})
		_, err := client.SendMessage(1, 2, "Synthetic")
		var created *ConversationCreatedError
		if err == nil || errors.As(err, &created) {
			t.Fatalf("inquiry answer %s: err = %v", body, err)
		}
		if len(fake.requests) != 1 {
			t.Fatalf("inquiry answer %s: requests = %v", body, requestPaths(fake))
		}
	}
}

func TestSendMessageDoesNotRetryOnDenialOrRateLimit(t *testing.T) {
	for _, status := range []int{403, 429} {
		client, fake := messagingClient(messagingFakeResult{status: status, body: `{"code":106,"message":"synthetic private","message_code":"access_denied"}`})
		client.session.RefreshToken = "synthetic-refresh"
		_, err := client.SendMessage(1, 2, "Synthetic")
		if UpstreamStatus(err) != status || len(fake.requests) != 1 {
			t.Fatalf("HTTP %d: err=%v requests=%v", status, err, requestPaths(fake))
		}
		if strings.Contains(err.Error(), "synthetic private") {
			t.Fatalf("error leaks upstream text: %v", err)
		}
	}
}

func TestSendMessageRefreshesOnceAfterUnauthorizedInquiry(t *testing.T) {
	client, fake := messagingClient(
		messagingFakeResult{status: 401, body: `{"code":100,"message_code":"invalid_authentication_token"}`},
		messagingFakeResult{status: 200, body: `{}`, cookies: []*http.Cookie{{Name: "access_token_web", Value: "synthetic-new-access", Path: "/"}}},
		messagingFakeResult{status: 200, body: syntheticInquiryAnswer},
		messagingFakeResult{status: 200, body: `{}`},
	)
	client.session.AccessToken = "synthetic-old-access"
	client.session.RefreshToken = "synthetic-refresh"

	conversationID, err := client.SendMessage(1, 2, "Synthetic")
	if err != nil || conversationID != syntheticConversationID {
		t.Fatalf("SendMessage() = %q, %v; requests %v", conversationID, err, requestPaths(fake))
	}
	want := []string{
		"POST api.vinted.de/messaging/main/inquiries",
		"POST www.vinted.de/web/api/auth/refresh",
		"POST api.vinted.de/messaging/main/inquiries",
		"POST api.vinted.de/messaging/main/conversations/" + syntheticConversationID + "/replies",
	}
	if got := requestPaths(fake); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	if client.session.AccessToken != "synthetic-new-access" {
		t.Fatal("refreshed token not kept")
	}
}

func TestSendMessageWithoutRefreshTokenStopsAtUnauthorized(t *testing.T) {
	client, fake := messagingClient(messagingFakeResult{status: 401, body: `{}`})
	if _, err := client.SendMessage(1, 2, "Synthetic"); UpstreamStatus(err) != 401 || len(fake.requests) != 1 {
		t.Fatalf("err=%v requests=%v", err, requestPaths(fake))
	}
}

func TestSendMessageReportsACreatedConversationWhenTheTextFails(t *testing.T) {
	for _, status := range []int{401, 403, 429, 500} {
		client, fake := messagingClient(
			messagingFakeResult{status: 200, body: syntheticInquiryAnswer},
			messagingFakeResult{status: status, body: `{"message":"synthetic private"}`},
		)
		client.session.RefreshToken = "synthetic-refresh"
		conversationID, err := client.SendMessage(1, 2, "Synthetic")
		var created *ConversationCreatedError
		if !errors.As(err, &created) || created.ConversationID != syntheticConversationID || conversationID != syntheticConversationID {
			t.Fatalf("HTTP %d: err = %v", status, err)
		}
		if UpstreamStatus(err) != status || !strings.Contains(err.Error(), "conversation was created but the message was not sent") {
			t.Fatalf("HTTP %d: err = %v", status, err)
		}
		if strings.Contains(err.Error(), "synthetic private") {
			t.Fatalf("error leaks upstream text: %v", err)
		}
		// The text is never sent a second time, not even after a 401.
		if len(fake.requests) != 2 {
			t.Fatalf("HTTP %d: requests = %v", status, requestPaths(fake))
		}
	}
}

func TestGetInboxForwardsTheCursorExactly(t *testing.T) {
	cursor := "eyJpZCI6IjEyMyJ9+/a_b-c.d=="
	client, fake := messagingClient(messagingFakeResult{status: 200, body: `{"conversations":[],"pagination":{"has_next":false,"has_prev":true,"next_cursor":"","prev_cursor":"x"}}`})
	inbox, err := client.GetInbox(25, cursor)
	if err != nil {
		t.Fatal(err)
	}
	req := fake.requests[0]
	if req.URL.Host != "api.vinted.de" || req.URL.Path != "/messaging/main/inbox" ||
		req.URL.RawQuery != "next_cursor=eyJpZCI6IjEyMyJ9%2B%2Fa_b-c.d%3D%3D" || req.URL.Query().Get("next_cursor") != cursor || len(req.URL.Query()) != 1 {
		t.Fatalf("request = %s", req.URL)
	}
	if inbox.Pagination.HasNext || inbox.Pagination.NextCursor != "" {
		t.Fatalf("pagination = %#v", inbox.Pagination)
	}
}

func TestGetInboxRejectsInvalidCursorsBeforeAnyRequest(t *testing.T) {
	for _, cursor := range []string{" ", "a b", "a&per_page=1", "a?b", "a#b", "a%2F", "a\nb", "ü", strings.Repeat("a", 513)} {
		client, fake := messagingClient()
		if _, err := client.GetInbox(20, cursor); !errors.Is(err, ErrInvalidInboxCursor) {
			t.Errorf("cursor %q: err = %v", cursor, err)
		}
		if len(fake.requests) != 0 {
			t.Fatalf("cursor %q sent %d requests", cursor, len(fake.requests))
		}
	}
	if !ValidInboxCursor(strings.Repeat("a", 512)) {
		t.Fatal("cursor at the length bound rejected")
	}
}

func TestGetInboxExposesOnlyAValidNextCursor(t *testing.T) {
	for _, tc := range []struct {
		pagination string
		want       string
	}{
		{`{"has_next":true,"next_cursor":"c2Vjb25k"}`, "c2Vjb25k"},
		{`{"has_next":false,"next_cursor":"c2Vjb25k"}`, ""},
		{`{"has_next":true,"next_cursor":"bad cursor"}`, ""},
		{`{"has_next":true,"next_cursor":"` + strings.Repeat("a", 513) + `"}`, ""},
		{`{"has_next":true,"next_cursor":12345}`, ""},
		{`{"has_next":true}`, ""},
	} {
		client, _ := messagingClient(messagingFakeResult{status: 200, body: `{"conversations":[],"pagination":` + tc.pagination + `}`})
		inbox, err := client.GetInbox(20, "")
		if err != nil {
			t.Fatal(err)
		}
		if inbox.Pagination.NextCursor != tc.want {
			t.Fatalf("%s: next_cursor = %q, want %q", tc.pagination, inbox.Pagination.NextCursor, tc.want)
		}
		encoded, _ := json.Marshal(inbox.Pagination)
		if tc.want == "" && strings.Contains(string(encoded), "next_cursor") {
			t.Fatalf("%s: empty cursor exposed: %s", tc.pagination, encoded)
		}
	}
}
