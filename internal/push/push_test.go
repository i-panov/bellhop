package push_test

import (
	"bytes"
	"context"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bellhop/internal/push"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// testLogger возвращает логгер, пишущий в буфер: тесты проверяют, что сбои
// доставки не молчат.
func testLogger() (*slog.Logger, *bytes.Buffer) {
	buf := &bytes.Buffer{}

	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// newDevice регистрирует устройство и возвращает его ID.
func newDevice(t *testing.T, st *store.Store, name string) int64 {
	t.Helper()

	id, err := st.CreateDevice(t.Context(), name)
	if err != nil {
		t.Fatalf("create device %q: %v", name, err)
	}

	return id
}

// newBrowserKeys возвращает ключи подписки, которые браузер присылает вместе
// с endpoint: несжатый P-256 публичный ключ и 16 байт auth_secret.
func newBrowserKeys(t *testing.T) (string, string) {
	t.Helper()

	_, x, y, err := elliptic.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate browser key: %v", err)
	}
	public := elliptic.Marshal(elliptic.P256(), x, y)
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}

	return base64.RawURLEncoding.EncodeToString(public),
		base64.RawURLEncoding.EncodeToString(secret)
}

// capturedPush — запрос, дошедший до поддельного push-сервиса.
type capturedPush struct {
	method        string
	contentCoding string
	authorization string
	ttl           string
	urgency       string
	body          []byte
}

// captureEndpoint поднимает push-сервис с заданным кодом ответа и отдаёт
// канал полученных запросов.
func captureEndpoint(t *testing.T, status int) (*httptest.Server, <-chan capturedPush) {
	t.Helper()

	received := make(chan capturedPush, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read push body: %v", err)

			return
		}
		received <- capturedPush{
			method:        r.Method,
			contentCoding: r.Header.Get("Content-Encoding"),
			authorization: r.Header.Get("Authorization"),
			ttl:           r.Header.Get("TTL"),
			urgency:       r.Header.Get("Urgency"),
			body:          body,
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)

	return server, received
}

func TestSubscribeUpsertsByEndpoint(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	phone := newDevice(t, st, "phone")
	tablet := newDevice(t, st, "tablet")
	logger, _ := testLogger()
	svc := push.NewService(st, push.Keys{Public: "pub", Private: "priv"}, logger)
	endpoint := "https://push.example/sub/abc"

	if err := svc.Subscribe(t.Context(), phone, push.Subscription{
		Endpoint: endpoint, P256dh: "p256dh-1", Auth: "auth-1",
	}); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	items, err := st.PushSubscriptions(t.Context())
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(items) != 1 || items[0].DeviceID != phone || items[0].P256dh != "p256dh-1" {
		t.Fatalf("subscriptions = %+v, want one row for phone", items)
	}

	// Тот же endpoint с новыми ключами и другим устройством не должен
	// добавлять вторую строку: ключ подписки — endpoint.
	if err := svc.Subscribe(t.Context(), tablet, push.Subscription{
		Endpoint: endpoint, P256dh: "p256dh-2", Auth: "auth-2",
	}); err != nil {
		t.Fatalf("second Subscribe() error = %v", err)
	}
	items, err = st.PushSubscriptions(t.Context())
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("subscriptions = %+v, want one row after upsert", items)
	}
	if items[0].DeviceID != tablet || items[0].P256dh != "p256dh-2" || items[0].Auth != "auth-2" {
		t.Errorf("upserted subscription = %+v, want tablet with new keys", items[0])
	}

	if err := svc.Unsubscribe(t.Context(), endpoint); err != nil {
		t.Fatalf("Unsubscribe() error = %v", err)
	}
	if err := svc.Unsubscribe(t.Context(), endpoint); err != nil {
		t.Fatalf("second Unsubscribe() error = %v, want idempotent", err)
	}
	items, err = st.PushSubscriptions(t.Context())
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(items) != 0 {
		t.Errorf("subscriptions = %+v, want none after unsubscribe", items)
	}
}

