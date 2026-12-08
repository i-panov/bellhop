package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"bellhop/internal/auth"
	"bellhop/internal/errs"
	"bellhop/internal/httpapi"
	"bellhop/internal/metrics"
	"bellhop/internal/store"
)

// stubAuth — Authenticator без базы: отдаёт заданные ответы и запоминает
// аргументы вызовов, чтобы тесты проверяли проброс данных.
type stubAuth struct {
	session     *auth.Session
	authErr     error
	exchangeErr error
	devices     []store.Device
	ttl         time.Duration
	lastToken   string
	lastName    string
	loggedOut   string
	revokedID   int64
	renamedID   int64
	renamedName string
	keptID      int64
	revokedRest int64
}

// SessionTTL возвращает заданный срок или час по умолчанию.
func (stub *stubAuth) SessionTTL() time.Duration {
	if stub.ttl == 0 {
		return time.Hour
	}

	return stub.ttl
}

// Exchange запоминает аргументы и отдаёт фиктивную сессию.
func (stub *stubAuth) Exchange(_ context.Context, token, name string) (string, *auth.Session, error) {
	stub.lastToken = token
	stub.lastName = name
	if stub.exchangeErr != nil {
		return "", nil, stub.exchangeErr
	}
	if stub.session == nil {
		return "session-token", &auth.Session{DeviceID: 1, DeviceName: "Pixel"}, nil
	}

	return "session-token", stub.session, nil
}

// Authenticate отдаёт заданную сессию или ошибку.
func (stub *stubAuth) Authenticate(context.Context, string) (*auth.Session, error) {
	if stub.authErr != nil {
		return nil, stub.authErr
	}

	return stub.session, nil
}

// Logout запоминает токен.
func (stub *stubAuth) Logout(_ context.Context, token string) error {
	stub.loggedOut = token

	return nil
}

// ListDevices отдаёт заданный список.
func (stub *stubAuth) ListDevices(context.Context) ([]store.Device, error) {
	return stub.devices, nil
}

// RenameDevice запоминает ID и имя.
func (stub *stubAuth) RenameDevice(_ context.Context, id int64, name string) error {
	stub.renamedID = id
	stub.renamedName = name

	return nil
}

// RevokeDevice запоминает ID.
func (stub *stubAuth) RevokeDevice(_ context.Context, id int64) error {
	stub.revokedID = id

	return nil
}

// RevokeOthers запоминает keepID и отдаёт заданное число.
func (stub *stubAuth) RevokeOthers(_ context.Context, keepID int64) (int64, error) {
	stub.keptID = keepID

	return stub.revokedRest, nil
}

// newAuthServer собирает сервер с заданным слоем доступа.
func newAuthServer(t *testing.T, authn httpapi.Authenticator, trustProxy bool) http.Handler {
	t.Helper()

	deps := testDeps(t)
	deps.Auth = authn
	deps.TrustProxy = trustProxy

	return httpapi.New(deps).Handler()
}

// doRequest выполняет запрос и возвращает запись ответа. CSRF-заголовок
// ставится всем запросам: тесты проверяют не его, а слой доступа.
func doRequest(handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	req.Header.Set("X-Requested-With", "bellhop")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

// decodeJSON разбирает тело ответа в T.
func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()

	var value T
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}

	return value
}

// errorCode — конверт ошибки API для проверок.
type errorCode struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func TestPairSetsSessionCookie(t *testing.T) {
	t.Parallel()

	stub := &stubAuth{session: &auth.Session{DeviceID: 7, DeviceName: "Pixel"}}
	handler := newAuthServer(t, stub, false)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
		strings.NewReader(`{"token":"pair-token"}`))
	req.Header.Set("User-Agent", "iPhone 15 Pro")
	rec := doRequest(handler, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := decodeJSON[struct {
		DeviceName string `json:"deviceName"`
	}](t, rec)
	if body.DeviceName != "Pixel" {
		t.Errorf("deviceName = %q, want Pixel", body.DeviceName)
	}
	if stub.lastToken != "pair-token" || stub.lastName != "iPhone 15 Pro" {
		t.Errorf("Exchange args = token %q, name %q", stub.lastToken, stub.lastName)
	}
	cookie, err := http.ParseSetCookie(rec.Header().Get("Set-Cookie"))
	if err != nil {
		t.Fatalf("parse Set-Cookie %q: %v", rec.Header().Get("Set-Cookie"), err)
	}
	if cookie.Name != "__Host-bellhop_session" || cookie.Value != "session-token" {
		t.Errorf("cookie = %s=%s, want bellhop_session=session-token", cookie.Name, cookie.Value)
	}
	if !cookie.HttpOnly || !cookie.Secure || cookie.Path != "/" {
		t.Errorf("cookie flags = %+v, want HttpOnly, Secure, Path=/", cookie)
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v, want Lax", cookie.SameSite)
	}
	if cookie.MaxAge != 3600 {
		t.Errorf("MaxAge = %d, want 3600 (SessionTTL)", cookie.MaxAge)
	}
}

