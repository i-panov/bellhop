package httpapi

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"bellhop/internal/auth"
	"bellhop/internal/errs"
	"bellhop/internal/store"
)

// Authenticator — источник сессий и устройств для HTTP-слоя.
// Реализуется *auth.Manager; интерфейс позволяет тестам не поднимать базу.
type Authenticator interface {
	// SessionTTL — срок жизни сессии для MaxAge cookie.
	SessionTTL() time.Duration
	// Exchange обменивает токен пейринга на токен сессии.
	Exchange(ctx context.Context, token, name string) (string, *auth.Session, error)
	// Authenticate проверяет токен сессии.
	Authenticate(ctx context.Context, token string) (*auth.Session, error)
	// Logout удаляет сессию.
	Logout(ctx context.Context, token string) error
	// ListDevices возвращает подключённые устройства.
	ListDevices(ctx context.Context) ([]store.Device, error)
	// RenameDevice переименовывает устройство.
	RenameDevice(ctx context.Context, id int64, name string) error
	// RevokeDevice отзывает устройство.
	RevokeDevice(ctx context.Context, id int64) error
	// RevokeOthers отзывает все устройства, кроме keepID.
	RevokeOthers(ctx context.Context, keepID int64) (int64, error)
}

// ctxKey — приватный тип ключа контекста HTTP-слоя.
type ctxKey int

// attemptLimiter — счётчик попыток неаутентифицированного маршрута в окне на
// каждый адрес: пейринг и вход по passkey ограничены одинаково.
type attemptLimiter struct {
	mu     sync.Mutex
	hits   map[string]pairWindow
	limit  int
	window time.Duration
	now    func() time.Time
}

// pairWindow — окно попыток одного адреса.
type pairWindow struct {
	start time.Time
	count int
}

// pairRequest — тело POST /api/pair.
type pairRequest struct {
	Token string `json:"token"`
}

// sessionBody — ответ с именем, ID текущего устройства и наличием passkey.
// DeviceID опускается в ответе пейринга, где сервер отдаёт только имя: поле
// заполняет GET /api/session.
type sessionBody struct {
	DeviceName string `json:"deviceName"`
	DeviceID   int64  `json:"deviceId,omitempty"`
	HasPasskey bool   `json:"hasPasskey"`
}

// deviceBody — элемент ответа GET /api/devices. Self отмечает устройство
// текущей сессии: интерфейс не даёт отозвать самого себя без предупреждения.
type deviceBody struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	LastSeen time.Time `json:"lastSeen"`
	Self     bool      `json:"self"`
}

// renameDeviceRequest — тело PATCH /api/devices/{id}.
type renameDeviceRequest struct {
	Name string `json:"name"`
}

// revokeOthersBody — ответ POST /api/devices/revoke-others.
type revokeOthersBody struct {
	Revoked int64 `json:"revoked"`
}

// ctxKeySession — ключ сессии в контексте запроса.
const ctxKeySession ctxKey = iota

const (
	// sessionCookieName — имя cookie сессии в secure-режиме. Префикс __Host-
	// требует Secure, Path=/ и отсутствие Domain: браузер гарантирует, что
	// cookie не подменит другой хост или поддомен.
	sessionCookieName = "__Host-bellhop_session"
	// localSessionCookieName — имя в LocalMode: __Host- по plain HTTP браузер
	// отвергает, поэтому демонстрация на loopback использует обычное имя.
	localSessionCookieName = "bellhop_session"
	// pairAttempts — сколько попыток пейринга разрешено за окно.
	pairAttempts = 5
	// pairRateWindow — длина окна лимита попыток пейринга.
	pairRateWindow = time.Minute
	// attemptLimiterMaxEntries — порог, после которого лимитер выбрасывает
	// истёкшие записи: карта не растёт от потока разных адресов.
	attemptLimiterMaxEntries = 1024
	// maxPairBody — предел тела POST /api/pair в байтах.
	maxPairBody = 4 << 10
	// maxDeviceNameBody — предел тела PATCH /api/devices/{id} в байтах:
	// имя устройства укладывается в десятки байт, остальное — мусор.
	maxDeviceNameBody = 4 << 10
)

// *auth.Manager — эталонная реализация Authenticator.
var _ Authenticator = (*auth.Manager)(nil)

// newAttemptLimiter создаёт лимитер на limit попыток за window.
func newAttemptLimiter(limit int, window time.Duration) *attemptLimiter {
	return &attemptLimiter{
		hits:   make(map[string]pairWindow),
		limit:  limit,
		window: window,
		now:    time.Now,
	}
}