func TestNotifyDeliversEncryptedPayload(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	deviceID := newDevice(t, st, "phone")
	keys, err := push.EnsureKeys(t.Context(), st)
	if err != nil {
		t.Fatalf("EnsureKeys() error = %v", err)
	}
	logger, _ := testLogger()
	svc := push.NewService(st, keys, logger)
	// Тестовый endpoint — локальный httptest-сервер.
	svc.AllowPrivateEndpoints = true
	server, received := captureEndpoint(t, http.StatusCreated)
	p256dh, auth := newBrowserKeys(t)
	if err := svc.Subscribe(t.Context(), deviceID, push.Subscription{
		Endpoint: server.URL, P256dh: p256dh, Auth: auth,
	}); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	payload := push.Payload{
		Title: "Скрипт завершён",
		Body:  "Backup · код 0 · 1s",
		URL:   "/runs/7",
	}

	if err := svc.Notify(t.Context(), payload); err != nil {
		t.Fatalf("Notify() error = %v", err)
	}

	select {
	case got := <-received:
		if got.method != http.MethodPost {
			t.Errorf("method = %q, want POST", got.method)
		}
		if got.contentCoding != "aes128gcm" {
			t.Errorf("Content-Encoding = %q, want aes128gcm", got.contentCoding)
		}
		if !strings.HasPrefix(got.authorization, "vapid ") || !strings.Contains(got.authorization, "t=") {
			t.Errorf("Authorization = %q, want VAPID token", got.authorization)
		}
		if got.ttl != "300" {
			t.Errorf("TTL = %q, want 300", got.ttl)
		}
		if got.urgency != "normal" {
			t.Errorf("Urgency = %q, want normal", got.urgency)
		}
		if len(got.body) == 0 {
			t.Error("push body is empty, want encrypted payload")
		}
		if bytes.Contains(got.body, []byte(payload.Title)) {
			t.Error("push body contains plaintext title, want encryption")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("push endpoint received no request")
	}
}

func TestNotifyPrunesGoneSubscription(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	deviceID := newDevice(t, st, "phone")
	keys, err := push.EnsureKeys(t.Context(), st)
	if err != nil {
		t.Fatalf("EnsureKeys() error = %v", err)
	}
	svc := push.NewService(st, keys, nil)
	// Тестовый endpoint — локальный httptest-сервер.
	svc.AllowPrivateEndpoints = true
	server, received := captureEndpoint(t, http.StatusGone)
	p256dh, auth := newBrowserKeys(t)
	if err := svc.Subscribe(t.Context(), deviceID, push.Subscription{
		Endpoint: server.URL, P256dh: p256dh, Auth: auth,
	}); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	if err := svc.Notify(t.Context(), push.Payload{Title: "Готово"}); err != nil {
		t.Fatalf("Notify() error = %v", err)
	}
	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("push endpoint received no request")
	}
	items, err := st.PushSubscriptions(t.Context())
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(items) != 0 {
		t.Errorf("subscriptions = %+v, want gone endpoint pruned", items)
	}
}

func TestNotifyKeepsSubscriptionAfterServerError(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	deviceID := newDevice(t, st, "phone")
	keys, err := push.EnsureKeys(t.Context(), st)
	if err != nil {
		t.Fatalf("EnsureKeys() error = %v", err)
	}
	logger, logs := testLogger()
	svc := push.NewService(st, keys, logger)
	// Тестовый endpoint — локальный httptest-сервер.
	svc.AllowPrivateEndpoints = true
	server, received := captureEndpoint(t, http.StatusInternalServerError)
	p256dh, auth := newBrowserKeys(t)
	if err := svc.Subscribe(t.Context(), deviceID, push.Subscription{
		Endpoint: server.URL, P256dh: p256dh, Auth: auth,
	}); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	if err := svc.Notify(t.Context(), push.Payload{Title: "Готово"}); err != nil {
		t.Fatalf("Notify() error = %v", err)
	}
	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("push endpoint received no request")
	}
	items, err := st.PushSubscriptions(t.Context())
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(items) != 1 {
		t.Errorf("subscriptions = %+v, want the failed endpoint kept", items)
	}
	if !strings.Contains(logs.String(), "push rejected") {
		t.Errorf("log = %q, want a push rejected warning", logs.String())
	}
}

