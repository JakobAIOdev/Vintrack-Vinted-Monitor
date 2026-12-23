package scraper

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"time"

	"vintrack-worker/internal/discord"
	"vintrack-worker/internal/model"
	"vintrack-worker/internal/publicurl"
	"vintrack-worker/internal/telegram"
)

const maximumAlertDeliveryAttempts = 8

func (e *Engine) alertDeliveryListener() {
	defer e.jobsWG.Done()
	e.db.ListenForAlertDeliveries(e.jobsCtx, e.alertDeliveryWake)
}

func (e *Engine) alertDeliveryWorker() {
	defer e.jobsWG.Done()
	for {
		select {
		case <-e.jobsCtx.Done():
			return
		case delivery := <-e.claimedAlertDeliveries:
			err := e.processAlertDelivery(e.jobsCtx, delivery)
			e.alertDeliveryInFlight.Add(-1)
			if err != nil {
				log.Printf("alert dispatcher delivery %d (%s): %v", delivery.ID, delivery.Channel, err)
			}
			select {
			case e.alertDeliveryWake <- struct{}{}:
			default:
			}
		}
	}
}

func (e *Engine) alertDeliveryCoordinator() {
	defer e.jobsWG.Done()
	fallback := time.NewTicker(2 * time.Second)
	defer fallback.Stop()
	wake := true
	for {
		if wake {
			wake = false
			for {
				// Claim against worker capacity, not buffer capacity: the lease
				// clock starts at claim time, so anything claimed beyond what the
				// workers can begin shortly is at risk of being recovered and sent
				// a second time.
				capacity := e.alertDeliveryMaxFlight - int(e.alertDeliveryInFlight.Load())
				if capacity <= 0 {
					break
				}
				batchSize := min(capacity, 16)
				claimToken, err := newAlertClaimToken()
				if err != nil {
					log.Printf("alert claim token: %v", err)
					break
				}
				claimCtx, cancel := context.WithTimeout(e.jobsCtx, 2*time.Second)
				deliveries, err := e.db.ClaimAlertDeliveries(claimCtx, claimToken, batchSize)
				cancel()
				if err != nil {
					log.Printf("alert batch claim: %v", err)
					break
				}
				for _, delivery := range deliveries {
					e.alertDeliveryInFlight.Add(1)
					select {
					case e.claimedAlertDeliveries <- delivery:
					case <-e.jobsCtx.Done():
						e.alertDeliveryInFlight.Add(-1)
						return
					}
				}
				if len(deliveries) < batchSize {
					break
				}
			}
		}
		select {
		case <-e.jobsCtx.Done():
			return
		case <-e.alertDeliveryWake:
			wake = true
		case <-fallback.C:
			wake = true
		}
	}
}

func (e *Engine) alertDeliveryLeaseRecovery() {
	defer e.jobsWG.Done()
	e.runAlertMaintenance(10*time.Second, "recover alert delivery leases", func(ctx context.Context) error {
		_, err := e.db.RecoverExpiredAlertDeliveryLeases(ctx)
		return err
	})
}

func (e *Engine) alertDeliveryExpiry() {
	defer e.jobsWG.Done()
	e.runAlertMaintenance(15*time.Second, "expire alert deliveries", e.db.ExpireAlertDeliveries)
}

func (e *Engine) alertDeliveryHeartbeat() {
	defer e.jobsWG.Done()
	e.runAlertMaintenance(10*time.Second, "alert dispatcher heartbeat", func(ctx context.Context) error {
		return e.db.SetSettingValueContext(ctx, "alert_dispatcher_heartbeat", time.Now().UTC().Format(time.RFC3339Nano))
	})
}

