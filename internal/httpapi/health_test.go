package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bellhop/internal/dockerx"
	"bellhop/internal/metrics"
)

// healthDocker — подменный Docker для /api/health: считает проверки
// доступности, чтобы тест увидел кэш.
type healthDocker struct {
	available bool
	calls     atomic.Int32
}

// Containers отдаёт пустой список.
func (fake *healthDocker) Containers(context.Context) ([]dockerx.Container, error) {
	return nil, nil
}

// Action ничего не делает.
func (fake *healthDocker) Action(context.Context, string, dockerx.Action) error {
	return nil
}

// Logs отдаёт пустой поток.
func (fake *healthDocker) Logs(context.Context, string, int) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

// Available запоминает вызов и отдаёт заданную доступность.
func (fake *healthDocker) Available(context.Context) bool {
	fake.calls.Add(1)

	return fake.available
}

// unavailablePasskeys — PasskeyAuth, сообщающий, что WebAuthn не настроен.
type unavailablePasskeys struct {
	*stubPasskeys
}

// PasskeyAvailable сообщает, что церемонии недоступны.
func (unavailablePasskeys) PasskeyAvailable() bool {
	return false
}

// healthRequest выполняет GET /api/health и разбирает ответ.
func healthRequest(t *testing.T, srv *Server) healthBody {
	t.Helper()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/health", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var body healthBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode health: %v", err)
	}

	return body
}

// newHealthServer собирает сервер с заданными необязательными зависимостями.
func newHealthServer(t *testing.T, docker dockerx.API, pusher Pusher, passkeys PasskeyAuth) *Server {
	t.Helper()

	return New(withScriptDeps(t, Deps{
		Version:  "test-1",
		Broker:   NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  &fakeHistory{},
		Auth:     stubAuth{},
		Docker:   docker,
		Push:     pusher,
		Passkeys: passkeys,
	}))
}

// TestHealthReportsSubsystems проверяет форму ответа и статусы настроенных
// подсистем.
func TestHealthReportsSubsystems(t *testing.T) {
	t.Parallel()

	srv := newHealthServer(t, &healthDocker{available: true}, &fakePusher{publicKey: "key"}, &stubPasskeys{})
	body := healthRequest(t, srv)

	if body.Status != "ok" || body.Version != "test-1" {
		t.Errorf("status/version = %q/%q, want ok/test-1", body.Status, body.Version)
	}
	if body.Subsystems.Docker != subsystemOK || body.Subsystems.Push != subsystemOK || body.Subsystems.Passkey != subsystemOK {
		t.Errorf("subsystems = %+v, want all ok", body.Subsystems)
	}
}

// TestHealthSubsystemStatuses проверяет disabled и unavailable.
func TestHealthSubsystemStatuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		docker   dockerx.API
		pusher   Pusher
		passkeys PasskeyAuth
		want     subsystemBody
	}{
		{
			name: "all disabled",
			want: subsystemBody{Docker: subsystemDisabled, Push: subsystemDisabled, Passkey: subsystemDisabled},
		},
		{
			name:   "docker unavailable",
			docker: &healthDocker{available: false},
			want:   subsystemBody{Docker: subsystemUnavailable, Push: subsystemDisabled, Passkey: subsystemDisabled},
		},
		{
			name:   "push configured",
			pusher: &fakePusher{publicKey: "key"},
			want:   subsystemBody{Docker: subsystemDisabled, Push: subsystemOK, Passkey: subsystemDisabled},
		},
		{
			name:     "passkey configured",
			passkeys: &stubPasskeys{},
			want:     subsystemBody{Docker: subsystemDisabled, Push: subsystemDisabled, Passkey: subsystemOK},
		},
		{
			name:     "passkey without webauthn",
			passkeys: unavailablePasskeys{stubPasskeys: &stubPasskeys{}},
			want:     subsystemBody{Docker: subsystemDisabled, Push: subsystemDisabled, Passkey: subsystemUnavailable},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body := healthRequest(t, newHealthServer(t, tt.docker, tt.pusher, tt.passkeys))
			if body.Subsystems != tt.want {
				t.Errorf("subsystems = %+v, want %+v", body.Subsystems, tt.want)
			}
		})
	}
}

// TestHealthCachesDockerProbe проверяет, что повторные запросы в пределах TTL
// не дёргают Docker, а после истечения — опрашивают снова.
func TestHealthCachesDockerProbe(t *testing.T) {
	t.Parallel()

	api := &healthDocker{available: true}
	srv := newHealthServer(t, api, nil, nil)
	now := time.Now()
	srv.healthNow = func() time.Time { return now }

	for range 3 {
		healthRequest(t, srv)
	}
	if calls := api.calls.Load(); calls != 1 {
		t.Fatalf("docker probes = %d, want 1 within the cache TTL", calls)
	}

	now = now.Add(srv.healthTTL + time.Second)
	healthRequest(t, srv)
	if calls := api.calls.Load(); calls != 2 {
		t.Fatalf("docker probes = %d, want 2 after the cache expired", calls)
	}
}
