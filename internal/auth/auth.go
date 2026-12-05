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

// deviceName превращает User-Agent в имя устройства. Для браузерных строк
// берётся компактное «Chrome · Linux»: полный UA нечитаем в списке устройств.
// Неузнанное значение (например, «Pixel 8» из CLI) сохраняется как есть,
// слишком длинное — обрезается до 64 рун.
func deviceName(userAgent string) string {
	trimmed := strings.TrimSpace(userAgent)
	if trimmed == "" {
		return defaultDeviceName
	}
	if name := summarizeUserAgent(trimmed); name != "" {
		return name
	}
	runes := []rune(trimmed)
	if len(runes) > maxDeviceNameRunes {
		runes = runes[:maxDeviceNameRunes]
	}

	return string(runes)
}

// summarizeUserAgent выделяет браузер и ОС из типовой строки User-Agent.
// Пустая строка означает, что строка не похожа на UA браузера или утилиты.
func summarizeUserAgent(ua string) string {
	browser := ""
	switch {
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "OPR/"):
		browser = "Opera"
	case strings.Contains(ua, "FxiOS/"):
		browser = "Firefox"
	case strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "CriOS/"):
		browser = "Chrome"
	case strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	case strings.Contains(ua, "curl/"):
		browser = "curl"
	case strings.Contains(ua, "Wget/"):
		browser = "Wget"
	}
	if browser == "" && !strings.Contains(ua, "Mozilla/") {
		return ""
	}
	osName := ""
	switch {
	case strings.Contains(ua, "Android"):
		osName = "Android"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"), strings.Contains(ua, "iPod"):
		osName = "iOS"
	case strings.Contains(ua, "Windows"):
		osName = "Windows"
	case strings.Contains(ua, "CrOS"):
		osName = "ChromeOS"
	case strings.Contains(ua, "Macintosh"), strings.Contains(ua, "Mac OS X"):
		osName = "macOS"
	case strings.Contains(ua, "Linux"):
		osName = "Linux"
	}
	switch {
	case browser != "" && osName != "":
		return browser + " · " + osName
	case browser != "":
		return browser
	default:
		return osName
	}
}