func (e *Engine) runAlertMaintenance(interval time.Duration, label string, run func(context.Context) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(e.jobsCtx, 3*time.Second)
		err := run(ctx)
		cancel()
		if err != nil {
			log.Printf("%s: %v", label, err)
		}
		select {
		case <-e.jobsCtx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (e *Engine) processAlertDelivery(ctx context.Context, delivery model.AlertDelivery) error {
	allowed, accessErr := e.db.AlertDeliveryAllowed(ctx, delivery)
	if accessErr != nil {
		return accessErr
	}
	if !allowed {
		_, err := e.db.CancelAlertDelivery(ctx, delivery, "member_access_denied", "delivery claim or member access revoked")
		return err
	}
	if !delivery.NotificationsEnabled || !delivery.ChannelEnabled {
		_, err := e.db.CancelAlertDelivery(ctx, delivery, "notifications_disabled", "notification target is disabled")
		return err
	}
	if delivery.Destination == "" {
		_, err := e.db.CancelAlertDelivery(ctx, delivery, "invalid_destination", "notification target is missing")
		return err
	}
	if delivery.CurrentFingerprint != delivery.DestinationFingerprint {
		_, err := e.db.CancelAlertDelivery(ctx, delivery, "destination_changed", "notification target changed after enqueue")
		return err
	}
	if time.Now().After(delivery.ExpiresAt) {
		_, err := e.db.FailAlertDelivery(ctx, delivery, "expired", "delivery expired before provider accepted it")
		return err
	}

	attemptTimeout := 8 * time.Second
	if delivery.Channel == "telegram" {
		attemptTimeout = 10 * time.Second
	}
	// A worker slot and its claim lease must never outlive the point where the
	// notification is still deliverable. The old 25s telegram budget allowed a
	// single destination to consume most of a two-minute deadline in one attempt.
	if remaining := time.Until(delivery.ExpiresAt); remaining < attemptTimeout {
		attemptTimeout = remaining
	}
	if attemptTimeout < 750*time.Millisecond {
		_, err := e.db.FailAlertDelivery(ctx, delivery, "expired", "delivery expired before provider accepted it")
		return err
	}
	attemptCtx, cancelAttempt := context.WithTimeout(ctx, attemptTimeout)
	var result model.AlertDeliveryResult
	if delivery.Channel == "push" {
		result = e.sendPushDelivery(attemptCtx, delivery)
	} else {
		result = sendAlertDeliveryAttempt(attemptCtx, delivery)
	}
	cancelAttempt()
	if result.Success {
		completed, err := e.db.CompleteAlertDelivery(ctx, delivery)
		if err == nil && completed && result.RetryAfter > 0 {
			until := time.Now().Add(result.RetryAfter + alertRetryJitter(delivery))
			_ = e.db.DeferAlertDestination(ctx, delivery.Channel, delivery.DestinationFingerprint, until, false)
		}
		return err
	}

	if result.Retryable && delivery.AttemptCount < maximumAlertDeliveryAttempts {
		delay := result.RetryAfter
		if delay <= 0 {
			delay = alertExponentialBackoff(delivery.AttemptCount)
		}
		// Claiming is ordered per destination, so a backoff also stalls every
		// newer alert queued for the same webhook or chat. Beyond a few seconds
		// that guarantees the ones behind it miss the deadline, which is a worse
		// outcome than retrying this one sooner.
		if delivery.Kind == "item_match" && delay > 5*time.Second {
			delay = 5 * time.Second
		}
		nextAttempt := time.Now().Add(delay + alertRetryJitter(delivery))
		if nextAttempt.Before(delivery.ExpiresAt) {
			if result.GlobalRateLimit {
				_ = e.db.DeferAlertDestination(ctx, delivery.Channel, delivery.DestinationFingerprint, nextAttempt, true)
			}
			_, err := e.db.RetryAlertDelivery(ctx, delivery, result.ReasonCode, result.Detail, nextAttempt)
			return err
		}
	}

	reason := result.ReasonCode
	if reason == "" {
		reason = "provider_rejected"
	}
	detail := result.Detail
	if result.Retryable && delivery.AttemptCount >= maximumAlertDeliveryAttempts {
		detail = "maximum delivery attempts reached: " + detail
	}
	recorded, err := e.db.FailAlertDelivery(ctx, delivery, reason, detail)
	if err == nil && recorded && reason == "invalid_destination" {
		e.disableDeadAlertDestination(ctx, delivery)
	}
	return err
}

// The delivery itself is already settled, so a failure here is only logged; the
// next rejected alert tries again.
func (e *Engine) disableDeadAlertDestination(ctx context.Context, delivery model.AlertDelivery) {
	disabled, err := e.db.DisableDeadAlertDestination(ctx, delivery)
	if err != nil {
		log.Printf("disable dead %s destination: %v", delivery.Channel, err)
		return
	}
	if disabled > 0 {
		log.Printf("%s destination no longer exists; channel switched off on %d monitors and price watches", delivery.Channel, disabled)
	}
}

func sendAlertDeliveryAttempt(ctx context.Context, delivery model.AlertDelivery) model.AlertDeliveryResult {
	payload := delivery.Payload
	if payload.PriceDrop != nil {
		if delivery.Channel == "discord" {
			return discord.SendPriceDropAttempt(ctx, delivery.Destination, *payload.PriceDrop, payload.DiscordStyle)
		}
		return telegram.SendPriceDropAttempt(ctx, delivery.Destination, *payload.PriceDrop, payload.TelegramStyle)
	}
	if payload.Item != nil {
		item := checkoutAlertItem(delivery)
		if delivery.Channel == "discord" {
			return discord.SendWebhookAttempt(ctx, delivery.Destination, item, payload.MonitorName, payload.ProxySource, payload.DiscordStyle)
		}
		return telegram.SendItemAttempt(ctx, delivery.Destination, item, payload.MonitorName, payload.ProxySource, payload.TelegramStyle)
	}
	if delivery.Channel == "discord" {
		return discord.SendStatusAttempt(ctx, delivery.Destination, payload.Title, payload.Message)
	}
	return telegram.SendStatusAttempt(ctx, delivery.Destination, payload.Title, payload.Message)
}

func checkoutAlertItem(delivery model.AlertDelivery) model.Item {
	item := *delivery.Payload.Item
	// Resolve eligibility at delivery time, not from an old outbox snapshot.
	// The URL carries only item/monitor IDs; the receiving page reauthorizes
	// its signed-in member and never starts checkout from a GET/link preview.
	item.CheckoutStartURL = ""
	if delivery.CheckoutEnabled && delivery.MonitorID > 0 && item.ID > 0 {
		item.CheckoutStartURL = publicurl.Link(fmt.Sprintf("/checkout/%d/%d", delivery.MonitorID, item.ID))
	}
	return item
}

func alertExponentialBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 6 {
		attempt = 6
	}
	return time.Duration(1<<(attempt-1)) * time.Second
}

func alertRetryJitter(delivery model.AlertDelivery) time.Duration {
	value := (delivery.ID + int64(delivery.AttemptCount*53)) % 401
	return time.Duration(100+value) * time.Millisecond
}

func newAlertClaimToken() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}
