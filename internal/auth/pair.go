package auth

import (
	"context"
	"fmt"
	"time"

	"bellhop/internal/errs"
)

// maxPairTokenLength — верхняя граница принимаемого токена: 32 случайных
// байта в base64url занимают 43 символа, всё длиннее заведомо мусор.
const maxPairTokenLength = 64

// NewPairToken создаёт одноразовый токен пейринга со сроком cfg.PairTTL.
// В базу попадает только хеш, сам токен возвращается вызывающему один раз.
func (m *Manager) NewPairToken(ctx context.Context) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	expires := time.Now().Add(m.cfg.PairTTL)
	if err := m.store.CreatePairToken(ctx, hashToken(token), expires); err != nil {
		return "", fmt.Errorf("create pair token: %w", err)
	}

	return token, nil
}

// Exchange обменивает токен пейринга на сессию нового устройства. Токен
// срабатывает ровно один раз: истёкший, использованный и неизвестный токен
// дают errs.ErrUnauthorized. name — обычно User-Agent, ip сохраняется
// вызывающим слоем в логах.
func (m *Manager) Exchange(ctx context.Context, token, name, ip string) (string, *Session, error) {
	if token == "" {
		return "", nil, fmt.Errorf("%w: pair token is empty", errs.ErrInvalid)
	}
	if len(token) > maxPairTokenLength {
		return "", nil, fmt.Errorf("%w: pair token is too long", errs.ErrInvalid)
	}
	now := time.Now()
	ok, err := m.store.ConsumePairToken(ctx, hashToken(token), now)
	if err != nil {
		return "", nil, fmt.Errorf("consume pair token: %w", err)
	}
	if !ok {
		return "", nil, fmt.Errorf("%w: pair token is invalid or expired", errs.ErrUnauthorized)
	}

	device := deviceName(name)
	deviceID, err := m.store.CreateDevice(ctx, device, ip)
	if err != nil {
		return "", nil, fmt.Errorf("create device: %w", err)
	}
	sessionToken, err := m.startSession(ctx, deviceID)
	if err != nil {
		return "", nil, err
	}

	return sessionToken, &Session{DeviceID: deviceID, DeviceName: device}, nil
}
