package auth

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"bellhop/internal/errs"
)

// validateDeviceName проверяет имя устройства для переименования: края
// обрезаются, длина — от 1 до 64 рун, управляющие символы запрещены.
func validateDeviceName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	runes := []rune(trimmed)
	if len(runes) == 0 || len(runes) > maxDeviceNameRunes {
		return "", fmt.Errorf("%w: device name must be 1..%d runes", errs.ErrInvalid, maxDeviceNameRunes)
	}
	if slices.ContainsFunc(runes, unicode.IsControl) {
		return "", fmt.Errorf("%w: device name contains control characters", errs.ErrInvalid)
	}

	return trimmed, nil
}

// RenameDevice переименовывает активное устройство. Переименование
// косметическое, поэтому не требует step-up; неизвестный или отозванный ID
// даёт errs.ErrNotFound, а недопустимое имя — errs.ErrInvalid.
func (m *Manager) RenameDevice(ctx context.Context, id int64, name string) error {
	if id <= 0 {
		return fmt.Errorf("%w: device id %d must be positive", errs.ErrInvalid, id)
	}
	trimmed, err := validateDeviceName(name)
	if err != nil {
		return fmt.Errorf("rename device %d: %w", id, err)
	}
	if err := m.store.RenameDevice(ctx, id, trimmed); err != nil {
		return fmt.Errorf("rename device: %w", err)
	}

	return nil
}

// RevokeOthers отзывает все активные устройства, кроме keepID, вместе с их
// сессиями, passkey-креденшелами и push-подписками. Возвращает число
// отозванных устройств; повторный вызов даёт 0.
func (m *Manager) RevokeOthers(ctx context.Context, keepID int64) (int64, error) {
	if keepID <= 0 {
		return 0, fmt.Errorf("%w: device id %d must be positive", errs.ErrInvalid, keepID)
	}
	revoked, err := m.store.RevokeOthers(ctx, keepID)
	if err != nil {
		return 0, fmt.Errorf("revoke other devices: %w", err)
	}

	return revoked, nil
}
