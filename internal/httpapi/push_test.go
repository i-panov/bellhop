package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bellhop/internal/metrics"
	"bellhop/internal/push"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// fakeSubscription — подписка, принятая поддельным сервисом.
type fakeSubscription struct {
	deviceID int64
	sub      push.Subscription
}

// fakePusher — Pusher без сети: запоминает подписки и уведомления.
type fakePusher struct {
	mu           sync.Mutex
	publicKey    string
	err          error
	subscribed   []fakeSubscription
	unsubscribed []string
	payloads     []push.Payload
}

// PublicKey отдаёт заданный ключ.
func (f *fakePusher) PublicKey() string {
	return f.publicKey
}

// Subscribe запоминает подписку.
func (f *fakePusher) Subscribe(_ context.Context, deviceID int64, sub push.Subscription) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.subscribed = append(f.subscribed, fakeSubscription{deviceID: deviceID, sub: sub})

	return nil
}

// Unsubscribe запоминает endpoint.
func (f *fakePusher) Unsubscribe(_ context.Context, endpoint string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.unsubscribed = append(f.unsubscribed, endpoint)

	return nil
}

// NotifyAsync запоминает уведомление.
func (f *fakePusher) NotifyAsync(p push.Payload) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.payloads = append(f.payloads, p)
}

// subscriptions копирует принятые подписки.
func (f *fakePusher) subscriptions() []fakeSubscription {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]fakeSubscription(nil), f.subscribed...)
}

// unsubscribeCalls копирует принятые отписки.
func (f *fakePusher) unsubscribeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.unsubscribed...)
}

// notifications копирует отправленные уведомления.
func (f *fakePusher) notifications() []push.Payload {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]push.Payload(nil), f.payloads...)
}

// newPushServer собирает сервер с поддельным push-сервисом.
func newPushServer(t *testing.T, pusher Pusher) (*Server, *store.Store) {
	t.Helper()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	srv := New(Deps{
		Version:  "test-1",
		Broker:   NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  &fakeHistory{},
		Auth:     stubAuth{},
		Store:    st,
		Registry: scripts.NewRegistry(t.TempDir()),
		Runner:   scripts.NewRunner(&fakeExecutor{}, scripts.Config{LogDir: t.TempDir()}),
		Push:     pusher,
	})

	return srv, st
}

// waitPushPayloads ждёт, пока сервис получит want уведомлений.
func waitPushPayloads(t *testing.T, pusher *fakePusher, want int) []push.Payload {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if items := pusher.notifications(); len(items) >= want {
			return items
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("push notifications = %v, want %d", pusher.notifications(), want)

	return nil
}

func TestPushRoutesRequireSession(t *testing.T) {
	t.Parallel()

	srv, _ := newPushServer(t, &fakePusher{publicKey: "test-key"})
	paths := []struct{ method, path, body string }{
		{http.MethodGet, "/api/push/vapid", ""},
		{http.MethodPost, "/api/push/subscribe", `{"endpoint":"https://push.example/1","p256dh":"k","auth":"a"}`},
		{http.MethodDelete, "/api/push/subscribe", `{"endpoint":"https://push.example/1"}`},
	}
	for _, item := range paths {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), item.method, item.path, strings.NewReader(item.body))
		req.Header.Set("X-Requested-With", "bellhop")
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want 401", item.method, item.path, rec.Code)
		}
	}
}