// allow сообщает, можно ли принять ещё одну попытку с адреса ip.
func (lim *attemptLimiter) allow(ip string) bool {
	lim.mu.Lock()
	defer lim.mu.Unlock()

	now := lim.now()
	if len(lim.hits) >= attemptLimiterMaxEntries {
		lim.prune(now)
		// Все записи свежие — prune ничего не удалил: вытесняем самые
		// старые до половины лимита, карта не растёт бесконечно.
		for len(lim.hits) >= attemptLimiterMaxEntries {
			var oldest string
			var oldestStart time.Time
			first := true
			for ip, entry := range lim.hits {
				if first || entry.start.Before(oldestStart) {
					oldest, oldestStart, first = ip, entry.start, false
				}
			}
			delete(lim.hits, oldest)
			if len(lim.hits) <= attemptLimiterMaxEntries/2 {
				break
			}
		}
	}
	entry, found := lim.hits[ip]
	if !found || now.Sub(entry.start) >= lim.window {
		lim.hits[ip] = pairWindow{start: now, count: 1}
		return true
	}
	if entry.count >= lim.limit {
		return false
	}
	entry.count++
	lim.hits[ip] = entry

	return true
}

// prune удаляет записи, окно которых истекло.
func (lim *attemptLimiter) prune(now time.Time) {
	for ip, entry := range lim.hits {
		if now.Sub(entry.start) >= lim.window {
			delete(lim.hits, ip)
		}
	}
}

// cookieName возвращает имя cookie сессии для текущего режима.
func (srv *Server) cookieName() string {
	if srv.deps.LocalMode {
		return localSessionCookieName
	}

	return sessionCookieName
}

// handlePair обменивает токен пейринга на cookie сессии.
func (srv *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	ip := srv.clientIP(r)
	if !srv.pairLimits.allow(ip) {
		srv.writeError(w, http.StatusTooManyRequests, "too_many_attempts", "too many pairing attempts")
		return
	}
	var body pairRequest
	if !srv.decodeJSON(w, r, &body, maxPairBody) {
		return
	}
	token, session, err := srv.deps.Auth.Exchange(r.Context(), body.Token, r.UserAgent())
	if err != nil {
		if !errors.Is(err, errs.ErrUnauthorized) && !errors.Is(err, errs.ErrInvalid) {
			srv.deps.Logger.Error("pair", "error", err)
		}
		srv.writeError(w, http.StatusUnauthorized, "pair_failed", "token is invalid or expired")
		return
	}
	http.SetCookie(w, srv.sessionCookie(token))
	srv.publishDevicePaired(session.DeviceID)
	srv.writeJSON(w, http.StatusOK, sessionBody{DeviceName: session.DeviceName})
}

// handleSession отдаёт имя устройства текущей сессии и наличие passkey.
func (srv *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	session := sessionFrom(r.Context())
	if session == nil {
		srv.writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	hasPasskey, err := srv.deps.Store.HasCredentials(r.Context(), session.DeviceID)
	if err != nil {
		srv.writeInternalError(w, "check passkey", err)
		return
	}
	srv.writeJSON(w, http.StatusOK, sessionBody{
		DeviceName: session.DeviceName,
		DeviceID:   session.DeviceID,
		HasPasskey: hasPasskey,
	})
}

// handleLogout удаляет сессию и гасит cookie.
func (srv *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(srv.cookieName()); err == nil && cookie.Value != "" {
		if err := srv.deps.Auth.Logout(r.Context(), cookie.Value); err != nil {
			srv.deps.Logger.Error("logout", "error", err)
			srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
			return
		}
	}
	http.SetCookie(w, srv.clearSessionCookie())
	w.WriteHeader(http.StatusNoContent)
}

// handleDevices отдаёт список подключённых устройств.
func (srv *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := srv.deps.Auth.ListDevices(r.Context())
	if err != nil {
		srv.deps.Logger.Error("list devices", "error", err)
		srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	session := sessionFrom(r.Context())
	list := make([]deviceBody, 0, len(devices))
	for _, device := range devices {
		list = append(list, deviceBody{
			ID:       device.ID,
			Name:     device.Name,
			LastSeen: device.LastSeen,
			Self:     session != nil && session.DeviceID == device.ID,
		})
	}
	srv.writeJSON(w, http.StatusOK, list)
}

// handleRenameDevice переименовывает устройство по ID из пути. Шаг
// подтверждения не нужен: переименование косметическое и не трогает сессии.
func (srv *Server) handleRenameDevice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "device id must be a positive number")
		return
	}
	var body renameDeviceRequest
	if !srv.decodeJSON(w, r, &body, maxDeviceNameBody) {
		return
	}
	switch err := srv.deps.Auth.RenameDevice(r.Context(), id, body.Name); {
	case err == nil:
		srv.publishDeviceRenamed(id)
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errs.ErrInvalid):
		srv.writeError(w, http.StatusUnprocessableEntity, "invalid_device_name",
			"device name must be 1..64 characters without control characters")
	case errors.Is(err, errs.ErrNotFound):
		srv.writeError(w, http.StatusNotFound, "not_found", "device not found")
	default:
		srv.deps.Logger.Error("rename device", "device_id", id, "error", err)
		srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// handleRevokeOthers отзывает все устройства, кроме текущего. Действие
