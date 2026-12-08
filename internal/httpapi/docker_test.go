package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"bellhop/internal/dockerx"
	"bellhop/internal/errs"
	"bellhop/internal/httpapi"
)

// Ошибки подменного Docker для проверок маршрутов.
var (
	errFakeDockerList   = errors.New("daemon is down")
	errFakeDockerAction = errors.New("conflict")
	errFakeDockerLogs   = errors.New("logs are broken")
)

// fakeDocker — подменный Docker API для маршрутов панели.
type fakeDocker struct {
	containers []dockerx.Container
	listErr    error
	available  bool
	actionErr  error
	logs       string
	logsErr    error
	actionID   string
	action     dockerx.Action
	logsTail   int
	logsCalls  int
}

// Containers отдаёт заданный список.
func (f *fakeDocker) Containers(context.Context) ([]dockerx.Container, error) {
	return f.containers, f.listErr
}

// Action записывает вызов.
func (f *fakeDocker) Action(_ context.Context, id string, action dockerx.Action) error {
	f.actionID, f.action = id, action

	return f.actionErr
}

// Logs отдаёт заданный поток и запоминает tail.
func (f *fakeDocker) Logs(_ context.Context, _ string, tail int) (io.ReadCloser, error) {
	f.logsTail = tail
	f.logsCalls++

	return f.openLogs()
}

// Available отдаёт заданную доступность.
func (f *fakeDocker) Available(context.Context) bool {
	return f.available
}

// openLogs общий конструктор потока логов.
func (f *fakeDocker) openLogs() (io.ReadCloser, error) {
	if f.logsErr != nil {
		return nil, f.logsErr
	}

	return io.NopCloser(strings.NewReader(f.logs)), nil
}

// fakeDockerSnapshot дополнительно реализует SnapshotLogger.
type fakeDockerSnapshot struct {
	*fakeDocker
	snapshotTail int
}

// LogsSnapshot отдаёт конечный поток и запоминает tail.
func (f *fakeDockerSnapshot) LogsSnapshot(_ context.Context, _ string, tail int) (io.ReadCloser, error) {
	f.snapshotTail = tail

	return f.openLogs()
}

// newDockerHandler собирает сервер с подменным Docker.
func newDockerHandler(t *testing.T, api dockerx.API) http.Handler {
	t.Helper()

	deps := testDeps(t)
	deps.Docker = api

	return httpapi.New(deps).Handler()
}

// dockerRequest выполняет запрос с cookie сессии.
func dockerRequest(t *testing.T, handler http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, path, http.NoBody)
	req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: "session-token"})

	return doRequest(handler, req)
}

// TestDockerContainersList проверяет список и JSON-поля.
func TestDockerContainersList(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{
		available: true,
		containers: []dockerx.Container{
			{ID: "abc", Name: "web", Image: "nginx", State: "running", Health: "healthy",
				Project: "shop", CPU: 12.5, MemUsed: 1024, MemMax: 4096, Ports: []string{"80/tcp"}},
		},
	}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	items := decodeJSON[[]dockerx.Container](t, rec)
	if len(items) != 1 || items[0].Name != "web" || items[0].CPU != 12.5 {
		t.Fatalf("items = %+v", items)
	}
}

// TestDockerContainersEmptyIsArray проверяет, что пустой список — это [].
func TestDockerContainersEmptyIsArray(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != "[]" {
		t.Fatalf("body = %q, want []", body)
	}
}

// TestDockerListFailureIsUnavailable проверяет 503 при сбое демона.
func TestDockerListFailureIsUnavailable(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true, listErr: errFakeDockerList}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers")
	expectDockerError(t, rec, http.StatusServiceUnavailable, "docker_unavailable")
}

// TestDockerUnavailable проверяет 503 на всех маршрутах при nil и лежащем API.
func TestDockerUnavailable(t *testing.T) {
	t.Parallel()

	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/docker/containers"},
		{http.MethodPost, "/api/docker/containers/abc/start"},
		{http.MethodGet, "/api/docker/containers/abc/logs"},
		{http.MethodGet, "/api/stream/docker/abc/logs"},
	}
	apis := []struct {
		name string
		api  dockerx.API
	}{
		{name: "nil", api: nil},
		{name: "down", api: &fakeDocker{available: false}},
	}
	for _, testAPI := range apis {
		t.Run(testAPI.name, func(t *testing.T) {
			t.Parallel()
			handler := newDockerHandler(t, testAPI.api)
			for _, route := range routes {
				rec := dockerRequest(t, handler, route.method, route.path)
				expectDockerError(t, rec, http.StatusServiceUnavailable, "docker_unavailable")
			}
		})
	}
}