func TestPushVAPIDReturnsPublicKey(t *testing.T) {
	t.Parallel()

	srv, _ := newPushServer(t, &fakePusher{publicKey: "test-key"})
	rec := doScriptRequest(t, srv.Handler(), http.MethodGet, "/api/push/vapid", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if got := decodeScriptBody[vapidBody](t, rec); got.PublicKey != "test-key" {
		t.Errorf("publicKey = %q, want test-key", got.PublicKey)
	}
}

func TestPushUnavailableWithoutService(t *testing.T) {
	t.Parallel()

	srv, _ := newPushServer(t, nil)
	requests := []struct{ method, path, body string }{
		{http.MethodGet, "/api/push/vapid", ""},
		{http.MethodPost, "/api/push/subscribe", `{"endpoint":"https://push.example/1","p256dh":"k","auth":"a"}`},
		{http.MethodDelete, "/api/push/subscribe", `{"endpoint":"https://push.example/1"}`},
	}
	for _, item := range requests {
		rec := doScriptRequest(t, srv.Handler(), item.method, item.path, item.body)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s status = %d, want 503", item.method, item.path, rec.Code)
			continue
		}
		if got := decodeScriptBody[errorBody](t, rec).Code; got != codePushUnavailable {
			t.Errorf("%s %s code = %q, want %s", item.method, item.path, got, codePushUnavailable)
		}
	}
}

func TestPushSubscribeStoresSubscription(t *testing.T) {
	t.Parallel()

	pusher := &fakePusher{publicKey: "test-key"}
	srv, _ := newPushServer(t, pusher)
	body := `{"endpoint":"https://push.example/sub/1","p256dh":"browser-key","auth":"browser-auth"}`
	rec := doScriptRequest(t, srv.Handler(), http.MethodPost, "/api/push/subscribe", body)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body)
	}
	items := pusher.subscriptions()
	if len(items) != 1 {
		t.Fatalf("subscriptions = %+v, want one", items)
	}
	if items[0].deviceID != 1 {
		t.Errorf("deviceID = %d, want 1", items[0].deviceID)
	}
	want := push.Subscription{Endpoint: "https://push.example/sub/1", P256dh: "browser-key", Auth: "browser-auth"}
	if items[0].sub != want {
		t.Errorf("subscription = %+v, want %+v", items[0].sub, want)
	}
}

func TestPushSubscribeRejectsMalformed(t *testing.T) {
	t.Parallel()

	pusher := &fakePusher{publicKey: "test-key"}
	srv, _ := newPushServer(t, pusher)
	bodies := []string{
		`{"endpoint":"https://push.example/sub/1","p256dh":"browser-key"}`,
		`{"endpoint":"","p256dh":"browser-key","auth":"browser-auth"}`,
		`{"endpoint":"not a url","p256dh":"browser-key","auth":"browser-auth"}`,
		`{"endpoint":"http://push.example/sub/1","p256dh":"browser-key","auth":"browser-auth"}`,
	}
	for _, body := range bodies {
		rec := doScriptRequest(t, srv.Handler(), http.MethodPost, "/api/push/subscribe", body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("body %s status = %d, want 422", body, rec.Code)
			continue
		}
		if got := decodeScriptBody[errorBody](t, rec).Code; got != "bad_subscription" {
			t.Errorf("body %s code = %q, want bad_subscription", body, got)
		}
	}
	if len(pusher.subscriptions()) != 0 {
		t.Errorf("subscriptions = %+v, want none stored", pusher.subscriptions())
	}

	rec := doScriptRequest(t, srv.Handler(), http.MethodPost, "/api/push/subscribe", "{")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("broken json status = %d, want 400", rec.Code)
	}
}

