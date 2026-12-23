package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"vintrack-worker/internal/model"

	"github.com/lib/pq"
)

const (
	alertDeliveryLeaseDuration = 60 * time.Second
	alertPruneBatchSize        = 10_000
	alertPruneMaximumBatches   = 20
	deadDestinationRejections  = 5
	deadDestinationMinimumAge  = 30 * time.Minute
)

func AlertDestinationFingerprint(channel string, destination string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(channel)) + "\x00" + strings.TrimSpace(destination)))
	return hex.EncodeToString(sum[:])
}

func (s *Store) EnqueueAlertNotification(ctx context.Context, request model.AlertNotificationRequest) (bool, error) {
	if request.Kind == "" || request.IdempotencyKey == "" || request.ExpiresAt.IsZero() {
		return false, errors.New("invalid alert notification request")
	}

	tx, err := s.alertPool().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	created, err := enqueueAlertNotificationTx(ctx, tx, request)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return created, nil
}

func enqueueAlertNotificationTx(ctx context.Context, tx *sql.Tx, request model.AlertNotificationRequest) (bool, error) {
	if request.UserID != "" {
		var allowed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM "User" WHERE id = $1 AND banned_at IS NULL)`, request.UserID).Scan(&allowed); err != nil {
			return false, err
		}
		if !allowed {
			return false, nil
		}
	}
	payload, err := json.Marshal(request.Payload)
	if err != nil {
		return false, fmt.Errorf("marshal alert payload: %w", err)
	}

	if request.DedupeUserItem && request.UserID != "" && request.ItemID > 0 {
		// The claim starts provisional and is promoted to its full lifetime only
		// once a delivery actually succeeds (see promoteAlertDedupeClaimTx).
		//
		// It used to be written with a 30-day expiry before the first attempt.
		// Because it is scoped to the user rather than the monitor, any alert
		// that then expired or was cancelled left a claim behind that suppressed
		// that item across every one of that member's monitors for a month.
		//
		// Expiring claims are reclaimed in the same statement, which also closes
		// the race the previous separate DELETE left open.
		var claimed bool
		err := tx.QueryRowContext(ctx, `
			INSERT INTO alert_dedupe_claims (user_id, item_id, expires_at)
			VALUES ($1, $2, NOW() + INTERVAL '15 minutes')
			ON CONFLICT (user_id, item_id) DO UPDATE
			SET expires_at = EXCLUDED.expires_at, claimed_at = NOW()
			WHERE alert_dedupe_claims.expires_at <= NOW()
			RETURNING TRUE`, request.UserID, request.ItemID).Scan(&claimed)
		if err == sql.ErrNoRows {
			if err := insertAlertEventTx(ctx, tx, model.AlertEvent{
				UserID: request.UserID, MonitorID: request.MonitorID, PriceWatchID: request.PriceWatchID, ItemID: request.ItemID,
				Channel: "all", Status: "deduplicated", NotificationKind: request.Kind,
				ReasonCode: "duplicate_user_item_alert", FailureReason: "duplicate_user_item_alert",
			}); err != nil {
				return false, err
			}
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}

	var notificationID int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO alert_notifications (
			user_id, monitor_id, price_watch_id, item_id, kind, payload_version, payload,
			idempotency_key, expires_at
		)
		VALUES (NULLIF($1, ''), NULLIF($2, 0), NULLIF($3, 0::bigint), NULLIF($4, 0::bigint), $5, $6, $7::jsonb, $8, $9)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING id`,
		request.UserID, request.MonitorID, request.PriceWatchID, request.ItemID, request.Kind,
		request.Payload.Version, string(payload), request.IdempotencyKey, request.ExpiresAt.UTC(),
	).Scan(&notificationID)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	type target struct{ channel, value string }
	targets := []target{{"discord", request.DiscordTarget}, {"telegram", request.TelegramTarget}, {"push", request.PushTarget}}
	deliveryCount := 0
	for _, destination := range targets {
		if strings.TrimSpace(destination.value) == "" {
			continue
		}
		fingerprint := AlertDestinationFingerprint(destination.channel, destination.value)
		var deliveryID int64
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO alert_deliveries (
				notification_id, channel, destination_fingerprint
			)
			VALUES ($1, $2, $3)
			ON CONFLICT (notification_id, channel) DO NOTHING
			RETURNING id`, notificationID, destination.channel, fingerprint).Scan(&deliveryID); err != nil {
			if err == sql.ErrNoRows {
				continue
			}
			return false, err
		}
		if err := insertAlertEventTx(ctx, tx, model.AlertEvent{
			UserID: request.UserID, MonitorID: request.MonitorID, PriceWatchID: request.PriceWatchID, ItemID: request.ItemID,
			NotificationID: notificationID, DeliveryID: deliveryID,
			Channel: destination.channel, Status: "queued", NotificationKind: request.Kind,
		}); err != nil {
			return false, err
		}
		deliveryCount++
	}

	if deliveryCount == 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM alert_notifications WHERE id = $1`, notificationID); err != nil {
			return false, err
		}
	}
	return deliveryCount > 0, nil
}