// TestDockerActions проверяет 204 и выбранное действие.
func TestDockerActions(t *testing.T) {
	t.Parallel()

	for _, action := range []dockerx.Action{dockerx.ActionStart, dockerx.ActionStop, dockerx.ActionRestart} {
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			api := &fakeDocker{available: true}
			handler := newDockerHandler(t, api)
			rec := dockerRequest(t, handler, http.MethodPost, "/api/docker/containers/abc/"+string(action))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
			}
			if rec.Body.Len() != 0 {
				t.Errorf("body = %q, want empty", rec.Body.String())
			}
			if api.actionID != "abc" || api.action != action {
				t.Errorf("action = %q on %q, want %q on abc", api.action, api.actionID, action)
			}
		})
	}
}

// TestDockerActionUnknown проверяет 422 без обращения к демону.
func TestDockerActionUnknown(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodPost, "/api/docker/containers/abc/pause")
	expectDockerError(t, rec, http.StatusUnprocessableEntity, "bad_action")
	if api.actionID != "" {
		t.Errorf("daemon was called for %q", api.action)
	}
}

// TestDockerActionFailure проверяет 502 при ошибке демона.
func TestDockerActionFailure(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true, actionErr: errFakeDockerAction}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodPost, "/api/docker/containers/abc/restart")
	expectDockerError(t, rec, http.StatusBadGateway, "docker_action")
}

// TestDockerLogsText проверяет text/plain и переданный tail.
func TestDockerLogsText(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true, logs: "one\ntwo\n"}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers/abc/logs?tail=50")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", ct)
	}
	if body := rec.Body.String(); body != "one\ntwo\n" {
		t.Errorf("body = %q", body)
	}
	if api.logsTail != 50 {
		t.Errorf("tail = %d, want 50", api.logsTail)
	}
}

// TestDockerLogsTailClamped проверяет зажим tail в 1..2000.
func TestDockerLogsTailClamped(t *testing.T) {
	t.Parallel()

	tests := []struct {
		query string
		want  int
	}{
		{query: "", want: 200},
		{query: "?tail=7", want: 7},
		{query: "?tail=0", want: 1},
		{query: "?tail=-5", want: 1},
		{query: "?tail=99999", want: 2000},
	}
	for _, test := range tests {
		t.Run(test.query, func(t *testing.T) {
			t.Parallel()
			api := &fakeDocker{available: true}
			rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers/abc/logs"+test.query)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if api.logsTail != test.want {
				t.Errorf("tail = %d, want %d", api.logsTail, test.want)
			}
		})
	}
}

// TestDockerLogsSnapshot проверяет использование SnapshotLogger.
func TestDockerLogsSnapshot(t *testing.T) {
	t.Parallel()

	api := &fakeDockerSnapshot{fakeDocker: &fakeDocker{available: true, logs: "snapshot\n"}}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers/abc/logs?tail=12")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if api.snapshotTail != 12 {
		t.Errorf("snapshot tail = %d, want 12", api.snapshotTail)
	}
	if api.logsCalls != 0 {
		t.Errorf("Logs was called %d times, want only LogsSnapshot", api.logsCalls)
	}
}

// TestDockerLogsUnknown проверяет 404 для неизвестного контейнера.
func TestDockerLogsUnknown(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true, logsErr: fmt.Errorf("no such container: %w", errs.ErrNotFound)}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers/missing/logs")
	expectDockerError(t, rec, http.StatusNotFound, "docker_container")
}

// TestDockerLogsFailure проверяет 502 при сбое чтения логов.
func TestDockerLogsFailure(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true, logsErr: errFakeDockerLogs}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/docker/containers/abc/logs")
	expectDockerError(t, rec, http.StatusBadGateway, "docker_logs")
}