func TestEnsureKeysGeneratedOnceAndPersisted(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "bellhop.db")
	first := storetest.Open(t, path)
	keys, err := push.EnsureKeys(t.Context(), first)
	if err != nil {
		t.Fatalf("EnsureKeys() error = %v", err)
	}
	if keys.Public == "" || keys.Private == "" {
		t.Fatalf("EnsureKeys() = %+v, want both keys", keys)
	}
	if keys.Subject != "mailto:bellhop@localhost" {
		t.Errorf("Subject = %q, want mailto:bellhop@localhost", keys.Subject)
	}

	again, err := push.EnsureKeys(t.Context(), first)
	if err != nil {
		t.Fatalf("second EnsureKeys() error = %v", err)
	}
	if again.Public != keys.Public || again.Private != keys.Private {
		t.Fatalf("second EnsureKeys() = %+v, want the stored pair", again)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reopened, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := reopened.Close(); closeErr != nil {
			t.Errorf("close reopened store: %v", closeErr)
		}
	})
	afterRestart, err := push.EnsureKeys(t.Context(), reopened)
	if err != nil {
		t.Fatalf("EnsureKeys() after reopen error = %v", err)
	}
	if afterRestart.Public != keys.Public || afterRestart.Private != keys.Private {
		t.Errorf("EnsureKeys() after reopen = %+v, want the same keys", afterRestart)
	}
}

func TestEnsureKeysRegeneratesPartialPair(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	if err := st.SetSetting(context.Background(), "vapid_public", "orphan-public"); err != nil {
		t.Fatalf("seed setting: %v", err)
	}

	keys, err := push.EnsureKeys(t.Context(), st)
	if err != nil {
		t.Fatalf("EnsureKeys() error = %v", err)
	}
	if keys.Public == "" || keys.Private == "" || keys.Public == "orphan-public" {
		t.Errorf("EnsureKeys() = %+v, want a fresh complete pair", keys)
	}
}

func TestPublicKeyReturnsVAPIDPublic(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	svc := push.NewService(st, push.Keys{Public: "public-key", Private: "private-key"}, nil)
	if got := svc.PublicKey(); got != "public-key" {
		t.Errorf("PublicKey() = %q, want public-key", got)
	}
}

func TestPayloadJSONShape(t *testing.T) {
	t.Parallel()

	body, err := json.Marshal(push.Payload{Title: "Скрипт завершён", Body: "Backup · код 0 · 1s", URL: "/runs/7"})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	const want = `{"title":"Скрипт завершён","body":"Backup · код 0 · 1s","url":"/runs/7"}`
	if string(body) != want {
		t.Errorf("payload = %s, want %s", body, want)
	}
}

func TestNotifyAsyncDelivers(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	deviceID := newDevice(t, st, "phone")
	keys, err := push.EnsureKeys(t.Context(), st)
	if err != nil {
		t.Fatalf("EnsureKeys() error = %v", err)
	}
	svc := push.NewService(st, keys, nil)
	// Тестовый endpoint — локальный httptest-сервер.
	svc.AllowPrivateEndpoints = true
	server, received := captureEndpoint(t, http.StatusCreated)
	p256dh, auth := newBrowserKeys(t)
	if err := svc.Subscribe(t.Context(), deviceID, push.Subscription{
		Endpoint: server.URL, P256dh: p256dh, Auth: auth,
	}); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	svc.NotifyAsync(push.Payload{Title: "Готово", Body: "Backup", URL: "/runs/1"})

	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("async notification was not delivered")
	}
}

func TestEnsureKeysRegenerationPrunesSubscriptions(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	deviceID := newDevice(t, st, "phone")
	if _, err := push.EnsureKeys(t.Context(), st); err != nil {
		t.Fatalf("EnsureKeys() error = %v", err)
	}
	p256dh, auth := newBrowserKeys(t)
	if err := st.SavePushSubscription(t.Context(), deviceID, "https://push.example/old", p256dh, auth); err != nil {
		t.Fatalf("seed subscription: %v", err)
	}

	// Ломаем половину пары: следующий EnsureKeys должен сгенерировать новую
	// пару, а старые подписки при этом недействительны и удаляются.
	if err := st.DeleteSetting(context.Background(), "vapid_private"); err != nil {
		t.Fatalf("break key pair: %v", err)
	}
	if _, err := push.EnsureKeys(t.Context(), st); err != nil {
		t.Fatalf("EnsureKeys() after break error = %v", err)
	}
	items, err := st.PushSubscriptions(t.Context())
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(items) != 0 {
		t.Errorf("subscriptions = %+v, want pruned after key rotation", items)
	}
}