// TestPairCookieNotSecureInLocalMode проверяет локальный режим: по plain HTTP
// флаг Secure сделал бы cookie несохраняемой, поэтому его там нет.
func TestPairCookieNotSecureInLocalMode(t *testing.T) {
	t.Parallel()

	deps := testDeps(t)
	deps.Auth = &stubAuth{}
	deps.LocalMode = true
	handler := httpapi.New(deps).Handler()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
		strings.NewReader(`{"token":"pair-token"}`))
	rec := doRequest(handler, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	cookie, err := http.ParseSetCookie(rec.Header().Get("Set-Cookie"))
	if err != nil {
		t.Fatalf("parse Set-Cookie %q: %v", rec.Header().Get("Set-Cookie"), err)
	}
	if cookie.Name != "bellhop_session" || cookie.Value != "session-token" {
		t.Errorf("cookie = %s=%s, want bellhop_session=session-token", cookie.Name, cookie.Value)
	}
	if cookie.Secure {
		t.Error("cookie Secure = true in local mode, want false")
	}
	if !cookie.HttpOnly || cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie flags = %+v, want HttpOnly, Path=/, SameSite=Lax", cookie)
	}
}

func TestPairRejectsInvalidToken(t *testing.T) {
	t.Parallel()

	stub := &stubAuth{exchangeErr: errs.ErrUnauthorized}
	handler := newAuthServer(t, stub, false)
	rec := doRequest(handler, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
		strings.NewReader(`{"token":"expired"}`)))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if body := decodeJSON[errorCode](t, rec); body.Code != "pair_failed" {
		t.Errorf("code = %q, want pair_failed", body.Code)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Errorf("Set-Cookie = %q, want none", got)
	}
}

func TestPairRejectsBadJSON(t *testing.T) {
	t.Parallel()

	handler := newAuthServer(t, &stubAuth{}, false)
	rec := doRequest(handler, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
		strings.NewReader(`{"token"`)))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if body := decodeJSON[errorCode](t, rec); body.Code != "bad_json" {
		t.Errorf("code = %q, want bad_json", body.Code)
	}
}

func TestPairRateLimited(t *testing.T) {
	t.Parallel()

	handler := newAuthServer(t, &stubAuth{exchangeErr: errs.ErrUnauthorized}, false)
	pair := func() *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
			strings.NewReader(`{"token":"bad"}`))
		req.RemoteAddr = "203.0.113.9:5555"

		return doRequest(handler, req)
	}

	for attempt := 1; attempt <= 5; attempt++ {
		if rec := pair(); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", attempt, rec.Code)
		}
	}
	rec := pair()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt status = %d, want 429", rec.Code)
	}
	if body := decodeJSON[errorCode](t, rec); body.Code != "too_many_attempts" {
		t.Errorf("code = %q, want too_many_attempts", body.Code)
	}
}

// pairAttemptLimit повторяет лимит пейринга из internal/httpapi: тест
// внешнего пакета не видит неэкспортированную константу, а контракт публичный.
const pairAttemptLimit = 5

// doPairAttempt делает одну попытку пейринга с заданными адресами.
func doPairAttempt(t *testing.T, handler http.Handler, forward, remote string) int {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
		strings.NewReader(`{"token":"pair-token"}`))
	if forward != "" {
		req.Header.Set("X-Forwarded-For", forward)
	}
	if remote != "" {
		req.RemoteAddr = remote
	}

	return doRequest(handler, req).Code
}