// обрывает чужие сессии, поэтому требует свежего passkey-подтверждения.
func (srv *Server) handleRevokeOthers(w http.ResponseWriter, r *http.Request) {
	if !srv.requireStepUp(w, r) {
		return
	}
	session := sessionFrom(r.Context())
	if session == nil {
		srv.writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	revoked, err := srv.deps.Auth.RevokeOthers(r.Context(), session.DeviceID)
	if err != nil {
		srv.deps.Logger.Error("revoke other devices", "device_id", session.DeviceID, "error", err)
		srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	srv.publishDevicesRevokedOthers(revoked)
	srv.writeJSON(w, http.StatusOK, revokeOthersBody{Revoked: revoked})
}

// handleRevokeDevice отзывает устройство по ID из пути.
func (srv *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "device id must be a positive number")
		return
	}
	// Своё устройство отзывается без подтверждения: потерянный доступ иначе
	// не закрыть. Чужое устройство — опасное действие, нужен свежий ассерт.
	if session := sessionFrom(r.Context()); session == nil || session.DeviceID != id {
		if !srv.requireStepUp(w, r) {
			return
		}
	}
	switch err := srv.deps.Auth.RevokeDevice(r.Context(), id); {
	case err == nil:
		srv.publishDeviceRevoked(id)
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errs.ErrNotFound):
		srv.writeError(w, http.StatusNotFound, "not_found", "device not found")
	default:
		srv.deps.Logger.Error("revoke device", "device_id", id, "error", err)
		srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// requireSession пропускает запрос только с валидной cookie сессии и кладёт
// сессию в контекст запроса для обработчика.
func (srv *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(srv.cookieName())
		if err != nil || cookie.Value == "" {
			srv.writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
			return
		}
		session, err := srv.deps.Auth.Authenticate(r.Context(), cookie.Value)
		if err != nil {
			if !errors.Is(err, errs.ErrUnauthorized) && !errors.Is(err, errs.ErrInvalid) {
				srv.deps.Logger.Error("authenticate session", "error", err)
			}
			srv.writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKeySession, session)))
	}
}

// sessionCookie собирает cookie сессии с MaxAge из TTL менеджера. Cookie
// всегда Secure, кроме локального режима: по plain HTTP на loopback браузер не
// сохранил бы такую cookie и вход был бы сломан.
func (srv *Server) sessionCookie(value string) *http.Cookie {
	cookie := &http.Cookie{ //nolint:gosec // G124: Secure снимается ниже осознанно, только в LocalMode.
		Name:     srv.cookieName(),
		Value:    value,
		Path:     "/",
		MaxAge:   cookieMaxAge(srv.deps.Auth.SessionTTL()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
	if srv.deps.LocalMode {
		cookie.Secure = false
	}

	return cookie
}

// clearSessionCookie гасит cookie сессии с теми же атрибутами, что и выдача.
func (srv *Server) clearSessionCookie() *http.Cookie {
	cookie := &http.Cookie{ //nolint:gosec // G124: Secure снимается ниже осознанно, только в LocalMode.
		Name:     srv.cookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
	if srv.deps.LocalMode {
		cookie.Secure = false
	}

	return cookie
}

// clientIP возвращает адрес клиента: за доверенным прокси это первый хоп
// X-Forwarded-For, но только если запрос пришёл с loopback (от своего Caddy).
// Чужой RemoteAddr с поддельным заголовком игнорируется.
func (srv *Server) clientIP(r *http.Request) string {
	if srv.deps.TrustProxy && isLoopbackRemoteAddr(r.RemoteAddr) {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			first, _, _ := strings.Cut(forwarded, ",")
			if ip := strings.TrimSpace(first); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	return host
}

// isLoopbackRemoteAddr сообщает, пришёл ли запрос с loopback-интерфейса.
func isLoopbackRemoteAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}

	return host == "localhost"
}

// sessionAlive перепроверяет cookie сессии для долгоживущего потока:
// requireSession срабатывает только при подключении.
func (srv *Server) sessionAlive(r *http.Request) bool {
	cookie, err := r.Cookie(srv.cookieName())
	if err != nil || cookie.Value == "" {
		return false
	}
	if _, err := srv.deps.Auth.Authenticate(r.Context(), cookie.Value); err != nil {
		return false
	}

	return true
}

// sessionFrom достаёт сессию, положенную requireSession. Без неё вернётся
// nil: обработчики под requireSession получают сессию всегда.
func sessionFrom(ctx context.Context) *auth.Session {
	session, ok := ctx.Value(ctxKeySession).(*auth.Session)
	if !ok {
		return nil
	}

	return session
}

// cookieMaxAge переводит срок сессии в секунды cookie, ограничивая значение
// сверху: больший MaxAge всё равно означает «очень долго».
func cookieMaxAge(ttl time.Duration) int {
	seconds := ttl / time.Second
	if seconds <= 0 {
		return 0
	}
	if seconds > math.MaxInt32 {
		return math.MaxInt32
	}

	return int(seconds)
}
