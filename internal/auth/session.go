package auth

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/store"
)

// Authenticate проверяет токен сессии и обновляет last_seen устройства.
// Отозванное устройство и истёкшая сессия дают errs.ErrUnauthorized.
func (m *Manager) Authenticate(ctx context.Context, token string) (*Session, error) {
	if token == "" {
		return nil, fmt.Errorf("%w: session token is empty", errs.ErrInvalid)
	}
	hash := hashToken(token)
	row, err := m.store.SessionByHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	if row.Revoked {
		return nil, fmt.Errorf("%w: device %d is revoked", errs.ErrUnauthorized, row.DeviceID)
	}
	if !row.ExpiresAt.After(time.Now()) {
		return nil, fmt.Errorf("%w: session of device %d is expired", errs.ErrUnauthorized, row.DeviceID)
	}
	// Активность устройства — метрика, а не условие входа: сбой записи не
	// должен выглядеть для клиента как истёкшая сессия.
	if err := m.store.TouchSession(ctx, hash); err != nil {
		slog.Default().Warn("touch session", "error", err)
	}
	session := &Session{DeviceID: row.DeviceID, DeviceName: row.DeviceName}
	if row.StepUpUntil.Valid {
		session.StepUpUntil = row.StepUpUntil.Time
	}

	return session, nil
}

// startSession выдаёт устройству новый токен сессии со сроком SessionTTL.
func (m *Manager) startSession(ctx context.Context, deviceID int64) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	if err := m.store.CreateSession(ctx, hashToken(token), deviceID, time.Now().Add(m.cfg.SessionTTL)); err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}

	return token, nil
}

// Logout удаляет сессию; повторный выход ошибкой не считается.
func (m *Manager) Logout(ctx context.Context, token string) error {
	if token == "" {
		return fmt.Errorf("%w: session token is empty", errs.ErrInvalid)
	}
	if err := m.store.DeleteSession(ctx, hashToken(token)); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}

	return nil
}

// ListDevices возвращает подключённые устройства, свежие сверху.
func (m *Manager) ListDevices(ctx context.Context) ([]store.Device, error) {
	devices, err := m.store.ListDevices(ctx)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}

	return devices, nil
}

// RevokeDevice отзывает устройство вместе с его сессиями и ключами.
func (m *Manager) RevokeDevice(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: device id %d must be positive", errs.ErrInvalid, id)
	}
	if err := m.store.RevokeDevice(ctx, id); err != nil {
		return fmt.Errorf("revoke device: %w", err)
	}

	return nil
}