func TestPairLimitsByForwardedForWhenTrusted(t *testing.T) {
	t.Parallel()

	handler := newAuthServer(t, &stubAuth{}, true)
	// Доверенный прокси — свой Caddy на loopback: X-Forwarded-For учитывается
	// только при loopback RemoteAddr, чужой адрес заголовок подделать не может.
	for attempt := range pairAttemptLimit {
		if code := doPairAttempt(t, handler, "198.51.100.7, 10.0.0.1", "127.0.0.1:4444"); code != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want 200", attempt, code)
		}
	}
	if code := doPairAttempt(t, handler, "198.51.100.7", "127.0.0.1:4444"); code != http.StatusTooManyRequests {
		t.Errorf("same forwarded ip status = %d, want 429", code)
	}
	if code := doPairAttempt(t, handler, "198.51.100.8", "127.0.0.1:4444"); code != http.StatusOK {
		t.Errorf("other forwarded ip status = %d, want 200", code)
	}
}

func TestPairIgnoresForwardedForByDefault(t *testing.T) {
	t.Parallel()

	handler := newAuthServer(t, &stubAuth{}, false)
	for attempt := range pairAttemptLimit {
		forward := "198.51.100." + strconv.Itoa(attempt+1)
		if code := doPairAttempt(t, handler, forward, "192.0.2.10:4444"); code != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want 200", attempt, code)
		}
	}
	if code := doPairAttempt(t, handler, "198.51.100.99", "192.0.2.10:4444"); code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429: forwarded-for must be ignored", code)
	}
}

func TestSessionWithoutCookieIsUnauthorized(t *testing.T) {
	t.Parallel()

	handler := newAuthServer(t, &stubAuth{}, false)
	rec := doRequest(handler, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/session", http.NoBody))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if body := decodeJSON[errorCode](t, rec); body.Code != "unauthorized" {
		t.Errorf("code = %q, want unauthorized", body.Code)
	}
}

