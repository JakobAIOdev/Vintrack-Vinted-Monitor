package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vintrack-worker/internal/model"
)

func TestCheckoutButtonAppearsInBothItemStylesOnlyWithHandoffURL(t *testing.T) {
	t.Setenv("DASHBOARD_URL", "https://dashboard.example.test")
	item := model.Item{URL: "https://www.vinted.de/items/123", CheckoutStartURL: "https://dashboard.example.test/checkout/17/123"}
	for name, build := range map[string]func(model.Item) map[string]interface{}{"compact": compactItemKeyboard, "rich": itemKeyboard} {
		t.Run(name, func(t *testing.T) {
			rows := build(item)["inline_keyboard"].([][]map[string]string)
			if len(rows) != 2 || len(rows[0]) != 1 || rows[0][0]["text"] != "⚡ Oneclick checkout" || rows[0][0]["url"] != item.CheckoutStartURL {
				t.Fatalf("checkout button must have its own first row: %#v", rows)
			}
			if rows[1][0]["text"] != "View on Vinted" || rows[1][0]["url"] != item.URL {
				t.Fatalf("missing Vinted button below checkout: %#v", rows)
			}
			for _, checkoutURL := range []string{"", "javascript:alert(1)", "not-a-url", "http://localhost:3000/checkout/17/123"} {
				withoutCheckout := item
				withoutCheckout.CheckoutStartURL = checkoutURL
				rows := build(withoutCheckout)["inline_keyboard"].([][]map[string]string)
				if len(rows) != 1 || rows[0][0]["text"] != "View on Vinted" {
					t.Fatalf("invalid checkout URL %q changed the regular buttons: %#v", checkoutURL, rows)
				}
				for _, button := range rows[0] {
					if strings.Contains(button["text"], "checkout") {
						t.Fatalf("invalid checkout URL %q got a button: %#v", checkoutURL, button)
					}
				}
			}
		})
	}
}

func TestSendItemAttemptIncludesOneclickButtonAcrossPayloads(t *testing.T) {
	for _, test := range []struct {
		name        string
		style       model.NotificationMessageStyle
		imageURL    string
		rejectPhoto bool
	}{
		{name: "compact", style: model.NotificationMessageStyleCompact, imageURL: "https://example.test/image.jpg"},
		{name: "rich photo", style: model.NotificationMessageStyleRich, imageURL: "https://example.test/image.jpg"},
		{name: "rich text", style: model.NotificationMessageStyleRich},
		{name: "rich photo fallback", style: model.NotificationMessageStyleRich, imageURL: "https://example.test/image.jpg", rejectPhoto: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			item := model.Item{
				ID: 123, MonitorID: 17, Title: "Item", Price: "12 EUR",
				URL: "https://www.vinted.de/items/123", ImageURL: test.imageURL,
				CheckoutStartURL: "https://dashboard.example.test/checkout/17/123",
			}
			var methods []string
			withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.URL.Path)
				var payload struct {
					ReplyMarkup struct {
						Rows [][]map[string]string `json:"inline_keyboard"`
					} `json:"reply_markup"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode payload: %v", err)
					return
				}
				rows := payload.ReplyMarkup.Rows
				if len(rows) != 2 || len(rows[0]) != 1 || rows[0][0]["text"] != "⚡ Oneclick checkout" || rows[0][0]["url"] != item.CheckoutStartURL {
					t.Errorf("missing prominent checkout button: %#v", rows)
				}
				if test.rejectPhoto && r.URL.Path == "/bottest-token/sendPhoto" {
					http.Error(w, "bad photo", http.StatusBadRequest)
					return
				}
				_, _ = w.Write([]byte(`{"ok":true}`))
			})
			result := SendItemAttempt(context.Background(), "-1001", item, "monitor", "server", test.style)
			if !result.Success {
				t.Fatalf("send failed: %#v", result)
			}
			expected := "/bottest-token/sendMessage"
			if test.imageURL != "" && test.style == model.NotificationMessageStyleRich {
				expected = "/bottest-token/sendPhoto"
			}
			if test.rejectPhoto {
				expected += ",/bottest-token/sendMessage"
			}
			if strings.Join(methods, ",") != expected {
				t.Fatalf("unexpected send methods: %v, want %s", methods, expected)
			}
		})
	}
}

func TestSendAttemptReturnsTelegramRetryAfterWithoutSleeping(t *testing.T) {
	withTelegramServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"parameters":{"retry_after":17}}`))
	})
	result := sendAttempt(context.Background(), "sendMessage", map[string]interface{}{
		"chat_id": "1", "text": "test",
	})
	if !result.Retryable || result.ReasonCode != "rate_limited" || result.RetryAfter != 17*time.Second {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestPriceDropTextShowsOldNewAndSavings(t *testing.T) {
	drop := model.PriceDropAlert{
		ItemID:             123,
		Region:             "de",
		Title:              "PS5 <Slim>",
		PreviousPriceMinor: 45000,
		NewPriceMinor:      39999,
		CurrencyCode:       "EUR",
	}
	text := priceDropText(drop, model.NotificationMessageStyleRich)
	for _, expected := range []string{"PS5 &lt;Slim&gt;", "450.00 EUR", "399.99 EUR", "50.01 EUR", "−11.1%", "DE", "123"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("expected %q in %q", expected, text)
		}
	}
}

