package scraper

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"vintrack-worker/internal/model"
	"vintrack-worker/internal/webpush"
)

type fakePushDevices struct {
	gone []webpush.Subscription
	sent []int64
}

func (f *fakePushDevices) removeGone(_ context.Context, gone []webpush.Subscription) {
	f.gone = append(f.gone, gone...)
}

func (f *fakePushDevices) markSent(_ context.Context, ids []int64) { f.sent = append(f.sent, ids...) }

func devices(ids ...int64) []webpush.Subscription {
	subscriptions := make([]webpush.Subscription, len(ids))
	for i, id := range ids {
		subscriptions[i] = webpush.Subscription{ID: id, Endpoint: "https://fcm.googleapis.com/fcm/send/" + string(rune('a'+id))}
	}
	return subscriptions
}

func resultsByID(results map[int64]webpush.Result) func(context.Context, webpush.Subscription) webpush.Result {
	return func(_ context.Context, subscription webpush.Subscription) webpush.Result {
		return results[subscription.ID]
	}
}

func TestDeliverPushSucceedsWhenAnyDeviceAccepts(t *testing.T) {
	store := &fakePushDevices{}
	result := deliverPush(context.Background(), devices(1, 2, 3), resultsByID(map[int64]webpush.Result{
		1: {Gone: true},
		2: {Retryable: true, Detail: "push service error (HTTP 503)"},
		3: {Success: true},
	}), store)
	if !result.Success {
		t.Fatalf("result = %+v", result)
	}
	if len(store.sent) != 1 || store.sent[0] != 3 {
		t.Fatalf("sent = %v", store.sent)
	}
	if len(store.gone) != 1 || store.gone[0].ID != 1 {
		t.Fatalf("gone = %v", store.gone)
	}
}

func TestPushMessageShowsMarketVerdictAndRisk(t *testing.T) {
	item := model.Item{
		ID: 1, Title: "Nike Dunk", Price: "34 EUR", PriceMinor: 3400, Currency: "EUR", URL: "https://www.vinted.de/items/1",
		MarketEstimate: &model.MarketEstimate{MedianMinor: 5000, P25Minor: 4200, P75Minor: 6000, SampleSize: 9, Confidence: "high", Deal: true},
	}
	body := func() string {
		return pushMessageFor(model.AlertDelivery{Payload: model.AlertNotificationPayload{Item: &item}}).Body
	}
	if got := body(); !strings.Contains(got, "Deal: 32% below market") {
		t.Fatalf("body = %q", got)
	}
	item.Deal, item.RiskSignals = false, []string{model.RiskSignalNewSellerLowPrice}
	if got := body(); !strings.Contains(got, "Check first: 32% below market · ⚠️ New seller") {
		t.Fatalf("body = %q", got)
	}
}

func TestDeliverPushRetriesWhenNoDeviceAcceptedYet(t *testing.T) {
	store := &fakePushDevices{}
	result := deliverPush(context.Background(), devices(1, 2), resultsByID(map[int64]webpush.Result{
		1: {Retryable: true, RetryAfter: 3 * time.Second, Status: 429, Detail: "push service rate limited"},
		2: {Retryable: true, RetryAfter: 7 * time.Second, Status: 503, Detail: "push service error (HTTP 503)"},
	}), store)
	if result.Success || !result.Retryable || result.RetryAfter != 7*time.Second {
		t.Fatalf("result = %+v", result)
	}
}

func TestDeliverPushFailsWhenEveryDeviceIsGone(t *testing.T) {
	store := &fakePushDevices{}
	result := deliverPush(context.Background(), devices(1, 2), resultsByID(map[int64]webpush.Result{
		1: {Gone: true}, 2: {Gone: true},
	}), store)
	if result.Success || result.Retryable || result.ReasonCode != "invalid_destination" {
		t.Fatalf("result = %+v", result)
	}
	if len(store.gone) != 2 {
		t.Fatalf("gone = %v", store.gone)
	}
}

func TestDeliverPushReportsPermanentRejection(t *testing.T) {
	result := deliverPush(context.Background(), devices(1), resultsByID(map[int64]webpush.Result{
		1: {Status: 403, Detail: "push service rejected the message (HTTP 403): BadJwtToken"},
	}), &fakePushDevices{})
	if result.Success || result.Retryable || result.ReasonCode != "provider_rejected" || !strings.Contains(result.Detail, "BadJwtToken") {
		t.Fatalf("result = %+v", result)
	}
}

func TestDeliverPushWithoutDevicesIsInvalidDestination(t *testing.T) {
	result := deliverPush(context.Background(), nil, nil, &fakePushDevices{})
	if result.ReasonCode != "invalid_destination" || result.Retryable {
		t.Fatalf("result = %+v", result)
	}
}