// A queued in-memory claim may have been revoked since the batch was read.
func (s *Store) AlertDeliveryAllowed(ctx context.Context, delivery model.AlertDelivery) (bool, error) {
	var allowed bool
	err := s.alertPool().QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM alert_deliveries delivery
			JOIN alert_notifications notification ON notification.id = delivery.notification_id
			LEFT JOIN "User" member ON member.id = notification.user_id
			WHERE delivery.id = $1 AND delivery.claim_token = $2 AND delivery.status = 'processing'
			  AND (notification.user_id IS NULL OR (member.id IS NOT NULL AND member.banned_at IS NULL))
		)`, delivery.ID, delivery.ClaimToken).Scan(&allowed)
	return allowed, err
}

func (s *Store) ClaimAlertDelivery(ctx context.Context, claimToken string) (*model.AlertDelivery, error) {
	deliveries, err := s.ClaimAlertDeliveries(ctx, claimToken, 1)
	if err != nil || len(deliveries) == 0 {
		return nil, err
	}
	return &deliveries[0], nil
}

func (s *Store) ClaimAlertDeliveries(ctx context.Context, claimToken string, limit int) ([]model.AlertDelivery, error) {
	if claimToken == "" {
		return nil, errors.New("empty alert delivery claim token")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 100 {
		limit = 100
	}

	rows, err := s.alertPool().QueryContext(ctx, `
		WITH candidate AS (
			SELECT d.id
			FROM alert_deliveries d
			JOIN alert_notifications n ON n.id = d.notification_id
			WHERE d.status IN ('pending', 'retrying')
			  AND d.next_attempt_at <= NOW()
			  AND n.expires_at > NOW()
			  AND NOT EXISTS (
				SELECT 1
				FROM alert_deliveries active
				WHERE active.destination_fingerprint = d.destination_fingerprint
				  AND active.id <> d.id
				  AND active.status = 'processing'
				  AND active.lease_until > NOW()
			  )
			  AND NOT EXISTS (
				SELECT 1
				FROM alert_deliveries older
				JOIN alert_notifications older_n ON older_n.id = older.notification_id
				WHERE older.destination_fingerprint = d.destination_fingerprint
				  AND older_n.expires_at > NOW()
				  AND (
					CASE WHEN older_n.kind = 'item_match' THEN 0 ELSE 1 END,
					older.created_at,
					older.id
				  ) < (
					CASE WHEN n.kind = 'item_match' THEN 0 ELSE 1 END,
					d.created_at,
					d.id
				  )
				  AND older.status IN ('pending', 'processing', 'retrying')
			  )
			ORDER BY
				CASE WHEN n.kind = 'item_match' THEN 0 ELSE 1 END,
				d.next_attempt_at,
				d.created_at,
				d.id
			LIMIT $3
			FOR UPDATE OF d SKIP LOCKED
		), claimed AS (
			UPDATE alert_deliveries d
			SET status = 'processing',
				attempt_count = attempt_count + 1,
				claim_token = $1,
				lease_until = NOW() + $2::interval,
				updated_at = NOW()
			FROM candidate
			WHERE d.id = candidate.id
			RETURNING d.*
		)
		SELECT
			claimed.id, claimed.notification_id, COALESCE(n.user_id, ''),
			COALESCE(n.monitor_id, 0), COALESCE(n.price_watch_id, 0), COALESCE(n.item_id, 0), n.kind,
			n.payload, n.expires_at, claimed.channel,
			CASE claimed.channel
				WHEN 'discord' THEN CASE
					WHEN n.price_watch_id IS NOT NULL THEN COALESCE(pw.discord_webhook, '')
					ELSE COALESCE(m.discord_webhook, '')
				END
				WHEN 'telegram' THEN COALESCE(tc.chat_id, '')
				WHEN 'push' THEN CASE
					WHEN EXISTS (SELECT 1 FROM push_subscriptions ps WHERE ps."userId" = n.user_id)
						THEN COALESCE(n.user_id, '')
					ELSE ''
				END
				ELSE ''
			END AS destination,
			claimed.destination_fingerprint, claimed.attempt_count, claimed.claim_token,
			CASE
				-- A device test belongs to no monitor or Price Watch.
				WHEN n.kind = 'push_test' THEN TRUE
				WHEN n.price_watch_id IS NOT NULL THEN COALESCE(pw.notifications_enabled, FALSE)
				ELSE COALESCE(m.notifications_enabled, FALSE)
			END,
			CASE claimed.channel
				WHEN 'discord' THEN CASE
					WHEN n.price_watch_id IS NOT NULL THEN COALESCE(pw.webhook_active, FALSE)
					ELSE COALESCE(m.webhook_active, FALSE)
				END
				WHEN 'telegram' THEN CASE
					WHEN n.price_watch_id IS NOT NULL THEN COALESCE(pw.telegram_active, FALSE)
					ELSE COALESCE(m.telegram_active, FALSE)
				END
				WHEN 'push' THEN CASE
					WHEN n.kind = 'push_test' THEN TRUE
					WHEN n.price_watch_id IS NOT NULL THEN COALESCE(pw.push_active, FALSE)
					ELSE COALESCE(m.push_active, FALSE)
				END
				ELSE FALSE
			END AS channel_enabled,
			COALESCE(member.checkout_enabled AND vs.vinted_user_id > 0 AND cp.enabled AND ap.enabled AND
				CASE member.role
					WHEN 'free' THEN cp.free_enabled AND ap.free_enabled
					WHEN 'premium' THEN cp.premium_enabled AND ap.premium_enabled
					WHEN 'admin' THEN cp.admin_enabled AND ap.admin_enabled
					ELSE FALSE
				END, FALSE) AS checkout_enabled
		FROM claimed
		JOIN alert_notifications n ON n.id = claimed.notification_id
		LEFT JOIN monitors m ON m.id = n.monitor_id
		LEFT JOIN price_watches pw ON pw.id = n.price_watch_id
		LEFT JOIN telegram_connections tc ON tc."userId" = n.user_id
		LEFT JOIN "User" member ON member.id = n.user_id
		LEFT JOIN vinted_sessions vs ON vs.user_id = n.user_id
		LEFT JOIN feature_policies cp ON cp.feature = 'checkout_links'
		LEFT JOIN feature_policies ap ON ap.feature = 'vinted_account'`,
		claimToken, fmt.Sprintf("%d seconds", int(alertDeliveryLeaseDuration.Seconds())), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	deliveries := make([]model.AlertDelivery, 0, limit)
	for rows.Next() {
		var delivery model.AlertDelivery
		var payload []byte
		if err := rows.Scan(
			&delivery.ID, &delivery.NotificationID, &delivery.UserID,
			&delivery.MonitorID, &delivery.PriceWatchID, &delivery.ItemID, &delivery.Kind,
			&payload, &delivery.ExpiresAt, &delivery.Channel, &delivery.Destination,
			&delivery.DestinationFingerprint, &delivery.AttemptCount, &delivery.ClaimToken,
			&delivery.NotificationsEnabled, &delivery.ChannelEnabled, &delivery.CheckoutEnabled,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &delivery.Payload); err != nil {
			return nil, fmt.Errorf("decode alert notification %d: %w", delivery.NotificationID, err)
		}
		delivery.CurrentFingerprint = AlertDestinationFingerprint(delivery.Channel, delivery.Destination)
		deliveries = append(deliveries, delivery)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return deliveries, nil
}

func (s *Store) RecoverExpiredAlertDeliveryLeases(ctx context.Context) (int64, error) {
	result, err := s.alertPool().ExecContext(ctx, `
		WITH expired AS (
			SELECT id
			FROM alert_deliveries
			WHERE status = 'processing' AND lease_until <= NOW()
			ORDER BY lease_until, id
			LIMIT 1000
			FOR UPDATE SKIP LOCKED
		)
		UPDATE alert_deliveries d
		SET status = 'retrying', claim_token = NULL, lease_until = NULL,
			next_attempt_at = LEAST(next_attempt_at, NOW()), updated_at = NOW()
		FROM expired
		WHERE d.id = expired.id`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) CompleteAlertDelivery(ctx context.Context, delivery model.AlertDelivery) (bool, error) {
	return s.finishAlertDelivery(ctx, delivery, "sent", "", "")
}

func (s *Store) FailAlertDelivery(ctx context.Context, delivery model.AlertDelivery, reasonCode string, detail string) (bool, error) {
	return s.finishAlertDelivery(ctx, delivery, "failed", reasonCode, detail)
}

func (s *Store) CancelAlertDelivery(ctx context.Context, delivery model.AlertDelivery, reasonCode string, detail string) (bool, error) {
	return s.finishAlertDelivery(ctx, delivery, "cancelled", reasonCode, detail)
}

func (s *Store) finishAlertDelivery(
	ctx context.Context,
	delivery model.AlertDelivery,
	status string,
	reasonCode string,
	detail string,
) (bool, error) {
	detail = boundedAlertDetail(detail)
	tx, err := s.alertPool().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx, `
		UPDATE alert_deliveries
		SET status = $3, last_reason_code = NULLIF($4, ''),
			last_error_detail = NULLIF($5, ''), completed_at = NOW(),
			lease_until = NULL, claim_token = NULL, updated_at = NOW()
		WHERE id = $1 AND claim_token = $2 AND status = 'processing'`,
		delivery.ID, delivery.ClaimToken, status, reasonCode, detail,
	)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		// The 60 second lease expired while the provider call was in flight and
		// the recovery sweep released the row, so this outcome cannot be
		// recorded and the message will be sent again. Silently returning here
		// made duplicate notifications untraceable.
		log.Printf(
			"alert delivery %d (%s) lost its lease before completion with outcome %q; it may be delivered twice",
			delivery.ID, delivery.Channel, status,
		)
		if err := insertAlertEventTx(ctx, tx, model.AlertEvent{
			UserID: delivery.UserID, MonitorID: delivery.MonitorID, PriceWatchID: delivery.PriceWatchID, ItemID: delivery.ItemID,
			NotificationID: delivery.NotificationID, DeliveryID: delivery.ID,
			Channel: delivery.Channel, Status: "failed", NotificationKind: delivery.Kind,
			ReasonCode: "lease_lost", AttemptNumber: delivery.AttemptCount,
			FailureReason: "lease expired after the provider call; message may be duplicated",
		}); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}

	if err := insertAlertEventTx(ctx, tx, model.AlertEvent{
		UserID: delivery.UserID, MonitorID: delivery.MonitorID, PriceWatchID: delivery.PriceWatchID, ItemID: delivery.ItemID,
		NotificationID: delivery.NotificationID, DeliveryID: delivery.ID,
		Channel: delivery.Channel, Status: status, NotificationKind: delivery.Kind,
		ReasonCode: reasonCode, AttemptNumber: delivery.AttemptCount, FailureReason: detail,
	}); err != nil {
		return false, err
	}
	if status == "sent" {
		if delivery.MonitorID > 0 && delivery.ItemID > 0 {
			if _, err := tx.ExecContext(ctx, `
				UPDATE monitor_item_detections
				SET alert_sent_at = COALESCE(alert_sent_at, NOW()), updated_at = NOW()
				WHERE monitor_id = $1 AND item_id = $2`, delivery.MonitorID, delivery.ItemID); err != nil {
				return false, err
			}
		}
		// The message reached the member, so the provisional dedupe claim earns
		// its full lifetime. Both sides of this are primary-key lookups.
		if _, err := tx.ExecContext(ctx, `
			UPDATE alert_dedupe_claims c
			SET expires_at = GREATEST(c.expires_at, NOW() + INTERVAL '30 days')
			FROM alert_notifications n
			WHERE n.id = $1 AND c.user_id = n.user_id AND c.item_id = n.item_id`,
			delivery.NotificationID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// DisableDeadAlertDestination switches a channel off once its Discord webhook or
// Telegram chat has only been rejected as nonexistent: several times, over long
// enough that a provider outage cannot be the cause, and with no alert accepted
// in between. It covers all of the member's monitors and Price Watches that use
// the destination and returns how many were changed.
func (s *Store) DisableDeadAlertDestination(ctx context.Context, delivery model.AlertDelivery) (int64, error) {
	if delivery.UserID == "" || delivery.Destination == "" {
		return 0, nil
	}
	var active, disabledAt, usesDestination string
	switch delivery.Channel {
	case "discord":
		active, disabledAt = "webhook_active", "webhook_disabled_at"
		usesDestination = "discord_webhook = $2"
	case "telegram":
		active, disabledAt = "telegram_active", "telegram_disabled_at"
		usesDestination = `EXISTS (SELECT 1 FROM telegram_connections WHERE "userId" = $1 AND chat_id = $2)`
	default:
		return 0, nil
	}

	var dead bool
	if err := s.alertPool().QueryRowContext(ctx, `
		WITH rejected AS (
			SELECT d.created_at FROM alert_deliveries d
			WHERE d.destination_fingerprint = $1 AND d.status = 'failed'
			  AND d.last_reason_code = 'invalid_destination'
			  AND d.created_at > GREATEST(
				NOW() - INTERVAL '7 days',
				(SELECT MAX(sent.created_at) FROM alert_deliveries sent
				 WHERE sent.destination_fingerprint = $1 AND sent.status = 'sent')
			  )
		)
		SELECT (SELECT COUNT(*) FROM (SELECT 1 FROM rejected LIMIT $2) few) = $2
			AND EXISTS (SELECT 1 FROM rejected WHERE created_at <= NOW() - $3::interval)`,
		delivery.DestinationFingerprint, deadDestinationRejections,
		fmt.Sprintf("%d seconds", int(deadDestinationMinimumAge.Seconds())),
	).Scan(&dead); err != nil || !dead {
		return 0, err
	}

	var disabled int64
	err := s.alertPool().QueryRowContext(ctx, `
		WITH changed_monitors AS (
			UPDATE monitors SET `+active+` = FALSE, `+disabledAt+` = NOW()
			WHERE "userId" = $1 AND `+active+` AND `+usesDestination+`
			RETURNING id
		), changed_watches AS (
			UPDATE price_watches SET `+active+` = FALSE, `+disabledAt+` = NOW(), updated_at = NOW()
			WHERE user_id = $1 AND `+active+` AND `+usesDestination+`
			RETURNING id
		)
		SELECT (SELECT COUNT(*) FROM changed_monitors) + (SELECT COUNT(*) FROM changed_watches)`,
		delivery.UserID, delivery.Destination,
	).Scan(&disabled)
	return disabled, err
}

func (s *Store) RetryAlertDelivery(
	ctx context.Context,
	delivery model.AlertDelivery,
	reasonCode string,
	detail string,
	nextAttempt time.Time,
) (bool, error) {
	detail = boundedAlertDetail(detail)
	tx, err := s.alertPool().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
		UPDATE alert_deliveries
		SET status = 'retrying', next_attempt_at = $3,
			last_reason_code = NULLIF($4, ''), last_error_detail = NULLIF($5, ''),
			lease_until = NULL, claim_token = NULL, updated_at = NOW()
		WHERE id = $1 AND claim_token = $2 AND status = 'processing'`,
		delivery.ID, delivery.ClaimToken, nextAttempt.UTC(), reasonCode, detail,
	)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return false, err
	}
	if err := insertAlertEventTx(ctx, tx, model.AlertEvent{
		UserID: delivery.UserID, MonitorID: delivery.MonitorID, PriceWatchID: delivery.PriceWatchID, ItemID: delivery.ItemID,
		NotificationID: delivery.NotificationID, DeliveryID: delivery.ID,
		Channel: delivery.Channel, Status: "retry_scheduled", NotificationKind: delivery.Kind,
		ReasonCode: reasonCode, AttemptNumber: delivery.AttemptCount, FailureReason: detail,
	}); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func insertAlertEventTx(ctx context.Context, tx *sql.Tx, event model.AlertEvent) error {
	metadata := event.Metadata
	if strings.TrimSpace(metadata) == "" {
		metadata = "{}"
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO alert_events (
			"userId", monitor_id, price_watch_id, item_id, notification_id, delivery_id,
			channel, status, notification_kind, reason_code, attempt_number,
			failure_reason, metadata
		)
		VALUES (
			NULLIF($1, ''), NULLIF($2, 0), NULLIF($3, 0::bigint), NULLIF($4, 0::bigint),
			NULLIF($5, 0::bigint), NULLIF($6, 0::bigint), $7, $8, $9,
			NULLIF($10, ''), NULLIF($11, 0), NULLIF($12, ''), $13::jsonb
		)`,
		event.UserID, event.MonitorID, event.PriceWatchID, event.ItemID, event.NotificationID, event.DeliveryID,
		event.Channel, event.Status, defaultAlertKind(event.NotificationKind),
		event.ReasonCode, event.AttemptNumber, event.FailureReason, metadata,
	)
	return err
}

func defaultAlertKind(kind string) string {
	if strings.TrimSpace(kind) == "" {
		return "item_match"
	}
	return kind
}

func boundedAlertDetail(detail string) string {
	detail = strings.TrimSpace(detail)
	if len(detail) > 1000 {
		return detail[:1000]
	}
	return detail
}

// alertExpiryBatchSize bounds one expiry sweep.
//
// The previous implementation claimed up to 1000 rows and then issued one
// alert_events insert per row inside the same transaction. Under a few seconds
// of maintenance budget that reliably timed out and rolled back, so the same
// rows were retried every cycle and never actually expired.
const alertExpiryBatchSize = 200

// ExpireAlertDeliveries fails deliveries whose notification deadline has passed.
// It is a single statement, so it runs in an implicit transaction and one round
// trip regardless of batch size.
func (s *Store) ExpireAlertDeliveries(ctx context.Context) error {
	_, err := s.alertPool().ExecContext(ctx, `
		WITH expired AS (
			SELECT d.id
			FROM alert_deliveries d
			JOIN alert_notifications n ON n.id = d.notification_id
			WHERE d.status IN ('pending', 'processing', 'retrying')
			  AND n.expires_at <= NOW()
			ORDER BY n.expires_at, d.id
			LIMIT $1
			FOR UPDATE OF d SKIP LOCKED
		), failed AS (
			UPDATE alert_deliveries d
			SET status = 'failed', last_reason_code = 'expired',
				last_error_detail = 'delivery expired before provider accepted it',
				completed_at = NOW(), lease_until = NULL, claim_token = NULL, updated_at = NOW()
			FROM expired
			WHERE d.id = expired.id
			RETURNING d.id, d.notification_id, d.channel, d.attempt_count
		)
		INSERT INTO alert_events (
			"userId", monitor_id, price_watch_id, item_id, notification_id, delivery_id,
			channel, status, notification_kind, reason_code, attempt_number, failure_reason
		)
		SELECT n.user_id, n.monitor_id, n.price_watch_id, n.item_id, n.id, failed.id, failed.channel,
			'failed', n.kind, 'expired', NULLIF(failed.attempt_count, 0),
			'delivery expired before provider accepted it'
		FROM failed
		JOIN alert_notifications n ON n.id = failed.notification_id`,
		alertExpiryBatchSize)
	return err
}

func (s *Store) PruneAlertTelemetry(successDays int, failureDays int, statsDays int) {
	if successDays < 1 {
		successDays = 7
	}
	if failureDays < successDays {
		failureDays = 30
	}
	if statsDays < 1 {
		statsDays = 90
	}

	for batch := 0; batch < alertPruneMaximumBatches; batch++ {
		result, err := s.db.Exec(`
			WITH expired AS (
				SELECT id FROM alert_events
				WHERE (status IN ('sent', 'deduplicated', 'queued') AND created_at < NOW() - ($1::text || ' days')::interval)
				   OR (status IN ('failed', 'retry_scheduled', 'cancelled', 'stale') AND created_at < NOW() - ($2::text || ' days')::interval)
				ORDER BY created_at, id LIMIT $3
			)
			DELETE FROM alert_events e USING expired WHERE e.id = expired.id`,
			successDays, failureDays, alertPruneBatchSize)
		if err != nil {
			return
		}
		deleted, _ := result.RowsAffected()
		if deleted < alertPruneBatchSize {
			break
		}
	}
	for batch := 0; batch < alertPruneMaximumBatches; batch++ {
		result, err := s.db.Exec(`
			WITH expired AS (
				SELECT bucket_hour, channel, notification_kind, outcome, reason_code
				FROM alert_event_hourly_stats
				WHERE bucket_hour < NOW() - ($1::text || ' days')::interval
				ORDER BY bucket_hour LIMIT $2
			)
			DELETE FROM alert_event_hourly_stats s USING expired e
			WHERE s.bucket_hour = e.bucket_hour AND s.channel = e.channel
			  AND s.notification_kind = e.notification_kind AND s.outcome = e.outcome
			  AND s.reason_code = e.reason_code`, statsDays, alertPruneBatchSize)
		if err != nil {
			break
		}
		deleted, _ := result.RowsAffected()
		if deleted < alertPruneBatchSize {
			break
		}
	}
	for batch := 0; batch < alertPruneMaximumBatches; batch++ {
		result, err := s.db.Exec(`
			WITH expired AS (
				SELECT user_id, item_id FROM alert_dedupe_claims
				WHERE expires_at <= NOW() ORDER BY expires_at LIMIT $1
			)
			DELETE FROM alert_dedupe_claims c USING expired e
			WHERE c.user_id = e.user_id AND c.item_id = e.item_id`, alertPruneBatchSize)
		if err != nil {
			break
		}
		deleted, _ := result.RowsAffected()
		if deleted < alertPruneBatchSize {
			break
		}
	}
	for batch := 0; batch < alertPruneMaximumBatches; batch++ {
		result, err := s.db.Exec(`
			WITH expired AS (
				SELECT n.id FROM alert_notifications n
				WHERE NOT EXISTS (
					SELECT 1 FROM alert_deliveries d
					WHERE d.notification_id = n.id
					  AND d.status IN ('pending', 'processing', 'retrying')
				)
				AND (
					(n.created_at < NOW() - ($1::text || ' days')::interval AND NOT EXISTS (
						SELECT 1 FROM alert_deliveries d
						WHERE d.notification_id = n.id AND d.status = 'failed'
					))
					OR n.created_at < NOW() - ($2::text || ' days')::interval
				)
				ORDER BY n.created_at, n.id LIMIT $3
			)
			DELETE FROM alert_notifications n USING expired e WHERE n.id = e.id`,
			successDays, failureDays, alertPruneBatchSize)
		if err != nil {
			break
		}
		deleted, _ := result.RowsAffected()
		if deleted < alertPruneBatchSize {
			break
		}
	}
}

type ProxyIncidentGroup struct {
	GroupID               int64
	RepresentativeMonitor int
	StartedAt             time.Time
	MonitorCount          int
	OutageNotificationID  int64
}

func (s *Store) GetOpenProxyIncidentGroup(
	ctx context.Context,
	userID string,
	region string,
	domain string,
) (ProxyIncidentGroup, bool, error) {
	var group ProxyIncidentGroup
	err := s.db.QueryRowContext(ctx, `
		WITH grouped AS (
			SELECT
				MIN(incident.id)::bigint AS group_id,
				MIN(incident.monitor_id) AS representative_monitor,
				MIN(incident.started_at) AS started_at,
				COUNT(*)::int AS monitor_count
			FROM monitor_proxy_incidents incident
			JOIN monitors monitor ON monitor.id = incident.monitor_id
			WHERE monitor."userId" = $1
			  AND monitor.status = 'active'
			  AND monitor.proxy_source = 'free'
			  AND monitor.region = $2
			  AND incident.domain = $3
			  AND incident.proxy_source = 'free'
			  AND incident.recovered_at IS NULL
		)
		SELECT
			grouped.group_id,
			grouped.representative_monitor,
			grouped.started_at,
			grouped.monitor_count,
			COALESCE((
				SELECT MAX(notification.id)
				FROM alert_notifications notification
				WHERE notification.user_id = $1
				  AND notification.kind = 'free_proxy_outage'
				  AND notification.payload->>'region' = $2
				  AND notification.created_at >= grouped.started_at - INTERVAL '1 minute'
			), 0)::bigint
		FROM grouped
		WHERE grouped.group_id IS NOT NULL`, userID, region, domain).Scan(
		&group.GroupID,
		&group.RepresentativeMonitor,
		&group.StartedAt,
		&group.MonitorCount,
		&group.OutageNotificationID,
	)
	if err == sql.ErrNoRows {
		return ProxyIncidentGroup{}, false, nil
	}
	return group, err == nil, err
}

func (s *Store) CountOpenProxyIncidentsForUserRegion(ctx context.Context, userID string, region string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM monitor_proxy_incidents incident
		JOIN monitors monitor ON monitor.id = incident.monitor_id
		WHERE monitor."userId" = $1
		  AND monitor.region = $2
		  AND monitor.proxy_source = 'free'
		  AND incident.proxy_source = 'free'
		  AND incident.recovered_at IS NULL`, userID, region).Scan(&count)
	return count, err
}

