package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"bellhop/internal/errs"
)

// metricsIntervalKey — ключ настройки периода опроса метрик в секундах.
// Значение хранится как десятичное число секунд; допустимый набор проверяет
// HTTP-слой, потому что это правило API, а не схема хранения.
const metricsIntervalKey = "metrics_interval_sec"

// settingEnvelope — общая часть значения настройки, у которой есть срок.
// Записи без поля expires считаются бессрочными и не вычищаются.
type settingEnvelope struct {
	Expires time.Time `json:"expires"`
}

// SetSetting сохраняет значение настройки, заменяя прежнее.
func (st *Store) SetSetting(ctx context.Context, key, value string) error {
	if key == "" {
		return fmt.Errorf("setting key is empty: %w", errs.ErrInvalid)
	}
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value)
	if err != nil {
		return fmt.Errorf("set setting %q: %w", key, err)
	}

	return nil
}

// Setting возвращает значение настройки; отсутствующая даёт found = false.
func (st *Store) Setting(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := st.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read setting %q: %w", key, err)
	}

	return value, true, nil
}

// DeleteSetting удаляет настройку; отсутствующая ошибкой не считается.
func (st *Store) DeleteSetting(ctx context.Context, key string) error {
	if _, err := st.db.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, key); err != nil {
		return fmt.Errorf("delete setting %q: %w", key, err)
	}

	return nil
}

// DeleteExpiredSettings удаляет настройки с истёкшим сроком и возвращает их
// число. Срок берётся из JSON-конверта значения (поле expires): настройки
// без срока остаются. Вызывается при старте новой церемонии, поэтому таблица
// не растёт от отменённых входов.
func (st *Store) DeleteExpiredSettings(ctx context.Context, now time.Time) (int64, error) {
	keys, err := st.expiredSettingKeys(ctx, now)
	if err != nil {
		return 0, err
	}
	for _, key := range keys {
		if err := st.DeleteSetting(ctx, key); err != nil {
			return 0, err
		}
	}

	return int64(len(keys)), nil
}

// expiredSettingKeys перечисляет ключи настроек, срок которых уже прошёл.
func (st *Store) expiredSettingKeys(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, fmt.Errorf("select settings: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	keys := make([]string, 0)
	for rows.Next() {
		var (
			key   string
			value string
		)
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("scan setting: %w", err)
		}
		var envelope settingEnvelope
		if err := json.Unmarshal([]byte(value), &envelope); err != nil {
			continue
		}
		if !envelope.Expires.IsZero() && !envelope.Expires.After(now) {
			keys = append(keys, key)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate settings: %w", err)
	}

	return keys, nil
}

// MetricsInterval читает сохранённый период опроса метрик в секундах.
// Отсутствующая, неразбираемая или неположительная настройка даёт
// found = false: вызывающий возьмёт значение из конфига.
func (st *Store) MetricsInterval(ctx context.Context) (int, bool, error) {
	value, found, err := st.Setting(ctx, metricsIntervalKey)
	if err != nil {
		return 0, false, fmt.Errorf("read metrics interval: %w", err)
	}
	if !found {
		return 0, false, nil
	}
	seconds, ok := parsePositiveInt(value)

	return seconds, ok, nil
}

// SetMetricsInterval сохраняет период опроса метрик в секундах.
func (st *Store) SetMetricsInterval(ctx context.Context, seconds int) error {
	if seconds <= 0 {
		return fmt.Errorf("metrics interval %d is not positive: %w", seconds, errs.ErrInvalid)
	}
	if err := st.SetSetting(ctx, metricsIntervalKey, strconv.Itoa(seconds)); err != nil {
		return fmt.Errorf("set metrics interval: %w", err)
	}

	return nil
}

// parsePositiveInt разбирает сохранённое положительное целое.
func parsePositiveInt(value string) (int, bool) {
	number, err := strconv.Atoi(value)
	if err != nil || number <= 0 {
		return 0, false
	}

	return number, true
}
