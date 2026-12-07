package store

import (
	"context"
	"fmt"
	"time"

	"bellhop/internal/errs"
)

// PushSubscription — сохранённая подписка устройства на WebPush.
type PushSubscription struct {
	ID        int64
	DeviceID  int64
	Endpoint  string
	P256dh    string
	Auth      string
	CreatedAt time.Time
}

// pushSubscriptionColumns — список колонок push_subscriptions для SELECT.
const pushSubscriptionColumns = `id, device_id, endpoint, p256dh, auth, created_at`

// SavePushSubscription сохраняет подписку устройства. Ключ подписки — endpoint:
// повторная подписка того же браузера обновляет ключи и владельца, поэтому
// дублей в таблице не появляется.
func (st *Store) SavePushSubscription(ctx context.Context, deviceID int64, endpoint, p256dh, auth string) error {
	if deviceID <= 0 {
		return fmt.Errorf("push subscription device: %w", errs.ErrInvalid)
	}
	if endpoint == "" || p256dh == "" || auth == "" {
		return fmt.Errorf("push subscription keys: %w", errs.ErrInvalid)
	}
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO push_subscriptions (device_id, endpoint, p256dh, auth)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(endpoint) DO UPDATE SET
			device_id = excluded.device_id,
			p256dh = excluded.p256dh,
			auth = excluded.auth`,
		deviceID, endpoint, p256dh, auth)
	if err != nil {
		return fmt.Errorf("save push subscription: %w", err)
	}

	return nil
}

// DeletePushSubscription удаляет подписку по endpoint. Отсутствующая подписка
// ошибкой не считается: отписка идемпотентна.
func (st *Store) DeletePushSubscription(ctx context.Context, endpoint string) error {
	if endpoint == "" {
		return fmt.Errorf("push subscription endpoint: %w", errs.ErrInvalid)
	}
	if _, err := st.db.ExecContext(ctx,
		`DELETE FROM push_subscriptions WHERE endpoint = ?`, endpoint); err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}

	return nil
}

// DeleteAllPushSubscriptions удаляет все подписки: используется при смене
// VAPID-пары, после которой старые подписки недействительны.
func (st *Store) DeleteAllPushSubscriptions(ctx context.Context) error {
	if _, err := st.db.ExecContext(ctx, `DELETE FROM push_subscriptions`); err != nil {
		return fmt.Errorf("delete all push subscriptions: %w", err)
	}

	return nil
}

// PushSubscriptions возвращает все подписки в порядке добавления.
func (st *Store) PushSubscriptions(ctx context.Context) ([]PushSubscription, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT `+pushSubscriptionColumns+` FROM push_subscriptions ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("select push subscriptions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	items := make([]PushSubscription, 0)
	for rows.Next() {
		var item PushSubscription
		if err := rows.Scan(&item.ID, &item.DeviceID, &item.Endpoint,
			&item.P256dh, &item.Auth, &item.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan push subscription: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate push subscriptions: %w", err)
	}

	return items, nil
}
