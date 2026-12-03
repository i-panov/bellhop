package httpapi

import (
	"context"
	"time"

	"bellhop/internal/auth"
	"bellhop/internal/store"
)

// stubAuth — Authenticator без базы: отдаёт готовую сессию и пустые списки.
// Нужен тестам httpapi, которые не проверяют сам слой доступа.
type stubAuth struct{}

// SessionTTL возвращает час.
func (stubAuth) SessionTTL() time.Duration {
	return time.Hour
}

// Exchange отдаёт фиктивную сессию.
func (stubAuth) Exchange(context.Context, string, string, string) (string, *auth.Session, error) {
	return "session-token", &auth.Session{DeviceID: 1, DeviceName: "stub"}, nil
}

// Authenticate отдаёт фиктивную сессию.
func (stubAuth) Authenticate(context.Context, string) (*auth.Session, error) {
	return &auth.Session{DeviceID: 1, DeviceName: "stub"}, nil
}

// Logout ничего не делает.
func (stubAuth) Logout(context.Context, string) error {
	return nil
}

// ListDevices возвращает пустой список.
func (stubAuth) ListDevices(context.Context) ([]store.Device, error) {
	return []store.Device{}, nil
}

// RenameDevice ничего не делает.
func (stubAuth) RenameDevice(context.Context, int64, string) error {
	return nil
}

// RevokeDevice ничего не делает.
func (stubAuth) RevokeDevice(context.Context, int64) error {
	return nil
}

// RevokeOthers ничего не отзывает.
func (stubAuth) RevokeOthers(context.Context, int64) (int64, error) {
	return 0, nil
}