func TestSessionWithCookieReturnsDevice(t *testing.T) {
	t.Parallel()

	handler := newAuthServer(t, &stubAuth{session: &auth.Session{DeviceID: 7, DeviceName: "Pixel"}}, false)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/session", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})
	rec := doRequest(handler, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := decodeJSON[struct {
		DeviceName string `json:"deviceName"`
		DeviceID   int64  `json:"deviceId"`
		HasPasskey bool   `json:"hasPasskey"`
	}](t, rec)
	if body.DeviceName != "Pixel" {
		t.Errorf("deviceName = %q, want Pixel", body.DeviceName)
	}
	if body.DeviceID != 7 {
		t.Errorf("deviceId = %d, want 7", body.DeviceID)
	}
	if body.HasPasskey {
		t.Error("hasPasskey = true, want false without credentials")
	}
}

func TestSessionReportsPasskeyPresence(t *testing.T) {
	t.Parallel()

	deps := testDeps(t)
	deviceID, err := deps.Store.CreateDevice(t.Context(), "Pixel")
	if err != nil {
		t.Fatalf("CreateDevice() error = %v", err)
	}
	err = deps.Store.SaveCredential(t.Context(), store.Credential{
		DeviceID:     deviceID,
		CredentialID: []byte("credential"),
		PublicKey:    []byte("public-key"),
	})
	if err != nil {
		t.Fatalf("SaveCredential() error = %v", err)
	}
	deps.Auth = &stubAuth{session: &auth.Session{DeviceID: deviceID, DeviceName: "Pixel"}}
	handler := httpapi.New(deps).Handler()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/session", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})
	rec := doRequest(handler, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	body := decodeJSON[struct {
		HasPasskey bool `json:"hasPasskey"`
	}](t, rec)
	if !body.HasPasskey {
		t.Error("hasPasskey = false, want true for device with a credential")
	}
}

func TestSessionRejectsUnknownSession(t *testing.T) {
	t.Parallel()

	handler := newAuthServer(t, &stubAuth{authErr: errs.ErrUnauthorized}, false)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/session", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "revoked"})
	rec := doRequest(handler, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if body := decodeJSON[errorCode](t, rec); body.Code != "unauthorized" {
		t.Errorf("code = %q, want unauthorized", body.Code)
	}
}

func TestLogoutClearsCookie(t *testing.T) {
	t.Parallel()

	stub := &stubAuth{session: &auth.Session{DeviceID: 7, DeviceName: "Pixel"}}
	handler := newAuthServer(t, stub, false)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/session", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})
	rec := doRequest(handler, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if stub.loggedOut != "session-token" {
		t.Errorf("Logout token = %q, want session-token", stub.loggedOut)
	}
	cookie, err := http.ParseSetCookie(rec.Header().Get("Set-Cookie"))
	if err != nil {
		t.Fatalf("parse Set-Cookie: %v", err)
	}
	if cookie.Value != "" || cookie.MaxAge >= 0 {
		t.Errorf("cookie = %+v, want a cleared cookie", cookie)
	}
	if !cookie.Secure {
		t.Error("cookie Secure = false for a non-local server, want true")
	}
}

// TestLogoutCookieNotSecureInLocalMode проверяет, что гашение cookie в
// локальном режиме идёт с теми же атрибутами, что и выдача.
func TestLogoutCookieNotSecureInLocalMode(t *testing.T) {
	t.Parallel()

	deps := testDeps(t)
	deps.Auth = &stubAuth{session: &auth.Session{DeviceID: 7, DeviceName: "Pixel"}}
	deps.LocalMode = true
	handler := httpapi.New(deps).Handler()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/session", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "bellhop_session", Value: "session-token"})
	rec := doRequest(handler, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	cookie, err := http.ParseSetCookie(rec.Header().Get("Set-Cookie"))
	if err != nil {
		t.Fatalf("parse Set-Cookie: %v", err)
	}
	if cookie.Value != "" || cookie.MaxAge != -1 {
		t.Errorf("cookie = %+v, want a cookie cleared with MaxAge=-1", cookie)
	}
	if cookie.Secure {
		t.Error("cookie Secure = true in local mode, want false")
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie flags = %+v, want HttpOnly, SameSite=Lax", cookie)
	}
}

func TestDevicesList(t *testing.T) {
	t.Parallel()

	seen := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	stub := &stubAuth{
		session: &auth.Session{DeviceID: 7, DeviceName: "Pixel"},
		devices: []store.Device{
			{ID: 3, Name: "iPhone", LastSeen: seen},
			{ID: 7, Name: "Pixel", LastSeen: seen},
		},
	}
	handler := newAuthServer(t, stub, false)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/devices", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})
	rec := doRequest(handler, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	list := decodeJSON[[]struct {
		ID       int64     `json:"id"`
		Name     string    `json:"name"`
		LastSeen time.Time `json:"lastSeen"`
		Self     bool      `json:"self"`
	}](t, rec)
	if len(list) != 2 {
		t.Fatalf("devices = %+v, want two rows", list)
	}
	if list[0].ID != 3 || list[0].Name != "iPhone" || !list[0].LastSeen.Equal(seen) {
		t.Errorf("devices[0] = %+v, want the iPhone row", list[0])
	}
	if list[0].Self {
		t.Error("devices[0].self = true, want false for another device")
	}
	if !list[1].Self {
		t.Errorf("devices[1].self = false, want true for the session device: %+v", list[1])
	}
}

func TestRevokeDevice(t *testing.T) {
	t.Parallel()

	stub := &stubAuth{session: &auth.Session{DeviceID: 7, DeviceName: "Pixel"}}
	handler := newAuthServer(t, stub, false)

	// Своё устройство отзывается без step-up: иначе потерянный доступ не закрыть.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/devices/7", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})
	rec := doRequest(handler, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if stub.revokedID != 7 {
		t.Errorf("RevokeDevice id = %d, want 7", stub.revokedID)
	}

	// Чужое устройство — опасное действие: без свежего passkey-ассерта отказ.
	foreign := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/devices/42", http.NoBody)
	foreign.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})
	if rec := doRequest(handler, foreign); rec.Code != http.StatusForbidden {
		t.Errorf("DELETE /api/devices/42 status = %d, want 403", rec.Code)
	}
	if stub.revokedID != 7 {
		t.Errorf("RevokeDevice id = %d after a denied call, want 7", stub.revokedID)
	}

	bad := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/devices/abc", http.NoBody)
	bad.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})
	if rec := doRequest(handler, bad); rec.Code != http.StatusBadRequest {
		t.Errorf("DELETE /api/devices/abc status = %d, want 400", rec.Code)
	}
}

func TestNewRequiresAuth(t *testing.T) {
	t.Parallel()

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("New(Deps without Auth) did not panic")
		}
		msg, ok := rec.(string)
		if !ok || !strings.Contains(msg, "Auth") {
			t.Fatalf("panic = %v, want message about Auth", rec)
		}
	}()

	httpapi.New(httpapi.Deps{
		Version: "test-1",
		Broker:  httpapi.NewBroker(),
		Metrics: metrics.NewSampler(),
		Rollups: stubRollups{},
	})
}