func TestPushUnsubscribeIsIdempotent(t *testing.T) {
	t.Parallel()

	pusher := &fakePusher{publicKey: "test-key"}
	srv, _ := newPushServer(t, pusher)
	body := `{"endpoint":"https://push.example/sub/1"}`
	for range 2 {
		rec := doScriptRequest(t, srv.Handler(), http.MethodDelete, "/api/push/subscribe", body)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body)
		}
	}
	rec := doScriptRequest(t, srv.Handler(), http.MethodDelete, "/api/push/subscribe", `{"endpoint":""}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("empty endpoint status = %d, want 422", rec.Code)
	}
}

func TestRunNotificationQueued(t *testing.T) {
	t.Parallel()

	pusher := &fakePusher{publicKey: "test-key"}
	srv, st := newPushServer(t, pusher)
	script, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "Backup", Kind: scripts.KindPath, Path: writeScriptFile(t, srv.deps.Registry.Dir(), "backup.sh"), Enabled: true, Notify: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}

	runID := runScript(t, srv, script.ID)
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusSuccess {
		t.Fatalf("run status = %q, want success", run.Status)
	}

	items := waitPushPayloads(t, pusher, 1)
	if len(items) != 1 {
		t.Fatalf("notifications = %+v, want one", items)
	}
	got := items[0]
	if got.Title != notifySuccessTitle {
		t.Errorf("title = %q, want %q", got.Title, notifySuccessTitle)
	}
	if got.URL != "/runs/"+strconv.FormatInt(runID, 10) {
		t.Errorf("url = %q, want /runs/%d", got.URL, runID)
	}
	if !strings.HasPrefix(got.Body, "Backup · код 0 · ") {
		t.Errorf("body = %q, want script name, code and duration", got.Body)
	}
}

func TestRunNotificationFailureTitle(t *testing.T) {
	t.Parallel()

	pusher := &fakePusher{publicKey: "test-key"}
	srv, _ := newPushServer(t, pusher)
	started := time.Now().UTC()
	script := scripts.Script{ID: 3, Name: "Backup", Notify: true}
	run := scripts.Run{
		ID: 9, ScriptID: script.ID, Status: scripts.StatusFailed, ExitCode: 2,
		StartedAt: started, FinishedAt: started.Add(63 * time.Second),
	}

	srv.notifyRunFinished(&script, &run)

	items := pusher.notifications()
	if len(items) != 1 {
		t.Fatalf("notifications = %+v, want one", items)
	}
	if items[0].Title != notifyFailedTitle {
		t.Errorf("title = %q, want %q", items[0].Title, notifyFailedTitle)
	}
	if items[0].Body != "Backup · код 2 · 1m 3s" {
		t.Errorf("body = %q, want %q", items[0].Body, "Backup · код 2 · 1m 3s")
	}
	if items[0].URL != "/runs/9" {
		t.Errorf("url = %q, want /runs/9", items[0].URL)
	}
}

func TestRunNotificationSkippedWithoutPush(t *testing.T) {
	t.Parallel()

	srv, _ := newPushServer(t, nil)
	script := scripts.Script{ID: 3, Name: "Backup", Notify: true}
	run := scripts.Run{ID: 9, Status: scripts.StatusSuccess}

	srv.notifyRunFinished(&script, &run)
}

func TestFormatRunDuration(t *testing.T) {
	t.Parallel()

	cases := []struct {
		duration time.Duration
		want     string
	}{
		{-time.Second, "0s"},
		{0, "0s"},
		{1500 * time.Millisecond, "2s"},
		{63 * time.Second, "1m 3s"},
		{time.Hour + 2*time.Minute + 9*time.Second, "1h 2m 9s"},
	}
	for _, item := range cases {
		if got := formatRunDuration(item.duration); got != item.want {
			t.Errorf("formatRunDuration(%s) = %q, want %q", item.duration, got, item.want)
		}
	}
}

func TestPushUnsubscribeAcceptsQueryEndpoint(t *testing.T) {
	t.Parallel()

	pusher := &fakePusher{publicKey: "test-key"}
	srv, _ := newPushServer(t, pusher)
	fromQuery := "https://push.example/query"
	rec := doScriptRequest(t, srv.Handler(), http.MethodDelete,
		"/api/push/subscribe?endpoint="+url.QueryEscape(fromQuery), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("query delete status = %d, want 204: %s", rec.Code, rec.Body)
	}

	fromBody := "https://push.example/body"
	rec = doScriptRequest(t, srv.Handler(), http.MethodDelete,
		"/api/push/subscribe?endpoint="+url.QueryEscape(fromQuery),
		`{"endpoint":"`+fromBody+`"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("body delete status = %d, want 204: %s", rec.Code, rec.Body)
	}

	want := []string{fromQuery, fromBody}
	if got := pusher.unsubscribeCalls(); !slices.Equal(got, want) {
		t.Errorf("unsubscribed = %v, want %v (body must win over query)", got, want)
	}
}