func (s *Store) LatestUnrecoveredProxyOutageNotification(ctx context.Context, userID string, region string) (int64, bool, error) {
	var notificationID int64
	err := s.db.QueryRowContext(ctx, `
		SELECT outage.id
		FROM alert_notifications outage
		WHERE outage.user_id = $1
		  AND outage.kind = 'free_proxy_outage'
		  AND outage.payload->>'region' = $2
		  AND outage.created_at >= NOW() - INTERVAL '24 hours'
		  AND NOT EXISTS (
			SELECT 1
			FROM alert_notifications recovered
			WHERE recovered.idempotency_key = 'free-proxy-recovered:' || outage.id::text
		  )
		ORDER BY outage.id DESC
		LIMIT 1`, userID, region).Scan(&notificationID)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	return notificationID, err == nil, err
}

func (s *Store) OpenOrUpdateProxyIncident(
	ctx context.Context,
	monitorID int,
	domain string,
	proxySource string,
	retryAt time.Time,
) error {
	if monitorID <= 0 || strings.TrimSpace(domain) == "" {
		return nil
	}
	var retry interface{}
	if !retryAt.IsZero() {
		retry = retryAt.UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO monitor_proxy_incidents (
			monitor_id, domain, proxy_source, retry_at
		)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (monitor_id) WHERE recovered_at IS NULL
		DO UPDATE SET
			last_wait_at = NOW(),
			retry_at = EXCLUDED.retry_at,
			wait_count = monitor_proxy_incidents.wait_count + 1`,
		monitorID, domain, proxySource, retry,
	)
	return err
}

func (s *Store) CloseProxyIncident(ctx context.Context, monitorID int, reason string) error {
	if monitorID <= 0 {
		return nil
	}
	if strings.TrimSpace(reason) == "" {
		reason = "recovered"
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE monitor_proxy_incidents
		SET recovered_at = NOW(), end_reason = $2, last_wait_at = GREATEST(last_wait_at, started_at)
		WHERE monitor_id = $1 AND recovered_at IS NULL`, monitorID, reason)
	return err
}