func TestPushMessageForItem(t *testing.T) {
	message := pushMessageFor(model.AlertDelivery{
		Kind: "item_match",
		Payload: model.AlertNotificationPayload{
			MonitorName: "Vintage jackets",
			Item: &model.Item{
				ID: 42, Title: "Levi's trucker jacket", Price: "20.00 €", TotalPrice: "22.10 €",
				Size: "M", Brand: "Levi's", URL: "https://www.vinted.de/items/42-levis",
				ImageURL: "https://images1.vinted.net/t/42.webp",
			},
		},
	})
	if message.Title != "Levi's trucker jacket" ||
		message.Body != "22.10 € · M · Levi's · Vintage jackets" ||
		message.URL != "https://www.vinted.de/items/42-levis" ||
		message.Image != "https://images1.vinted.net/t/42.webp" ||
		message.Tag != "item-42" {
		t.Fatalf("message = %+v", message)
	}
}

func TestPushMessageLinksOnlyToVintedOrTheDashboard(t *testing.T) {
	for raw, want := range map[string]string{
		"https://www.vinted.co.uk/items/1":       "https://www.vinted.co.uk/items/1",
		"https://vinted.fr/items/1":              "https://vinted.fr/items/1",
		"http://www.vinted.de/items/1":           "/feed",
		"https://www.vinted.de.evil.example/x":   "/feed",
		"https://evil.example/www.vinted.de":     "/feed",
		"javascript:alert(1)":                    "/feed",
		"":                                       "/feed",
		"https://notvinted.de/items/1":           "/feed",
		"https://www.vinted.com/items/1?ref=abc": "https://www.vinted.com/items/1?ref=abc",
	} {
		if got := listingURL(raw); got != want {
			t.Errorf("listingURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestPushMessageForPriceDropAndStatus(t *testing.T) {
	drop := pushMessageFor(model.AlertDelivery{
		Kind: "price_drop", PriceWatchID: 7,
		Payload: model.AlertNotificationPayload{PriceDrop: &model.PriceDropAlert{
			WatchID: 7, Title: "Nike Air Max", URL: "https://www.vinted.de/items/9",
			PreviousPriceMinor: 4500, NewPriceMinor: 3999, CurrencyCode: "eur",
		}},
	})
	if drop.Title != "Price drop: Nike Air Max" || drop.Body != "45.00 EUR → 39.99 EUR" || drop.Tag != "price-watch-7" {
		t.Fatalf("drop = %+v", drop)
	}

	status := pushMessageFor(model.AlertDelivery{
		Kind:    "monitor_paused",
		Payload: model.AlertNotificationPayload{Title: "Monitor paused", Message: "Jackets was paused."},
	})
	if status.Title != "Monitor paused" || status.Body != "Jackets was paused." || status.URL != "/dashboard" {
		t.Fatalf("status = %+v", status)
	}

	test := pushMessageFor(model.AlertDelivery{Kind: "push_test", Payload: model.AlertNotificationPayload{Title: "Push works"}})
	if test.URL != "/feed" || test.Title != "Push works" {
		t.Fatalf("test = %+v", test)
	}
}

func TestPushMessageIsBounded(t *testing.T) {
	message := pushMessageFor(model.AlertDelivery{
		Kind: "item_match",
		Payload: model.AlertNotificationPayload{Item: &model.Item{
			ID: 1, Title: strings.Repeat("ä", 500), Size: strings.Repeat("x", 1000),
			URL: "https://www.vinted.de/items/1?" + strings.Repeat("a", 2000),
		}},
	})
	if len([]rune(message.Title)) > 120 || len([]rune(message.Body)) > 300 || message.URL != "/feed" {
		t.Fatalf("title %d runes, body %d runes, url %q", len([]rune(message.Title)), len([]rune(message.Body)), message.URL)
	}
}

func TestConfiguredExternalAlertsIncludesPushOnlyWithDevices(t *testing.T) {
	monitor := model.Monitor{UserID: "member-1", PushActive: true}
	if configuredExternalAlerts(monitor).any() {
		t.Fatal("push without a subscribed device must not count as a channel")
	}
	monitor.PushDevices = true
	channels := configuredExternalAlerts(monitor)
	if !channels.push || channels.discord || channels.telegram {
		t.Fatalf("channels = %+v", channels)
	}
	request := model.AlertNotificationRequest{}
	channels.applyTo(&request, monitor)
	if request.PushTarget != "member-1" || request.DiscordTarget != "" || request.TelegramTarget != "" {
		t.Fatalf("request = %+v", request)
	}
	monitor.PushActive = false
	monitor.WebhookActive = true
	monitor.DiscordWebhook = sql.NullString{String: "https://discord.test/webhook", Valid: true}
	if channels := configuredExternalAlerts(monitor); channels.push || !channels.discord {
		t.Fatalf("muted push channels = %+v", channels)
	}
	if effectiveExternalAlerts(monitor, false).any() {
		t.Fatal("muted monitor must not alert")
	}
}