func TestSendPriceDropIncludesVintedAndDashboardButtons(t *testing.T) {
	var payload map[string]interface{}
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/sendMessage" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	os.Setenv("DASHBOARD_URL", "https://dashboard.example.test")

	result := SendPriceDropAttempt(context.Background(), "-1001", model.PriceDropAlert{
		WatchID:            91,
		ItemID:             123,
		Region:             "de",
		Title:              "PS5",
		URL:                "https://www.vinted.de/items/123-ps5",
		PreviousPriceMinor: 45000,
		NewPriceMinor:      39999,
		CurrencyCode:       "EUR",
		ObservedAt:         time.Unix(1_720_000_000, 0).UTC(),
	}, model.NotificationMessageStyleRich)
	if !result.Success {
		t.Fatalf("price drop send failed: %#v", result)
	}
	keyboard := payload["reply_markup"].(map[string]interface{})
	rows := keyboard["inline_keyboard"].([]interface{})
	buttons := rows[0].([]interface{})
	if len(buttons) != 2 {
		t.Fatalf("expected vinted and price watch buttons, got %d", len(buttons))
	}
	dashboardButton := buttons[1].(map[string]interface{})
	if dashboardButton["url"] != "https://dashboard.example.test/price-watches?watch=91" {
		t.Fatalf("unexpected price watch url: %v", dashboardButton)
	}
}

