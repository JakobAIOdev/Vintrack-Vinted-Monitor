package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"vintrack-worker/internal/model"
	"vintrack-worker/internal/webpush"
)

// pushMessage is what the service worker turns into a notification.
type pushMessage struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	URL   string `json:"url,omitempty"`
	Image string `json:"image,omitempty"`
	Tag   string `json:"tag,omitempty"`
}

func logWebPushConfiguration() {
	vapid, err := webpush.Default()
	switch {
	case err != nil:
		log.Printf("[push] web push is misconfigured, app push alerts will fail: %v", err)
	case vapid == nil:
		log.Printf("[push] VAPID_PRIVATE_KEY is not set; app push alerts are disabled")
	default:
		log.Printf("[push] web push enabled")
	}
}

func (e *Engine) sendPushDelivery(ctx context.Context, delivery model.AlertDelivery) model.AlertDeliveryResult {
	vapid, err := webpush.Default()
	if err != nil {
		return model.AlertDeliveryResult{ReasonCode: "provider_rejected", Detail: "web push is misconfigured: " + err.Error()}
	}
	if vapid == nil {
		return model.AlertDeliveryResult{ReasonCode: "provider_rejected", Detail: "web push is not configured: set VAPID_PRIVATE_KEY"}
	}
	payload, err := json.Marshal(pushMessageFor(delivery))
	if err != nil {
		return model.AlertDeliveryResult{ReasonCode: "provider_rejected", Detail: "push payload could not be encoded"}
	}
	subscriptions, err := e.db.ListPushSubscriptions(ctx, delivery.UserID)
	if err != nil {
		return model.AlertDeliveryResult{Retryable: true, ReasonCode: "provider_unavailable", Detail: "push devices could not be loaded"}
	}

	ttl := time.Until(delivery.ExpiresAt)
	if ttl > time.Hour {
		ttl = time.Hour
	}
	urgency := "normal"
	if delivery.Kind == "item_match" || delivery.Kind == "price_drop" || delivery.Kind == "push_test" {
		urgency = "high"
	}

	return deliverPush(ctx, subscriptions, func(ctx context.Context, subscription webpush.Subscription) webpush.Result {
		return webpush.Send(ctx, vapid, subscription, payload, ttl, urgency)
	}, pushDeviceStore{engine: e})
}

type pushDeviceStore struct{ engine *Engine }

func (s pushDeviceStore) removeGone(ctx context.Context, gone []webpush.Subscription) {
	if err := s.engine.db.DeletePushSubscriptions(ctx, gone); err != nil {
		log.Printf("remove expired push devices: %v", err)
	}
}

func (s pushDeviceStore) markSent(ctx context.Context, ids []int64) {
	if err := s.engine.db.MarkPushSubscriptionsSent(ctx, ids); err != nil {
		log.Printf("mark push devices sent: %v", err)
	}
}

type pushDevices interface {
	removeGone(context.Context, []webpush.Subscription)
	markSent(context.Context, []int64)
}

// deliverPush sends one message to every device of a member. One accepted
// device completes the delivery: retrying would notify that device twice.
func deliverPush(
	ctx context.Context,
	subscriptions []webpush.Subscription,
	send func(context.Context, webpush.Subscription) webpush.Result,
	devices pushDevices,
) model.AlertDeliveryResult {
	if len(subscriptions) == 0 {
		return model.AlertDeliveryResult{ReasonCode: "invalid_destination", Detail: "no push devices are subscribed"}
	}
	var (
		sent       []int64
		gone       []webpush.Subscription
		retryable  bool
		retryAfter time.Duration
		lastDetail string
		lastStatus int
	)
	for _, subscription := range subscriptions {
		if ctx.Err() != nil {
			retryable = true
			lastDetail = "push attempt ran out of time"
			break
		}
		result := send(ctx, subscription)
		switch {
		case result.Success:
			sent = append(sent, subscription.ID)
		case result.Gone:
			gone = append(gone, subscription)
			lastDetail = result.Detail
			lastStatus = result.Status
		default:
			if result.Retryable {
				retryable = true
				retryAfter = max(retryAfter, result.RetryAfter)
			}
			lastDetail = result.Detail
			lastStatus = result.Status
		}
	}

	// Bookkeeping must not depend on the attempt's remaining time.
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	devices.removeGone(cleanupCtx, gone)
	if len(sent) > 0 {
		devices.markSent(cleanupCtx, sent)
		return model.AlertDeliveryResult{Success: true, HTTPStatus: 201}
	}
	if retryable {
		return model.AlertDeliveryResult{
			Retryable: true, ReasonCode: "provider_unavailable", Detail: lastDetail,
			RetryAfter: retryAfter, HTTPStatus: lastStatus,
		}
	}
	if len(gone) == len(subscriptions) {
		return model.AlertDeliveryResult{
			ReasonCode: "invalid_destination", HTTPStatus: lastStatus,
			Detail: "every push device has unsubscribed: " + lastDetail,
		}
	}
	return model.AlertDeliveryResult{ReasonCode: "provider_rejected", Detail: lastDetail, HTTPStatus: lastStatus}
}

