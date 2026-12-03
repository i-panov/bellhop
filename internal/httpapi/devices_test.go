package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bellhop/internal/auth"
	"bellhop/internal/config"
	"bellhop/internal/metrics"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// newDevicesServer собирает сервер с настоящими менеджером и хранилищем:
// тесты проверяют не только коды HTTP-слоя, но и фактическое состояние базы.
func newDevicesServer(t *testing.T) (*Server, *auth.Manager, *store.Store) {
	t.Helper()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "devices.db"))
	mgr := auth.NewManager(st, config.Config{
		PairTTL:    10 * time.Minute,
		SessionTTL: time.Hour,
		StepUpTTL:  time.Minute,
	}, nil)
	srv := New(Deps{
		Version:  "test-1",
		Broker:   NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  &fakeHistory{},
		Auth:     mgr,
		Passkeys: mgr,
		Store:    st,
		Registry: scripts.NewRegistry([]string{t.TempDir()}),
		Runner:   scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()}),
	})

	return srv, mgr, st
}

// pairTestDevice создаёт устройство через настоящий пейринг и возвращает
// токен его сессии.
func pairTestDevice(t *testing.T, mgr *auth.Manager, name string) (string, *auth.Session) {
	t.Helper()

	token, err := mgr.NewPairToken(t.Context())
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	sessionToken, session, err := mgr.Exchange(t.Context(), token, name, "10.0.0.1")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}

	return sessionToken, session
}

// deviceRequest выполняет запрос с CSRF-заголовком и, если задан, cookie сессии.
func deviceRequest(t *testing.T, srv *Server, method, path, body, sessionToken string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("X-Requested-With", "bellhop")
	if sessionToken != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionToken})
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	return rec
}

// listDeviceNames разбирает GET /api/devices в карту id → имя.
func listDeviceNames(t *testing.T, srv *Server, sessionToken string) map[int64]string {
	t.Helper()

	rec := deviceRequest(t, srv, http.MethodGet, "/api/devices", "", sessionToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/devices status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var list []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode devices %q: %v", rec.Body, err)
	}
	names := make(map[int64]string, len(list))
	for _, device := range list {
		names[device.ID] = device.Name
	}

	return names
}

func TestRenameDeviceRoute(t *testing.T) {
	t.Parallel()

	srv, mgr, _ := newDevicesServer(t)
	currentToken, current := pairTestDevice(t, mgr, "Pixel")
	_, other := pairTestDevice(t, mgr, "iPhone")

	// Переименование не требует step-up: окно подтверждения не открывалось.
	body := `{"name":"  Кухня  "}`
	rec := deviceRequest(t, srv, http.MethodPatch, fmt.Sprintf("/api/devices/%d", other.DeviceID), body, currentToken)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("PATCH status = %d, want 204: %s", rec.Code, rec.Body)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("PATCH body = %q, want empty", rec.Body)
	}
	names := listDeviceNames(t, srv, currentToken)
	if names[other.DeviceID] != "Кухня" {
		t.Errorf("devices[%d].name = %q, want Кухня", other.DeviceID, names[other.DeviceID])
	}
	if names[current.DeviceID] != "Pixel" {
		t.Errorf("devices[%d].name = %q, want the untouched Pixel", current.DeviceID, names[current.DeviceID])
	}

	invalid := []struct {
		name string
		body string
	}{
		{name: "empty", body: `{"name":""}`},
		{name: "blank", body: `{"name":"   "}`},
		{name: "missing", body: `{}`},
		{name: "too long", body: fmt.Sprintf(`{"name":%q}`, strings.Repeat("я", 65))},
		{name: "nul", body: `{"name":"\u0000"}`},
		{name: "control", body: `{"name":"Кухня\u0007"}`},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := deviceRequest(t, srv, http.MethodPatch,
				fmt.Sprintf("/api/devices/%d", other.DeviceID), tt.body, currentToken)
			assertErrorCode(t, rec, http.StatusUnprocessableEntity, "invalid_device_name")
		})
	}
	if names := listDeviceNames(t, srv, currentToken); names[other.DeviceID] != "Кухня" {
		t.Errorf("invalid rename changed the stored name to %q", names[other.DeviceID])
	}

	assertErrorCode(t, deviceRequest(t, srv, http.MethodPatch, "/api/devices/404",
		`{"name":"Зал"}`, currentToken), http.StatusNotFound, "not_found")
	assertErrorCode(t, deviceRequest(t, srv, http.MethodPatch, "/api/devices/abc",
		`{"name":"Зал"}`, currentToken), http.StatusBadRequest, "bad_id")
}

