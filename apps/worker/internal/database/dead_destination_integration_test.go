package database

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"vintrack-worker/internal/model"
)

func TestDisableDeadAlertDestination(t *testing.T) {
	databaseURL := os.Getenv("ALERT_OUTBOX_INTEGRATION_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("ALERT_OUTBOX_INTEGRATION_DATABASE_URL is not set")
	}
	store, err := NewStore(databaseURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, channel := range []string{"discord", "telegram"} {
		for _, test := range []struct {
			name      string
			reason    string
			rejected  int
			oldest    time.Duration
			sentAfter bool
			want      int64
		}{
			{"gone", "invalid_destination", 5, time.Hour, false, 3},
			{"too few rejections", "invalid_destination", 4, time.Hour, false, 0},
			{"short outage", "invalid_destination", 9, 5 * time.Minute, false, 0},
			{"accepted since", "invalid_destination", 5, time.Hour, true, 0},
			{"timeouts", "network_timeout", 9, time.Hour, false, 0},
			{"long ago", "invalid_destination", 5, 10 * 24 * time.Hour, false, 0},
		} {
			t.Run(channel+" "+test.name, func(t *testing.T) {
				suffix := time.Now().UnixNano()
				userID := fmt.Sprintf("dead-destination-%d", suffix)
				target := fmt.Sprintf("https://discord.test/api/webhooks/%d/dead", suffix)
				if channel == "telegram" {
					target = fmt.Sprintf("%d", suffix)
				}
				exec := func(query string, args ...any) {
					t.Helper()
					if _, err := store.db.ExecContext(ctx, query, args...); err != nil {
						t.Fatal(err)
					}
				}
				exec(`INSERT INTO "User" (id, email, role) VALUES ($1, $1 || '@example.test', 'free')`, userID)
				t.Cleanup(func() { _, _ = store.db.Exec(`DELETE FROM "User" WHERE id = $1`, userID) })
				if channel == "telegram" {
					exec(`INSERT INTO telegram_connections ("userId", chat_id, updated_at) VALUES ($1, $2, NOW())`, userID, target)
				}
				// Two monitors share the destination. The third uses another webhook,
				// but the one Telegram chat belongs to all of them.
				for i, webhook := range []string{target, target, "https://discord.test/api/webhooks/1/other"} {
					exec(`INSERT INTO monitors ("userId", name, query, status, region, discord_webhook, webhook_active, telegram_active)
						VALUES ($1, $2, 'shoes', 'active', 'de', $3, TRUE, $4)`, userID, fmt.Sprint(i), webhook, i < 2)
				}
				exec(`WITH target AS (
						INSERT INTO price_watch_targets (region, item_id, canonical_url, updated_at)
						VALUES ('de', $2, 'https://www.vinted.de/items/1', NOW()) RETURNING id
					), schedule AS (
						INSERT INTO price_watch_schedules (target_id, transport_kind, transport_key, updated_at)
						SELECT id, 'shared', 'shared', NOW() FROM target RETURNING id, target_id
					)
					INSERT INTO price_watches (user_id, target_id, schedule_id, discord_webhook, webhook_active, telegram_active, updated_at)
					SELECT $1, target_id, id, $3, TRUE, TRUE, NOW() FROM schedule`, userID, suffix, target)

				fingerprint := AlertDestinationFingerprint(channel, target)
				record := func(index int, status, reason string, age time.Duration) {
					exec(`WITH n AS (
							INSERT INTO alert_notifications (user_id, kind, idempotency_key, payload, expires_at)
							VALUES ($1, 'item_match', $2, '{}', NOW()) RETURNING id
						)
						INSERT INTO alert_deliveries (notification_id, channel, status, destination_fingerprint, last_reason_code, created_at, updated_at)
						SELECT id, $3, $4, $5, NULLIF($6, ''), NOW() - $7::interval, NOW() FROM n`,
						userID, fmt.Sprintf("%s:%d", userID, index), channel, status, fingerprint, reason,
						fmt.Sprintf("%d seconds", int(age.Seconds())))
				}
				for i := 0; i < test.rejected; i++ {
					record(i, "failed", test.reason, test.oldest-time.Duration(i)*time.Second)
				}
				if test.sentAfter {
					record(99, "sent", "", time.Minute)
				}

				delivery := model.AlertDelivery{UserID: userID, Channel: channel, Destination: target, DestinationFingerprint: fingerprint}
				got, err := store.DisableDeadAlertDestination(ctx, delivery)
				if err != nil || got != test.want {
					t.Fatalf("disabled=%d want=%d err=%v", got, test.want, err)
				}
				var stamped, active, running int64
				column, flag := "webhook_disabled_at", "webhook_active"
				if channel == "telegram" {
					column, flag = "telegram_disabled_at", "telegram_active"
				}
				if err := store.db.QueryRowContext(ctx, `
					SELECT COUNT(`+column+`), COUNT(*) FILTER (WHERE `+flag+`), COUNT(*) FILTER (WHERE status = 'active')
					FROM (SELECT `+column+`, `+flag+`, status FROM monitors WHERE "userId" = $1
						UNION ALL SELECT `+column+`, `+flag+`, status FROM price_watches WHERE user_id = $1) t`, userID,
				).Scan(&stamped, &active, &running); err != nil {
					t.Fatal(err)
				}
				before := int64(3)
				if channel == "discord" {
					before = 4
				}
				if stamped != test.want || active != before-test.want || running != 4 {
					t.Fatalf("stamped=%d active=%d running=%d", stamped, active, running)
				}
			})
		}
	}
}
