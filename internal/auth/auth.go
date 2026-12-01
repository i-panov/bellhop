// Package auth реализует пейринг устройств панели, сессии доступа, passkey
// и подтверждение опасных действий (step-up).
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"bellhop/internal/config"
	"bellhop/internal/store"
)

// Manager управляет пейрингом устройств, сессиями панели и passkey.
type Manager struct {
	store *store.Store
	cfg   config.Config
	// web необязателен: без https-домена WebAuthn не собирается, и менеджер
	// работает в LAN-режиме, отвечая ErrPasskeyUnavailable на церемонии.
	web WebAuthn
}

// Session — активная сессия устройства, полученная по токену.
type Session struct {
	DeviceID    int64
	DeviceName  string
	StepUpUntil time.Time
}

const (
	// tokenBytes — длина случайного токена в байтах.
	tokenBytes = 32
	// maxDeviceNameRunes — предел имени устройства из User-Agent.
	maxDeviceNameRunes = 64
	// defaultDeviceName — имя устройства, если User-Agent пуст.
	defaultDeviceName = "device"
)

// NewManager создаёт менеджер доступа поверх хранилища. web может быть nil:
// тогда passkey-церемонии недоступны, а пейринг и сессии работают как обычно.
//
//nolint:gocritic // cfg — неизменяемый снимок конфига; копия отделяет менеджер от правок вызывающего.
func NewManager(st *store.Store, cfg config.Config, web WebAuthn) *Manager {
	return &Manager{store: st, cfg: cfg, web: web}
}

// SessionTTL возвращает срок жизни сессии: его использует HTTP-слой для
// MaxAge cookie, поэтому срок в ответе и в базе всегда совпадает.
func (m *Manager) SessionTTL() time.Duration {
	return m.cfg.SessionTTL
}

// randomToken возвращает 32 случайных байта в base64url без паддинга.
func randomToken() (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// hashToken хеширует токен sha256 в base64url: в базе лежит только хеш,
// поэтому утечка файла базы не даёт готовых токенов.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// deviceName превращает User-Agent в имя устройства: пустое значение
// заменяется на "device", слишком длинное обрезается до 64 рун.
func deviceName(userAgent string) string {
	runes := []rune(strings.TrimSpace(userAgent))
	if len(runes) == 0 {
		return defaultDeviceName
	}
	if len(runes) > maxDeviceNameRunes {
		runes = runes[:maxDeviceNameRunes]
	}

	return string(runes)
}