// CloseProxyIncidents closes the open incidents of many monitors in one
// statement. The monitor sync calls this every few seconds for every monitor
// that cannot have an incident, so one round trip per monitor adds up.
func (s *Store) CloseProxyIncidents(ctx context.Context, monitorIDs []int, reason string) error {
	if len(monitorIDs) == 0 {
		return nil
	}
	if strings.TrimSpace(reason) == "" {
		reason = "recovered"
	}
	ids := make([]int64, len(monitorIDs))
	for index, id := range monitorIDs {
		ids[index] = int64(id)
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE monitor_proxy_incidents
		SET recovered_at = NOW(), end_reason = $2, last_wait_at = GREATEST(last_wait_at, started_at)
		WHERE monitor_id = ANY($1) AND recovered_at IS NULL`, pq.Array(ids), reason)
	return err
}

func (s *Store) PruneOperationalEvents(retentionDays int) {
	if retentionDays < 1 {
		retentionDays = 30
	}
	for batch := 0; batch < alertPruneMaximumBatches; batch++ {
		result, err := s.db.Exec(`
			WITH expired AS (
				SELECT id FROM monitor_events
				WHERE created_at < NOW() - ($1::text || ' days')::interval
				ORDER BY created_at, id LIMIT $2
			)
			DELETE FROM monitor_events e USING expired WHERE e.id = expired.id`,
			retentionDays, alertPruneBatchSize)
		if err != nil {
			break
		}
		deleted, _ := result.RowsAffected()
		if deleted < alertPruneBatchSize {
			break
		}
	}
	for batch := 0; batch < alertPruneMaximumBatches; batch++ {
		result, err := s.db.Exec(`
			WITH expired AS (
				SELECT id FROM monitor_proxy_incidents
				WHERE recovered_at IS NOT NULL
				  AND recovered_at < NOW() - ($1::text || ' days')::interval
				ORDER BY recovered_at, id LIMIT $2
			)
			DELETE FROM monitor_proxy_incidents i USING expired e WHERE i.id = e.id`,
			retentionDays, alertPruneBatchSize)
		if err != nil {
			break
		}
		deleted, _ := result.RowsAffected()
		if deleted < alertPruneBatchSize {
			break
		}
	}
}

func (s *Store) DeferAlertDestination(ctx context.Context, channel string, fingerprint string, until time.Time, global bool) error {
	if until.IsZero() {
		return nil
	}
	if global {
		_, err := s.alertPool().ExecContext(ctx, `
			UPDATE alert_deliveries
			SET next_attempt_at = GREATEST(next_attempt_at, $2), updated_at = NOW()
			WHERE channel = $1 AND status IN ('pending', 'retrying')`, channel, until.UTC())
		return err
	}
	_, err := s.alertPool().ExecContext(ctx, `
		UPDATE alert_deliveries
		SET next_attempt_at = GREATEST(next_attempt_at, $2), updated_at = NOW()
		WHERE destination_fingerprint = $1 AND status IN ('pending', 'retrying')`, fingerprint, until.UTC())
	return err
}

func (s *Store) ListenForAlertDeliveries(ctx context.Context, wake chan<- struct{}) {
	if strings.TrimSpace(s.connString) == "" {
		return
	}
	listener := pq.NewListener(s.connString, time.Second, time.Minute, nil)
	defer listener.Close()
	if err := listener.Listen("alert_delivery_ready"); err != nil {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-listener.Notify:
			select {
			case wake <- struct{}{}:
			default:
			}
		case <-ticker.C:
			_ = listener.Ping()
		}
	}
}
