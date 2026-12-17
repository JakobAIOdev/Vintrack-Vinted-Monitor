package vinted

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"vintrack-vinted/internal/session"

	http "github.com/bogdanfinn/fhttp"
)

// Offer and buy-start tests. Every id, price and token is synthetic and no
// request leaves the process.

const syntheticOfferConfirmed = `{"code":0,"offer_request":{"currency":"EUR","id":31,"offer":null,"price":{"amount":"12.5","currency_code":"EUR"},"status":10,"transaction_id":77}}`

func offerInquiryAnswer(transactionID string) messagingFakeResult {
	return messagingFakeResult{status: 200, body: `{"conversation_id":"` + syntheticConversationID + `","inquiry_id":"synthetic-inquiry","transaction_id":` + transactionID + `}`}
}

func TestCoreAPIHostIsDerivedFromAllowlistedMarketsOnly(t *testing.T) {
	for domain, want := range map[string]string{
		"www.vinted.de":    "core.vinted.de",
		"vinted.fr":        "core.vinted.fr",
		"WWW.VINTED.CO.UK": "core.vinted.co.uk",
		"www.vinted.si":    "core.vinted.si",
		// The US core host was not observed; US core calls stay on www.
		"www.vinted.com": "www.vinted.com",
		"vinted.com":     "www.vinted.com",
	} {
		got, err := coreAPIHost(domain)
		if err != nil || got != want {
			t.Errorf("coreAPIHost(%q) = %q, %v; want %q", domain, got, err, want)
		}
	}
	for _, domain := range []string{"", "example.com", "www.vinted.de.example.com", "core.vinted.de", "vinted.invalid"} {
		if got, err := coreAPIHost(domain); err == nil {
			t.Errorf("coreAPIHost(%q) = %q, want an error", domain, got)
		}
	}
}

func TestSendOfferAsksTheInquiryThenTheCoreOfferRequest(t *testing.T) {
	for _, send := range []struct {
		name string
		call func(*Client) error
	}{
		{"manual", func(c *Client) error { return c.SendOffer(123456789, 987654, "12.50", "EUR") }},
		{"automatic", func(c *Client) error { return c.SendAutomaticOffer(123456789, 987654, "12.50", "EUR") }},
	} {
		t.Run(send.name, func(t *testing.T) {
			client, fake := messagingClient(offerInquiryAnswer(`"77"`), messagingFakeResult{status: 200, body: syntheticOfferConfirmed})
			if err := send.call(client); err != nil {
				t.Fatalf("offer error = %v", err)
			}
			want := []string{
				"POST api.vinted.de/messaging/main/inquiries",
				"POST core.vinted.de/api/v2/transactions/77/offer_requests",
			}
			if got := requestPaths(fake); strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("requests = %v, want %v", got, want)
			}
			var inquiry map[string]json.RawMessage
			if err := json.Unmarshal([]byte(fake.bodies[0]), &inquiry); err != nil {
				t.Fatal(err)
			}
			if string(inquiry["item_ids"]) != `["123456789"]` || string(inquiry["receiver_id"]) != `"987654"` || len(inquiry) != 2 {
				t.Fatalf("inquiry body = %s", fake.bodies[0])
			}
			if fake.bodies[1] != `{"offer_request":{"currency":"EUR","price":"12.50"}}` {
				t.Fatalf("offer body = %s", fake.bodies[1])
			}
			offer := fake.requests[1]
			for header, want := range map[string]string{
				"Origin":         "https://www.vinted.de",
				"Referer":        "https://www.vinted.de/items/123456789",
				"Sec-Fetch-Site": "same-site",
				"Content-Type":   "application/json",
				"X-Csrf-Token":   "synthetic-csrf",
			} {
				if got := offer.Header.Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
			if fake.followAtRequest[0] || fake.followAtRequest[1] || !fake.follow {
				t.Fatal("redirects must be off during the requests and restored after them")
			}
		})
	}
}

func TestSendOfferNeedsAValidTransactionID(t *testing.T) {
	for _, transactionID := range []string{`null`, `0`, `-1`, `77.5`, `"077"`, `"abc"`, `9007199254740992`, `"9007199254740992"`, `true`} {
		client, fake := messagingClient(offerInquiryAnswer(transactionID), messagingFakeResult{status: 200, body: syntheticOfferConfirmed})
		err := client.SendOffer(1, 2, "10", "EUR")
		var unconfirmed *OfferNotConfirmedError
		if err == nil || errors.As(err, &unconfirmed) || len(fake.requests) != 1 {
			t.Fatalf("transaction_id %s: err=%v requests=%v", transactionID, err, requestPaths(fake))
		}
	}
	client, fake := messagingClient(messagingFakeResult{status: 200, body: `{"conversation_id":"` + syntheticConversationID + `"}`})
	if err := client.SendAutomaticOffer(1, 2, "10", "EUR"); err == nil || len(fake.requests) != 1 {
		t.Fatalf("missing transaction_id: err=%v requests=%v", err, requestPaths(fake))
	}
}

func TestSendOfferValidatesInputBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		item, seller    int64
		price, currency string
	}{
		{0, 2, "10", "EUR"}, {1, 0, "10", "EUR"}, {-1, 2, "10", "EUR"}, {maxCheckoutSafeID + 1, 2, "10", "EUR"},
		{1, 2, "", "EUR"}, {1, 2, "10,50", "EUR"}, {1, 2, "10.505", "EUR"}, {1, 2, "-10", "EUR"}, {1, 2, "1e3", "EUR"},
		{1, 2, "10", "eur"}, {1, 2, "10", ""}, {1, 2, "10", "EURO"},
	} {
		client, fake := messagingClient()
		if err := client.SendOffer(tc.item, tc.seller, tc.price, tc.currency); !errors.Is(err, ErrInvalidOffer) {
			t.Errorf("SendOffer(%+v) error = %v", tc, err)
		}
		if err := client.SendAutomaticOffer(tc.item, tc.seller, tc.price, tc.currency); !errors.Is(err, ErrInvalidOffer) {
			t.Errorf("SendAutomaticOffer(%+v) error = %v", tc, err)
		}
		if len(fake.requests) != 0 {
			t.Fatalf("%d requests for invalid offer %+v", len(fake.requests), tc)
		}
	}
}

func TestSendOfferRefreshesOnlyTheInquiry(t *testing.T) {
	client, fake := messagingClient(
		messagingFakeResult{status: 401, body: `{"code":100,"message_code":"invalid_authentication_token"}`},
		messagingFakeResult{status: 200, body: `{}`, cookies: []*http.Cookie{{Name: "access_token_web", Value: "synthetic-new-access", Path: "/"}}},
		offerInquiryAnswer(`77`),
		messagingFakeResult{status: 200, body: syntheticOfferConfirmed},
	)
	client.session.AccessToken = "synthetic-old-access"
	client.session.RefreshToken = "synthetic-refresh"
	if err := client.SendOffer(1, 2, "10", "EUR"); err != nil {
		t.Fatalf("SendOffer() error = %v; requests %v", err, requestPaths(fake))
	}
	want := []string{
		"POST api.vinted.de/messaging/main/inquiries",
		"POST www.vinted.de/web/api/auth/refresh",
		"POST api.vinted.de/messaging/main/inquiries",
		"POST core.vinted.de/api/v2/transactions/77/offer_requests",
	}
	if got := requestPaths(fake); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v", got, want)
	}
}

func TestSendOfferInquiryDenialsAreNotRetried(t *testing.T) {
	for _, status := range []int{401, 403, 429} {
		for _, automatic := range []bool{false, true} {
			client, fake := messagingClient(messagingFakeResult{status: status, body: `{"message":"synthetic private"}`})
			if status != 401 || automatic {
				client.session.RefreshToken = "synthetic-refresh"
			}
			var err error
			if automatic {
				err = client.SendAutomaticOffer(1, 2, "10", "EUR")
			} else {
				err = client.SendOffer(1, 2, "10", "EUR")
			}
			if UpstreamStatus(err) != status || len(fake.requests) != 1 || strings.Contains(err.Error(), "synthetic private") {
				t.Fatalf("HTTP %d automatic=%v: err=%v requests=%v", status, automatic, err, requestPaths(fake))
			}
		}
	}
}

func TestSendOfferNeverRetriesTheOfferRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result messagingFakeResult
		status int
	}{
		{"unauthorized", messagingFakeResult{status: 401, body: `{"code":100,"message_code":"invalid_authentication_token"}`}, 401},
		{"refused", messagingFakeResult{status: 400, body: `{"code":99,"message":"synthetic private","message_code":"offer_price_too_low"}`}, 400},
		{"forbidden", messagingFakeResult{status: 403, body: `{"message":"synthetic private"}`}, 403},
		{"rate limited", messagingFakeResult{status: 429, body: `{"message":"synthetic private"}`}, 429},
		{"server error", messagingFakeResult{status: 500, body: `synthetic private`}, 500},
		{"non-zero code", messagingFakeResult{status: 200, body: `{"code":7,"offer_request":{"id":31}}`}, 0},
		{"no offer request", messagingFakeResult{status: 200, body: `{"code":0}`}, 0},
		{"zero id", messagingFakeResult{status: 200, body: `{"code":0,"offer_request":{"id":0}}`}, 0},
		{"malformed", messagingFakeResult{status: 200, body: `<html>synthetic private</html>`}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, fake := messagingClient(offerInquiryAnswer(`"77"`), tc.result)
			client.session.RefreshToken = "synthetic-refresh"
			err := client.SendOffer(1, 2, "10", "EUR")
			var unconfirmed *OfferNotConfirmedError
			if !errors.As(err, &unconfirmed) || unconfirmed.ConversationID != syntheticConversationID {
				t.Fatalf("err = %v", err)
			}
			if !strings.Contains(err.Error(), "no offer was confirmed") || strings.Contains(err.Error(), "synthetic private") {
				t.Fatalf("err = %v", err)
			}
			if UpstreamStatus(err) != tc.status {
				t.Fatalf("UpstreamStatus = %d, want %d", UpstreamStatus(err), tc.status)
			}
			if len(fake.requests) != 2 {
				t.Fatalf("offer request repeated: %v", requestPaths(fake))
			}
		})
	}
}

func TestSendOfferOnTheUSMarketKeepsCoreCallsOnTheMarketplaceHost(t *testing.T) {
	client, fake := messagingClient(offerInquiryAnswer(`77`), messagingFakeResult{status: 200, body: syntheticOfferConfirmed})
	client.session.Domain = "www.vinted.com"
	if err := client.SendOffer(1, 2, "10", "USD"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST api.www.vinted.com/messaging/main/inquiries",
		"POST www.vinted.com/api/v2/transactions/77/offer_requests",
	}
	if got := requestPaths(fake); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	if got := fake.requests[1].Header.Get("Sec-Fetch-Site"); got != "same-origin" {
		t.Fatalf("Sec-Fetch-Site = %q", got)
	}
}

func TestBuildPurchaseCheckoutUsesTheCoreHost(t *testing.T) {
	client, fake := messagingClient(messagingFakeResult{status: 200, body: `{"purchase":{"id":"synthetic-purchase"},"checksum":"synthetic-checksum"}`})
	build, err := client.buildPurchaseCheckout(123, 77, "synthetic-incognia")
	if err != nil || build.PurchaseID != "synthetic-purchase" || build.Checksum != "synthetic-checksum" {
		t.Fatalf("build = %#v, %v", build, err)
	}
	req := fake.requests[0]
	if req.Method != "POST" || req.URL.Host != "core.vinted.de" || req.URL.Path != "/api/v2/purchases/checkout/build" {
		t.Fatalf("request = %s %s", req.Method, req.URL)
	}
	if req.Header.Get("X-Incognia-Request-Token") != "synthetic-incognia" || req.Header.Get("Sec-Fetch-Site") != "same-site" ||
		req.Header.Get("Referer") != "https://www.vinted.de/items/123" {
		t.Fatalf("headers = %v", req.Header)
	}
	if fake.bodies[0] != `{"purchase_items":[{"id":77,"type":"transaction"}]}` {
		t.Fatalf("build body = %s", fake.bodies[0])
	}
	if fake.followAtRequest[0] {
		t.Fatal("redirect followed during checkout build")
	}
}

func TestPrepareCheckoutStartsWithTheInquiryAndBuildsOnCore(t *testing.T) {
	client, fake := messagingClient(offerInquiryAnswer(`"77"`), messagingFakeResult{status: 500, body: `synthetic private`})
	var checkpoints []string
	link, err := client.PrepareCheckout(123, 456, func(link session.CheckoutLink) error {
		checkpoints = append(checkpoints, link.Status)
		return nil
	}, CheckoutPreferences{Shipping: "home", Payment: "paypal"})
	if err == nil || CheckoutFailureStep(err) != "build" || link == nil || link.TransactionID != 77 {
		t.Fatalf("PrepareCheckout() = %#v, %v", link, err)
	}
	want := []string{
		"POST api.vinted.de/messaging/main/inquiries",
		"POST core.vinted.de/api/v2/purchases/checkout/build",
	}
	if got := requestPaths(fake); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	if strings.Join(checkpoints, ",") != "transaction_creating,checkout_building" {
		t.Fatalf("checkpoints = %v", checkpoints)
	}
}

func TestBuyInquiryFailureKeepsTheTransactionStepLabel(t *testing.T) {
	client, fake := messagingClient(messagingFakeResult{status: 429, body: `{}`})
	_, err := client.createBuyTransaction(123, 456)
	if CheckoutFailureStep(err) != "transaction" || UpstreamStatus(err) != 429 || len(fake.requests) != 1 {
		t.Fatalf("err = %v (%s), requests %v", err, CheckoutFailureStep(err), requestPaths(fake))
	}
}
