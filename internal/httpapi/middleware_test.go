package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"bellhop/internal/metrics"
)

// newLoggingServer возвращает сервер с логгером, пишущим в buf.
func newLoggingServer(t *testing.T, buf *bytes.Buffer) *Server {
	t.Helper()

	return New(withScriptDeps(t, Deps{
		Version: "test-1",
		Logger:  slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Broker:  NewBroker(),
		Metrics: metrics.NewSampler(),
		Rollups: &fakeHistory{},
		Auth:    stubAuth{},
	}))
}

func TestPanicReturnsJSONError(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	srv := newLoggingServer(t, &logs)
	srv.mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic("boom") })

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/panic", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "internal" || body.Message != "internal error" {
		t.Errorf("body = %+v, want internal error envelope", body)
	}

	got := logs.String()
	for _, want := range []string{"msg=panic", "stack=", "status=500", "request_id="} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q:\n%s", want, got)
		}
	}
}

func TestPanicAfterResponseStartedAborts(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	srv := newLoggingServer(t, &logs)
	srv.mux.HandleFunc("GET /stream", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte("partial")); err != nil {
			t.Fatalf("write: %v", err)
		}
		panic("boom after write")
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/stream", nil)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		srv.Handler().ServeHTTP(rec, req)
	}()

	err, ok := recovered.(error)
	if !ok || !errors.Is(err, http.ErrAbortHandler) {
		t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "partial" {
		t.Errorf("body = %q, want %q: no JSON envelope after the stream started", got, "partial")
	}
	got := logs.String()
	for _, want := range []string{"msg=panic", "path=/stream", "status=200"} {
		if !strings.Contains(got, want) {
			t.Errorf("access log missing %q for aborted stream:\n%s", want, got)
		}
	}
}

// newCSRFHandler собирает обработчик с публичным хостом панели.
func newCSRFHandler(t *testing.T, publicOrigin string) http.Handler {
	t.Helper()

	return New(withScriptDeps(t, Deps{
		Version:      "test-1",
		Broker:       NewBroker(),
		Metrics:      metrics.NewSampler(),
		Rollups:      &fakeHistory{},
		Auth:         stubAuth{},
		PublicOrigin: publicOrigin,
	})).Handler()
}

// TestMutationCSRFContract проверяет требование X-Requested-With и сверку
// Origin с Host для изменяющих запросов.
func TestMutationCSRFContract(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		public string
		header bool
		origin string
		host   string
		want   int
	}{
		{name: "no header", want: http.StatusForbidden},
		{name: "header only", header: true, want: http.StatusOK},
		{name: "matching origin", header: true, origin: "https://example.com", want: http.StatusOK},
		{name: "mismatched origin", header: true, origin: "https://evil.example", want: http.StatusForbidden},
		{name: "public origin matches", public: "bellhop.test", header: true, origin: "https://bellhop.test", want: http.StatusOK},
		{name: "origin null is rejected", header: true, origin: "null", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			handler := newCSRFHandler(t, tt.public)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
				strings.NewReader(`{"token":"pair-token"}`))
			if tt.header {
				req.Header.Set(apiHeaderName, apiHeaderValue)
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.host != "" {
				req.Host = tt.host
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.want, rec.Body)
			}
			if tt.want == http.StatusForbidden {
				var body errorBody
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if body.Code != "forbidden" {
					t.Errorf("code = %q, want forbidden", body.Code)
				}
			}
		})
	}
}

// TestReadRequestsIgnoreCSRFContract проверяет, что GET без заголовка и Origin
// проходит: SSE и чтение состояние не меняют.
func TestReadRequestsIgnoreCSRFContract(t *testing.T) {
	t.Parallel()

	handler := newCSRFHandler(t, "")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want 200", rec.Code)
	}
}