func TestSendAttemptClassifiesTelegramProviderFailures(t *testing.T) {
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "unavailable") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if strings.Contains(r.URL.Path, "not-found") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"description":"Not Found"}`))
			return
		}
		if strings.Contains(r.URL.Path, "missing-chat") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	transient := sendAttempt(context.Background(), "unavailable", map[string]interface{}{"chat_id": "1"})
	if !transient.Retryable || transient.ReasonCode != "provider_5xx" {
		t.Fatalf("transient result: %#v", transient)
	}
	terminal := sendAttempt(context.Background(), "forbidden", map[string]interface{}{"chat_id": "1"})
	if terminal.Retryable || terminal.ReasonCode != "invalid_destination" {
		t.Fatalf("terminal result: %#v", terminal)
	}
	// A rejected token is permanent. Retrying it burns every attempt and blocks
	// newer alerts for the same chat until they expire.
	authentication := sendAttempt(context.Background(), "not-found", map[string]interface{}{"chat_id": "1"})
	if authentication.Retryable || authentication.ReasonCode != "provider_authentication" {
		t.Fatalf("authentication result: %#v", authentication)
	}
	missingChat := sendAttempt(context.Background(), "missing-chat", map[string]interface{}{"chat_id": "1"})
	if missingChat.Retryable || missingChat.ReasonCode != "invalid_destination" {
		t.Fatalf("missing chat result: %#v", missingChat)
	}
}

func withTelegramServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	oldBaseURL := apiBaseURL
	oldClient := httpClient
	oldRetryBackoff := retryBackoff
	oldToken, hadToken := os.LookupEnv("TELEGRAM_BOT_TOKEN")
	oldDashboardURL, hadDashboardURL := os.LookupEnv("DASHBOARD_URL")

	apiBaseURL = server.URL
	httpClient = server.Client()
	httpClient.Timeout = 2 * time.Second
	retryBackoff = 0
	// The send limiter is process-global. Without a reset, a case that exercises
	// a 429 pauses the bucket for every case that follows it.
	globalLimiter.reset()
	os.Setenv("TELEGRAM_BOT_TOKEN", "test-token")
	os.Unsetenv("DASHBOARD_URL")

	t.Cleanup(func() {
		apiBaseURL = oldBaseURL
		httpClient = oldClient
		retryBackoff = oldRetryBackoff
		globalLimiter.reset()
		if hadToken {
			os.Setenv("TELEGRAM_BOT_TOKEN", oldToken)
		} else {
			os.Unsetenv("TELEGRAM_BOT_TOKEN")
		}
		if hadDashboardURL {
			os.Setenv("DASHBOARD_URL", oldDashboardURL)
		} else {
			os.Unsetenv("DASHBOARD_URL")
		}
	})
}

func TestSendItemUsesPhotoAndEscapesCaption(t *testing.T) {
	var payload map[string]interface{}
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/sendPhoto" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	})

	SendItem("-1001", model.Item{
		ID:        10,
		MonitorID: 7,
		Title:     "Nike <Dunk>",
		Brand:     "A&B",
		Price:     "12 EUR",
		Size:      "42",
		Condition: "New",
		URL:       "https://example.test/item?x=1&y=2",
		ImageURL:  "https://example.test/image.jpg",
	}, "monitor <one>", "server", model.NotificationMessageStyleRich)

	if payload["chat_id"] != "-1001" {
		t.Fatalf("unexpected chat_id: %v", payload["chat_id"])
	}
	if payload["photo"] != "https://example.test/image.jpg" {
		t.Fatalf("unexpected photo: %v", payload["photo"])
	}
	caption, _ := payload["caption"].(string)
	if !strings.Contains(caption, "Nike &lt;Dunk&gt;") {
		t.Fatalf("caption did not escape title: %q", caption)
	}
	if strings.Contains(caption, "A&B") {
		t.Fatalf("caption did not escape brand: %q", caption)
	}
}

func TestSendItemCompactUsesSmallPreviewKeyDetailsAndVintedButton(t *testing.T) {
	var payload map[string]interface{}
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/sendMessage" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	})

	SendItem("-1001", model.Item{
		MonitorID:   7,
		Title:       "Nike <Dunk>",
		Brand:       "Nike",
		Price:       "12 EUR",
		TotalPrice:  "14 EUR",
		Size:        "42",
		Condition:   "New",
		URL:         "https://example.test/item",
		ImageURL:    "https://example.test/image.jpg",
		Location:    "Berlin",
		Rating:      "⭐ 4.9 (120)",
		SellerLogin: "seller",
		SellerURL:   "https://example.test/seller",
	}, "monitor", "server", model.NotificationMessageStyleCompact)

	if _, ok := payload["disable_web_page_preview"]; ok {
		t.Fatalf("compact payload disabled its small image preview: %#v", payload)
	}
	preview := payload["link_preview_options"].(map[string]interface{})
	if preview["url"] != "https://example.test/image.jpg" || preview["prefer_small_media"] != true || preview["show_above_text"] != false {
		t.Fatalf("unexpected compact preview options: %#v", preview)
	}
	text, _ := payload["text"].(string)
	if text != "<b>Nike &lt;Dunk&gt;</b>\n💰 <b>12 EUR (14 EUR)</b>\n🏷️ Nike • 📏 42\n✨ New\n📍 Berlin • ⭐ 4.9 (120)\n📡 <i>monitor</i>" {
		t.Fatalf("unexpected compact text: %q", text)
	}
	for _, excluded := range []string{"seller", "server"} {
		if strings.Contains(text, excluded) {
			t.Fatalf("compact text contained %q: %q", excluded, text)
		}
	}
	keyboard := payload["reply_markup"].(map[string]interface{})
	rows := keyboard["inline_keyboard"].([]interface{})
	buttons := rows[0].([]interface{})
	if len(buttons) != 1 {
		t.Fatalf("expected one compact button, got %d", len(buttons))
	}
	button := buttons[0].(map[string]interface{})
	if button["text"] != "View on Vinted" || button["url"] != "https://example.test/item" {
		t.Fatalf("unexpected compact button: %#v", button)
	}
}

func TestRatingLabelAddsExactlyOneStar(t *testing.T) {
	tests := map[string]string{
		"4.9 (120)":     "⭐ 4.9 (120)",
		"⭐ 4.9 (120)":   "⭐ 4.9 (120)",
		"⭐ ⭐ 4.9 (120)": "⭐ 4.9 (120)",
		"":              "",
	}

	for input, expected := range tests {
		if actual := ratingLabel(input); actual != expected {
			t.Errorf("ratingLabel(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestSendItemCompactSendsTextWithoutInvalidURLButton(t *testing.T) {
	var payload map[string]interface{}
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	})

	SendItem("-1001", model.Item{Title: "Item", Price: "12 EUR", URL: "not-a-url"}, "monitor", "server", model.NotificationMessageStyleCompact)

	if _, ok := payload["reply_markup"]; ok {
		t.Fatalf("compact payload included keyboard for invalid URL: %#v", payload)
	}
	if payload["disable_web_page_preview"] != true {
		t.Fatalf("compact payload without a public image did not disable previews: %#v", payload)
	}
}

func TestSendItemUnknownStyleFallsBackToRich(t *testing.T) {
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/sendPhoto" {
			t.Fatalf("unknown style did not use rich photo payload: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	})

	SendItem("-1001", model.Item{
		Title:    "Item",
		Price:    "12 EUR",
		URL:      "https://example.test/item",
		ImageURL: "https://example.test/image.jpg",
	}, "monitor", "server", model.NotificationMessageStyle("unknown"))
}

func TestSendItemFallsBackToMessageWhenPhotoFails(t *testing.T) {
	var calls []string
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		if r.URL.Path == "/bottest-token/sendPhoto" {
			http.Error(w, "bad photo", http.StatusBadRequest)
			return
		}
		if r.URL.Path != "/bottest-token/sendMessage" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	})

	SendItem("-1001", model.Item{
		MonitorID: 7,
		Title:     "Item",
		Price:     "12 EUR",
		URL:       "https://example.test/item",
		ImageURL:  "https://example.test/image.jpg",
	}, "monitor", "server", model.NotificationMessageStyleRich)

	if len(calls) != 2 {
		t.Fatalf("expected photo plus fallback message, got %v", calls)
	}
}

func TestSendItemRetriesPhotoTimeout(t *testing.T) {
	var calls int32
	var paths []string
	var pathsMu sync.Mutex
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		pathsMu.Lock()
		paths = append(paths, r.URL.Path)
		pathsMu.Unlock()
		if r.URL.Path != "/bottest-token/sendPhoto" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if atomic.AddInt32(&calls, 1) == 1 {
			time.Sleep(50 * time.Millisecond)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	})
	httpClient.Timeout = 10 * time.Millisecond

	SendItem("-1001", model.Item{
		MonitorID: 7,
		Title:     "Item",
		Price:     "12 EUR",
		URL:       "https://example.test/item",
		ImageURL:  "https://example.test/image.jpg",
	}, "monitor", "server", model.NotificationMessageStyleRich)

	pathsMu.Lock()
	gotPaths := append([]string(nil), paths...)
	pathsMu.Unlock()
	if gotCalls := atomic.LoadInt32(&calls); gotCalls != 2 {
		t.Fatalf("expected timeout retry, got %d calls: %v", gotCalls, gotPaths)
	}
}

func TestSafeTelegramRequestErrorRedactsEndpoint(t *testing.T) {
	cause := fmt.Errorf("Post https://api.telegram.org/botsecret-token/sendPhoto: %w", errors.New("unexpected EOF"))
	err := safeTelegramRequestError(cause)
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("safe error exposed token: %q", err.Error())
	}
	if err.Error() != "telegram request failed" {
		t.Fatalf("safe error = %q", err.Error())
	}
}

func TestSendItemSkipsInvalidDashboardButton(t *testing.T) {
	var payload map[string]interface{}
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/sendMessage" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	})

	SendItem("-1001", model.Item{
		MonitorID: 7,
		Title:     "Item",
		Price:     "12 EUR",
		URL:       "https://example.test/item",
	}, "monitor", "server", model.NotificationMessageStyleRich)

	keyboard := payload["reply_markup"].(map[string]interface{})
	rows := keyboard["inline_keyboard"].([]interface{})
	buttons := rows[0].([]interface{})
	if len(buttons) != 1 {
		t.Fatalf("expected only vinted button when dashboard URL is local, got %d", len(buttons))
	}
	button := buttons[0].(map[string]interface{})
	if button["text"] != "View on Vinted" {
		t.Fatalf("unexpected button: %v", button)
	}
}

func TestSendItemIncludesPublicDashboardButton(t *testing.T) {
	var payload map[string]interface{}
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/sendMessage" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	})
	os.Setenv("DASHBOARD_URL", "https://dashboard.example.test")

	SendItem("-1001", model.Item{
		MonitorID: 7,
		Title:     "Item",
		Price:     "12 EUR",
		URL:       "https://example.test/item",
	}, "monitor", "server", model.NotificationMessageStyleRich)

	keyboard := payload["reply_markup"].(map[string]interface{})
	rows := keyboard["inline_keyboard"].([]interface{})
	buttons := rows[0].([]interface{})
	if len(buttons) != 2 {
		t.Fatalf("expected vinted and dashboard buttons, got %d", len(buttons))
	}
	button := buttons[1].(map[string]interface{})
	if button["url"] != "https://dashboard.example.test/monitors/7" {
		t.Fatalf("unexpected dashboard url: %v", button)
	}
}

func TestSendRetriesTelegramRateLimit(t *testing.T) {
	var calls int32
	withTelegramServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/sendMessage" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"ok":false,"parameters":{"retry_after":0}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	})

	SendStartup("-1001", "monitor")

	if calls != 2 {
		t.Fatalf("expected retry after 429, got %d calls", calls)
	}
}

func TestItemTextsShowMarketPriceAndRiskHints(t *testing.T) {
	item := model.Item{
		Title: "Nike Dunk", Price: "34.00 EUR", PriceMinor: 3400, Currency: "EUR",
		MarketEstimate: &model.MarketEstimate{MedianMinor: 5000, P25Minor: 4200, P75Minor: 6000, SampleSize: 24, Confidence: "high"},
		RiskSignals:    []string{model.RiskSignalFarBelowMarket},
	}
	compact := compactItemText(item, "")
	if !strings.Contains(compact, "📊 Check first: 32% below market (median 50 EUR)") || !strings.Contains(compact, "⚠️ Price far below comparable listings") {
		t.Fatalf("compact text = %q", compact)
	}
	caption := itemCaption(item, "monitor", "server")
	if !strings.Contains(caption, "📊 Check first: 32% below market · comparable listings usually ask 42 EUR–60 EUR, median 50 EUR") || !strings.Contains(caption, "not a verdict") {
		t.Fatalf("caption = %q", caption)
	}
	if text := compactItemText(model.Item{Title: "Plain"}, ""); strings.Contains(text, "📊") || strings.Contains(text, "⚠️") {
		t.Fatalf("plain item text = %q", text)
	}
}