func pushMessageFor(delivery model.AlertDelivery) pushMessage {
	payload := delivery.Payload
	switch {
	case payload.Item != nil:
		item := payload.Item
		details := make([]string, 0, 6)
		for _, part := range []string{firstNonEmpty(item.TotalPrice, item.Price), item.Size, item.Brand} {
			if part = strings.TrimSpace(part); part != "" {
				details = append(details, part)
			}
		}
		if market := model.MarketHeadline(*item); market != "" {
			details = append(details, market)
		}
		if len(item.RiskSignals) > 0 {
			details = append(details, "⚠️ "+model.RiskSignalLabel(item.RiskSignals[0]))
		}
		if name := strings.TrimSpace(payload.MonitorName); name != "" {
			details = append(details, name)
		}
		return boundPushMessage(pushMessage{
			Title: firstNonEmpty(item.Title, "New listing"),
			Body:  strings.Join(details, " · "),
			URL:   listingURL(item.URL),
			Image: httpsURL(item.ImageURL),
			Tag:   fmt.Sprintf("item-%d", item.ID),
		})
	case payload.PriceDrop != nil:
		drop := payload.PriceDrop
		return boundPushMessage(pushMessage{
			Title: "Price drop: " + firstNonEmpty(drop.Title, "watched item"),
			Body: fmt.Sprintf("%s → %s",
				formatPushPrice(drop.PreviousPriceMinor, drop.CurrencyCode),
				formatPushPrice(drop.NewPriceMinor, drop.CurrencyCode)),
			URL:   listingURL(drop.URL),
			Image: httpsURL(drop.ImageURL),
			Tag:   fmt.Sprintf("price-watch-%d", drop.WatchID),
		})
	}
	target := "/dashboard"
	switch {
	case delivery.PriceWatchID > 0:
		target = "/price-watches"
	case delivery.Kind == "push_test":
		target = "/feed"
	}
	return boundPushMessage(pushMessage{
		Title: firstNonEmpty(payload.Title, "Vintrack"),
		Body:  payload.Message,
		URL:   target,
		Tag:   delivery.Kind,
	})
}

// listingURL keeps links to Vinted listings and falls back to the live feed:
// the service worker opens only this instance or a Vinted page.
func listingURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || !model.IsRegionDomain(parsed.Hostname()) {
		return "/feed"
	}
	return parsed.String()
}

func httpsURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return ""
	}
	return parsed.String()
}

func formatPushPrice(minor int64, currency string) string {
	if minor < 0 {
		minor = 0
	}
	return fmt.Sprintf("%d.%02d %s", minor/100, minor%100, strings.ToUpper(strings.TrimSpace(currency)))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

// boundPushMessage keeps the encrypted payload within what push services
// accept, dropping the optional image link before shortening text.
func boundPushMessage(message pushMessage) pushMessage {
	message.Title = truncateRunes(message.Title, 120)
	message.Body = truncateRunes(message.Body, 300)
	if len(message.URL) > 1000 {
		message.URL = "/feed"
	}
	if len(message.Image) > 1000 {
		message.Image = ""
	}
	return message
}
