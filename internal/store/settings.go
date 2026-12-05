package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"bellhop/internal/errs"
)

// metricsIntervalKey — ключ настройки периода опроса метрик в секундах.
// Значение хранится как десятичное число секунд; допустимый набор проверяет
// HTTP-слой, потому что это правило API, а не схема хранения.
const metricsIntervalKey = "metrics_interval_sec"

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
