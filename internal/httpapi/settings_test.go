package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bellhop/internal/metrics"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// errSettingsGone — подменный сбой хранилища настроек.
var errSettingsGone = errors.New("fake settings failure")

// newSettingsServer собирает сервер с временной базой: Deps.Settings по
// умолчанию берётся из Deps.Store, поэтому проверяется и эта связка.
func newSettingsServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "settings.db"))

	return New(Deps{
		Version:  "test-1",
		Broker:   NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  emptyHistory{},
		Auth:     stubAuth{},
		Store:    st,
		Registry: scripts.NewRegistry([]string{t.TempDir()}),
		Runner:   scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()}),
	}), st
}

// settingsDo выполняет запрос настроек. withSession добавляет cookie сессии,
// csrf — обязательный для изменяющих запросов заголовок.
func settingsDo(t *testing.T, srv *Server, method, path, body string, withSession, csrf bool) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if withSession {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	}
	if csrf {
		req.Header.Set("X-Requested-With", "bellhop")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	return rec
}

// assertErrorCode проверяет статус и код ошибки в конверте.
func assertErrorCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()

	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	if body.Code != code {
		t.Errorf("code = %q, want %q", body.Code, code)
	}
}

func TestSettingsRequireSession(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	t.Run("GET", func(t *testing.T) {
		t.Parallel()
		assertErrorCode(t, settingsDo(t, srv, http.MethodGet, "/api/settings", "", false, false),
			http.StatusUnauthorized, "unauthorized")
	})
	t.Run("PUT", func(t *testing.T) {
		t.Parallel()
		assertErrorCode(t, settingsDo(t, srv, http.MethodPut, "/api/settings/metrics",
			`{"intervalSec":10}`, false, true), http.StatusUnauthorized, "unauthorized")
	})
}

// TestSetMetricsRequiresCSRF проверяет общий CSRF-контракт: без
// X-Requested-With изменяющий запрос отклоняется до обработчика.
func TestSetMetricsRequiresCSRF(t *testing.T) {
	t.Parallel()

	srv, st := newSettingsServer(t)
	assertErrorCode(t, settingsDo(t, srv, http.MethodPut, "/api/settings/metrics",
		`{"intervalSec":10}`, true, false), http.StatusForbidden, "forbidden")

	if _, found, err := st.MetricsInterval(t.Context()); err != nil || found {
		t.Errorf("setting was saved without CSRF: found = %v, err = %v", found, err)
	}
}

func TestSetMetricsPersistsAndReloadsSampler(t *testing.T) {
	t.Parallel()

	srv, st := newSettingsServer(t)
	rec := settingsDo(t, srv, http.MethodPut, "/api/settings/metrics", `{"intervalSec":10}`, true, true)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204: %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); body != "" {
		t.Errorf("PUT body = %q, want empty", body)
	}

	seconds, found, err := st.MetricsInterval(t.Context())
	if err != nil {
		t.Fatalf("MetricsInterval() error = %v", err)
	}
	if !found || seconds != 10 {
		t.Errorf("stored interval = (%d, %v), want (10, true)", seconds, found)
	}
	if got := srv.deps.Metrics.CurrentInterval(); got != 10*time.Second {
		t.Errorf("sampler interval = %v, want 10s", got)
	}

	getRec := settingsDo(t, srv, http.MethodGet, "/api/settings", "", true, false)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getRec.Code)
	}
	if got := strings.TrimSpace(getRec.Body.String()); got != `{"metricsIntervalSec":10}` {
		t.Errorf("GET body = %q, want metricsIntervalSec 10", got)
	}
}

func TestSetMetricsRejectsInvalidInterval(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	for _, body := range []string{
		`{"intervalSec":0}`,
		`{"intervalSec":1}`,
		`{"intervalSec":3}`,
		`{"intervalSec":7}`,
		`{"intervalSec":3600}`,
		`{"intervalSec":-5}`,
		`{}`,
		`{"intervalSec":null}`,
		`null`,
	} {
		rec := settingsDo(t, srv, http.MethodPut, "/api/settings/metrics", body, true, true)
		assertErrorCode(t, rec, http.StatusUnprocessableEntity, "invalid_interval")
	}
	if got := srv.deps.Metrics.CurrentInterval(); got != 5*time.Second {
		t.Errorf("sampler interval = %v, want unchanged 5s", got)
	}
}

func TestSetMetricsRejectsBadJSON(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	assertErrorCode(t, settingsDo(t, srv, http.MethodPut, "/api/settings/metrics", "{", true, true),
		http.StatusBadRequest, "bad_json")
}

// TestSettingsFallsBackToSampler проверяет, что при пустой настройке API
// отдаёт действующий период сэмплера.
func TestSettingsFallsBackToSampler(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	srv.deps.Metrics.SetInterval(30 * time.Second)

	rec := settingsDo(t, srv, http.MethodGet, "/api/settings", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body settingsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.MetricsIntervalSec != 30 {
		t.Errorf("metricsIntervalSec = %d, want 30", body.MetricsIntervalSec)
	}
}

// stubSettings — подменное хранилище настроек: проверяет, что Deps.Settings
// важнее Deps.Store.
type stubSettings struct {
	seconds int
	found   bool
	err     error
	saved   int
}

// MetricsInterval отдаёт заготовленное значение.
func (stub *stubSettings) MetricsInterval(context.Context) (int, bool, error) {
	return stub.seconds, stub.found, stub.err
}

// SetMetricsInterval запоминает сохранённое значение.
func (stub *stubSettings) SetMetricsInterval(_ context.Context, seconds int) error {
	stub.saved = seconds

	return nil
}

func TestSettingsUsesInjectedStore(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	stub := &stubSettings{seconds: 30, found: true}
	srv.deps.Settings = stub

	rec := settingsDo(t, srv, http.MethodGet, "/api/settings", "", true, false)
	var body settingsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.MetricsIntervalSec != 30 {
		t.Errorf("metricsIntervalSec = %d, want 30 from the injected store", body.MetricsIntervalSec)
	}

	putRec := settingsDo(t, srv, http.MethodPut, "/api/settings/metrics", `{"intervalSec":60}`, true, true)
	if putRec.Code != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204", putRec.Code)
	}
	if stub.saved != 60 {
		t.Errorf("saved interval = %d, want 60", stub.saved)
	}
}

// TestSettingsStoreError проверяет ответ 500, когда хранилище недоступно.
func TestSettingsStoreError(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	srv.deps.Settings = &stubSettings{err: errSettingsGone}
	assertErrorCode(t, settingsDo(t, srv, http.MethodGet, "/api/settings", "", true, false),
		http.StatusInternalServerError, "internal")
}