func TestRevokeOthersRouteRequiresStepUpAndKeepsCurrent(t *testing.T) {
	t.Parallel()

	srv, mgr, st := newDevicesServer(t)
	ctx := t.Context()
	currentToken, current := pairTestDevice(t, mgr, "Pixel")
	phoneToken, phone := pairTestDevice(t, mgr, "iPhone")
	_, laptop := pairTestDevice(t, mgr, "Laptop")
	for endpoint, id := range map[string]int64{
		"https://push.example/current": current.DeviceID,
		"https://push.example/phone":   phone.DeviceID,
		"https://push.example/laptop":  laptop.DeviceID,
	} {
		if err := st.SavePushSubscription(ctx, id, endpoint, "p256dh", "auth"); err != nil {
			t.Fatalf("SavePushSubscription(%s) error = %v", endpoint, err)
		}
	}

	// Без свежего окна step-up действие отклоняется до изменений.
	assertErrorCode(t, deviceRequest(t, srv, http.MethodPost, "/api/devices/revoke-others", "", currentToken),
		http.StatusForbidden, "step_up_required")
	if names := listDeviceNames(t, srv, currentToken); len(names) != 3 {
		t.Fatalf("devices after denied revoke = %v, want all three", names)
	}

	if err := mgr.GrantStepUp(ctx, currentToken); err != nil {
		t.Fatalf("GrantStepUp() error = %v", err)
	}
	rec := deviceRequest(t, srv, http.MethodPost, "/api/devices/revoke-others", "", currentToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST revoke-others status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var body struct {
		Revoked int64 `json:"revoked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode revoke-others %q: %v", rec.Body, err)
	}
	if body.Revoked != 2 {
		t.Errorf("revoked = %d, want 2", body.Revoked)
	}

	names := listDeviceNames(t, srv, currentToken)
	if len(names) != 1 || names[current.DeviceID] != "Pixel" {
		t.Errorf("devices after revoke-others = %v, want only the current Pixel", names)
	}
	// Текущая сессия жива: GET /api/session отвечает, чужая — уже нет.
	sessionRec := deviceRequest(t, srv, http.MethodGet, "/api/session", "", currentToken)
	if sessionRec.Code != http.StatusOK {
		t.Fatalf("GET /api/session status = %d, want 200: %s", sessionRec.Code, sessionRec.Body)
	}
	var session struct {
		DeviceID int64 `json:"deviceId"`
	}
	if err := json.Unmarshal(sessionRec.Body.Bytes(), &session); err != nil {
		t.Fatalf("decode session %q: %v", sessionRec.Body, err)
	}
	if session.DeviceID != current.DeviceID {
		t.Errorf("session.deviceId = %d, want %d", session.DeviceID, current.DeviceID)
	}
	assertErrorCode(t, deviceRequest(t, srv, http.MethodGet, "/api/session", "", phoneToken),
		http.StatusUnauthorized, "unauthorized")

	subs, err := st.PushSubscriptions(ctx)
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(subs) != 1 || subs[0].Endpoint != "https://push.example/current" {
		t.Errorf("push subscriptions = %+v, want only the current device", subs)
	}

	// Повторный вызов идемпотентен: отзывать больше некого.
	again := deviceRequest(t, srv, http.MethodPost, "/api/devices/revoke-others", "", currentToken)
	if again.Code != http.StatusOK {
		t.Fatalf("second revoke-others status = %d, want 200: %s", again.Code, again.Body)
	}
	var second struct {
		Revoked int64 `json:"revoked"`
	}
	if err := json.Unmarshal(again.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode second revoke-others %q: %v", again.Body, err)
	}
	if second.Revoked != 0 {
		t.Errorf("second revoked = %d, want 0", second.Revoked)
	}
}

func TestDeviceRoutesRequireSessionAndCSRF(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	routes := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "rename", method: http.MethodPatch, path: "/api/devices/1", body: `{"name":"Кухня"}`},
		{name: "revoke others", method: http.MethodPost, path: "/api/devices/revoke-others"},
	}
	for _, route := range routes {
		t.Run(route.name+" without session", func(t *testing.T) {
			t.Parallel()
			rec := deviceRequest(t, srv, route.method, route.path, route.body, "")
			assertErrorCode(t, rec, http.StatusUnauthorized, "unauthorized")
		})
		t.Run(route.name+" without CSRF", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), route.method, route.path, strings.NewReader(route.body))
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			assertErrorCode(t, rec, http.StatusForbidden, "forbidden")
		})
	}
}
