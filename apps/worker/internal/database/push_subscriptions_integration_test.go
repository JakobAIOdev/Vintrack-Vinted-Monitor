package database

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"vintrack-worker/internal/model"
	"vintrack-worker/internal/webpush"
)

func TestPushDeliveriesAgainstPostgres(t *testing.T) {
	databaseURL := os.Getenv("ALERT_OUTBOX_INTEGRATION_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("ALERT_OUTBOX_INTEGRATION_DATABASE_URL is not set")
	}
	store, err := NewStore(databaseURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	userID := fmt.Sprintf("push-test-%d", suffix)
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO "User" (id, email, role) VALUES ($1, $2, 'free')`,
		userID, fmt.Sprintf("%s@example.test", userID)); err != nil {
		t.Fatal(err)
	}
	var monitorID int
	if err := store.db.QueryRowContext(ctx, `
		INSERT INTO monitors ("userId", name, query, status, region, notifications_enabled)
		VALUES ($1, 'Push test', 'shoes', 'active', 'de', TRUE)
		RETURNING id`, userID).Scan(&monitorID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = store.db.Exec(`UPDATE monitors SET status = 'paused' WHERE "userId" = $1`, userID)
		_, _ = store.db.Exec(`DELETE FROM alert_notifications WHERE user_id = $1`, userID)
		_, _ = store.db.Exec(`DELETE FROM "User" WHERE id = $1`, userID)
	})

	monitor, err := store.GetMonitorByID(monitorID)
	if err != nil {
		t.Fatal(err)
	}
	if !monitor.PushActive || monitor.PushDevices {
		t.Fatalf("new monitor: push_active=%v devices=%v", monitor.PushActive, monitor.PushDevices)
	}

	var deviceIDs [2]int64
	for i := range deviceIDs {
		if err := store.db.QueryRowContext(ctx, `
			INSERT INTO push_subscriptions ("userId", endpoint, p256dh, auth, updated_at)
			VALUES ($1, $2, 'p256dh', 'auth', NOW() + make_interval(secs => $3))
			RETURNING id`, userID, fmt.Sprintf("https://fcm.googleapis.com/fcm/send/%d-%d", suffix, i), i,
		).Scan(&deviceIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	monitor, err = store.GetMonitorByID(monitorID)
	if err != nil {
		t.Fatal(err)
	}
	if !monitor.PushDevices {
		t.Fatal("monitor must see the member's push devices")
	}

	subscriptions, err := store.ListPushSubscriptions(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 2 || subscriptions[0].ID != deviceIDs[1] {
		t.Fatalf("subscriptions = %+v, want newest first", subscriptions)
	}

	claim := func(notificationKey string) model.AlertDelivery {
		t.Helper()
		token := fmt.Sprintf("push-claim-%d-%s", suffix, notificationKey)
		deliveries, err := store.ClaimAlertDeliveries(ctx, token, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, delivery := range deliveries {
			if delivery.UserID == userID && delivery.Channel == "push" {
				return delivery
			}
		}
		t.Fatalf("no push delivery claimed for %s", notificationKey)
		return model.AlertDelivery{}
	}

	created, err := store.EnqueueAlertNotification(ctx, model.AlertNotificationRequest{
		UserID: userID, MonitorID: monitorID, ItemID: 77, Kind: "item_match",
		IdempotencyKey: fmt.Sprintf("push-test:%d:item", suffix), ExpiresAt: time.Now().Add(2 * time.Minute),
		PushTarget: userID,
		Payload:    model.AlertNotificationPayload{Version: 1, Kind: "item_match", Item: &model.Item{ID: 77}},
	})
	if err != nil || !created {
		t.Fatalf("enqueue item: created=%v err=%v", created, err)
	}
	delivery := claim("item")
	if delivery.Destination != userID || !delivery.ChannelEnabled || !delivery.NotificationsEnabled ||
		delivery.CurrentFingerprint != delivery.DestinationFingerprint {
		t.Fatalf("claimed item delivery = %+v", delivery)
	}
	if _, err := store.CompleteAlertDelivery(ctx, delivery); err != nil {
		t.Fatal(err)
	}

	// Muting push on the monitor disables queued deliveries at claim time.
	if _, err := store.EnqueueAlertNotification(ctx, model.AlertNotificationRequest{
		UserID: userID, MonitorID: monitorID, ItemID: 78, Kind: "item_match",
		IdempotencyKey: fmt.Sprintf("push-test:%d:muted", suffix), ExpiresAt: time.Now().Add(2 * time.Minute),
		PushTarget: userID,
		Payload:    model.AlertNotificationPayload{Version: 1, Kind: "item_match", Item: &model.Item{ID: 78}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE monitors SET push_active = FALSE WHERE id = $1`, monitorID); err != nil {
		t.Fatal(err)
	}
	muted := claim("muted")
	if muted.ChannelEnabled {
		t.Fatalf("muted push delivery still enabled: %+v", muted)
	}
	if _, err := store.CancelAlertDelivery(ctx, muted, "notifications_disabled", "test"); err != nil {
		t.Fatal(err)
	}

	// A device test belongs to no monitor and is always enabled.
	if _, err := store.EnqueueAlertNotification(ctx, model.AlertNotificationRequest{
		UserID: userID, Kind: "push_test",
		IdempotencyKey: fmt.Sprintf("push-test:%d:device-test", suffix), ExpiresAt: time.Now().Add(2 * time.Minute),
		PushTarget: userID,
		Payload:    model.AlertNotificationPayload{Version: 1, Kind: "push_test", Title: "Push works"},
	}); err != nil {
		t.Fatal(err)
	}
	test := claim("device-test")
	if !test.ChannelEnabled || !test.NotificationsEnabled || test.Destination != userID {
		t.Fatalf("device test delivery = %+v", test)
	}
	if _, err := store.CompleteAlertDelivery(ctx, test); err != nil {
		t.Fatal(err)
	}

	// Removing gone devices matches on endpoint, so a stale result cannot
	// remove a row that now holds a different endpoint.
	if err := store.DeletePushSubscriptions(ctx, []webpush.Subscription{
		{ID: deviceIDs[0], Endpoint: "https://fcm.googleapis.com/fcm/send/other"},
		{ID: deviceIDs[1], Endpoint: fmt.Sprintf("https://fcm.googleapis.com/fcm/send/%d-1", suffix)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkPushSubscriptionsSent(ctx, []int64{deviceIDs[0]}); err != nil {
		t.Fatal(err)
	}
	remaining, err := store.ListPushSubscriptions(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != deviceIDs[0] {
		t.Fatalf("remaining = %+v", remaining)
	}

	// Without devices the claim resolves no destination, so the dispatcher
	// cancels instead of sending.
	if err := store.DeletePushSubscriptions(ctx, remaining); err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnqueueAlertNotification(ctx, model.AlertNotificationRequest{
		UserID: userID, Kind: "push_test",
		IdempotencyKey: fmt.Sprintf("push-test:%d:no-devices", suffix), ExpiresAt: time.Now().Add(2 * time.Minute),
		PushTarget: userID,
		Payload:    model.AlertNotificationPayload{Version: 1, Kind: "push_test", Title: "Push works"},
	}); err != nil {
		t.Fatal(err)
	}
	orphan := claim("no-devices")
	if orphan.Destination != "" {
		t.Fatalf("delivery without devices resolved destination %q", orphan.Destination)
	}
}