// TestDockerLogsStream проверяет SSE-кадры и переигрывание ста строк.
func TestDockerLogsStream(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true, logs: "alpha\nbeta\n"}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/stream/docker/abc/logs")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	body := rec.Body.String()
	for _, line := range []string{"alpha", "beta"} {
		frame := "event: line\ndata: {\"line\":\"" + line + "\"}\n\n"
		if !strings.Contains(body, frame) {
			t.Errorf("body missing frame %q:\n%s", frame, body)
		}
	}
	if api.logsTail != 100 {
		t.Errorf("replay tail = %d, want 100", api.logsTail)
	}
}

// TestDockerLogsStreamUnknown проверяет 404 до начала SSE.
func TestDockerLogsStreamUnknown(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true, logsErr: fmt.Errorf("no such container: %w", errs.ErrNotFound)}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, "/api/stream/docker/missing/logs")
	expectDockerError(t, rec, http.StatusNotFound, "docker_container")
	if strings.Contains(rec.Body.String(), "event:") {
		t.Errorf("error response contains SSE frames: %q", rec.Body.String())
	}
}

// TestDockerRoutesRequireSession проверяет 401 без cookie на всех маршрутах.
func TestDockerRoutesRequireSession(t *testing.T) {
	t.Parallel()

	handler := newDockerHandler(t, &fakeDocker{available: true})
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/docker/containers"},
		{http.MethodPost, "/api/docker/containers/abc/start"},
		{http.MethodGet, "/api/docker/containers/abc/logs"},
		{http.MethodGet, "/api/stream/docker/abc/logs"},
	}
	for _, route := range routes {
		req := httptest.NewRequestWithContext(t.Context(), route.method, route.path, http.NoBody)
		req.Header.Set("X-Requested-With", "bellhop")
		rec := doRequest(handler, req)
		expectDockerError(t, rec, http.StatusUnauthorized, "unauthorized")
	}
}

// expectDockerError проверяет статус и код ошибки в конверте.
func expectDockerError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()

	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if got := decodeJSON[errorCode](t, rec).Code; got != code {
		t.Errorf("code = %q, want %q", got, code)
	}
}

// TestDockerLogsRejectsBadTail проверяет 400 bad_limit на мусор в tail:
// молча отдавать 200 с дефолтом нельзя, демон не вызывается.
func TestDockerLogsRejectsBadTail(t *testing.T) {
	t.Parallel()

	for _, query := range []string{"?tail=abc", "?tail=1.5", "?tail=ten"} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()

			api := &fakeDocker{available: true}
			rec := dockerRequest(t, newDockerHandler(t, api),
				http.MethodGet, "/api/docker/containers/abc/logs"+query)
			expectDockerError(t, rec, http.StatusBadRequest, "bad_limit")
			if api.logsCalls != 0 {
				t.Errorf("daemon was called %d times, want no call", api.logsCalls)
			}
		})
	}
}

// TestDockerActionRejectsBlankID проверяет 400 bad_id на пустой/пробельный id
// до обращения к демону.
func TestDockerActionRejectsBlankID(t *testing.T) {
	t.Parallel()

	api := &fakeDocker{available: true}
	rec := dockerRequest(t, newDockerHandler(t, api), http.MethodPost, "/api/docker/containers/%20/start")
	expectDockerError(t, rec, http.StatusBadRequest, "bad_id")
	if api.actionID != "" {
		t.Errorf("daemon was called for %q, want no call", api.actionID)
	}
}

// TestDockerLogsRejectBlankID проверяет 400 bad_id на пробельный id в обеих
// ручках логов, как в actions, без обращения к демону.
func TestDockerLogsRejectBlankID(t *testing.T) {
	t.Parallel()

	routes := []string{"/api/docker/containers/%20/logs", "/api/stream/docker/%20/logs"}
	for _, path := range routes {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			api := &fakeDocker{available: true}
			rec := dockerRequest(t, newDockerHandler(t, api), http.MethodGet, path)
			expectDockerError(t, rec, http.StatusBadRequest, "bad_id")
			if api.logsCalls != 0 {
				t.Errorf("daemon was called %d times, want no call", api.logsCalls)
			}
		})
	}
}
