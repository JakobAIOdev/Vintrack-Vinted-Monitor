package database

import (
	"context"

	"github.com/lib/pq"

	"vintrack-worker/internal/webpush"
)

// maxPushDevicesPerMember bounds the fan-out of one delivery. The control
// center keeps at most this many subscriptions per member.
const maxPushDevicesPerMember = 5

func (s *Store) ListPushSubscriptions(ctx context.Context, userID string) ([]webpush.Subscription, error) {
	rows, err := s.alertPool().QueryContext(ctx, `
		SELECT id, endpoint, p256dh, auth
		FROM push_subscriptions
		WHERE "userId" = $1
		ORDER BY updated_at DESC, id DESC
		LIMIT $2`, userID, maxPushDevicesPerMember)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	subscriptions := make([]webpush.Subscription, 0, 2)
	for rows.Next() {
		var subscription webpush.Subscription
		if err := rows.Scan(&subscription.ID, &subscription.Endpoint, &subscription.P256dh, &subscription.Auth); err != nil {
			return nil, err
		}
		subscriptions = append(subscriptions, subscription)
	}
	return subscriptions, rows.Err()
}

// DeletePushSubscriptions removes devices whose push service reported them
// as gone. The endpoint is part of the match so a re-subscribed device that
// reused the row is never removed by a stale result.
func (s *Store) DeletePushSubscriptions(ctx context.Context, subscriptions []webpush.Subscription) error {
	if len(subscriptions) == 0 {
		return nil
	}
	ids := make([]int64, len(subscriptions))
	endpoints := make([]string, len(subscriptions))
	for i, subscription := range subscriptions {
		ids[i] = subscription.ID
		endpoints[i] = subscription.Endpoint
	}
	_, err := s.alertPool().ExecContext(ctx, `
		DELETE FROM push_subscriptions device
		USING unnest($1::int[], $2::text[]) AS gone(id, endpoint)
		WHERE device.id = gone.id AND device.endpoint = gone.endpoint`,
		pq.Array(ids), pq.Array(endpoints))
	return err
}

func (s *Store) MarkPushSubscriptionsSent(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.alertPool().ExecContext(ctx, `
		UPDATE push_subscriptions SET last_sent_at = NOW() WHERE id = ANY($1::int[])`,
		pq.Array(ids))
	return err
}
