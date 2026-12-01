package httpapi_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"bellhop/internal/httpapi"
	"bellhop/internal/metrics"
)

// stubRollups — пустая история метрик для тестов без базы.
type stubRollups struct{}

// History всегда отдаёт пустую историю.
func (stubRollups) History(context.Context, int64, int64, int64, int64) ([]metrics.Point, error) {
	return nil, nil
}

func TestHealthReturnsVersion(t *testing.T) {
	t.Parallel()

	srv := httpapi.New(testDeps(t))
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/health", nil)

	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Version != "test-1" {
		t.Errorf("version = %q", body.Version)
	}
}

func TestSPAMountKeepsAPI(t *testing.T) {
	t.Parallel()

	handler := httpapi.New(testDeps(t)).Handler()

	root := httptest.NewRecorder()
	handler.ServeHTTP(root, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil))
	if root.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", root.Code)
	}
	if ct := root.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("GET / Content-Type = %q, want text/html", ct)
	}
	requestID := root.Header().Get("X-Request-ID")
	if len(requestID) != 8 {
		t.Errorf("X-Request-Id = %q, want 8 hex chars", requestID)
	}
	if _, err := hex.DecodeString(requestID); err != nil {
		t.Errorf("X-Request-Id = %q is not hex: %v", requestID, err)
	}

	api := httptest.NewRecorder()
	handler.ServeHTTP(api, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/health", nil))
	if api.Code != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want 200", api.Code)
	}
	if ct := api.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("GET /api/health Content-Type = %q, want application/json", ct)
	}
	var body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(api.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Status != "ok" || body.Version != "test-1" {
		t.Errorf("body = %+v", body)
	}
}

func TestAPINotFoundIsJSON(t *testing.T) {
	t.Parallel()

	handler := httpapi.New(testDeps(t)).Handler()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/nope", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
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
	if body.Code != "not_found" || body.Message == "" {
		t.Errorf("body = %+v, want code not_found", body)
	}
}

func TestNewRequiresBroker(t *testing.T) {
	t.Parallel()

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("New(Deps{}) did not panic")
		}
		msg, ok := rec.(string)
		if !ok || !strings.Contains(msg, "Broker") {
			t.Fatalf("panic = %v, want message about Broker", rec)
		}
	}()

	httpapi.New(httpapi.Deps{Version: "test-1"})
}

func TestNewRequiresMetrics(t *testing.T) {
	t.Parallel()

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("New(Deps without Metrics) did not panic")
		}
		msg, ok := rec.(string)
		if !ok || !strings.Contains(msg, "Metrics") {
			t.Fatalf("panic = %v, want message about Metrics", rec)
		}
	}()

	httpapi.New(httpapi.Deps{Version: "test-1", Broker: httpapi.NewBroker()})
}

func TestNewRequiresRollups(t *testing.T) {
	t.Parallel()

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("New(Deps without Rollups) did not panic")
		}
		msg, ok := rec.(string)
		if !ok || !strings.Contains(msg, "Rollups") {
			t.Fatalf("panic = %v, want message about Rollups", rec)
		}
	}()

	httpapi.New(httpapi.Deps{
		Version: "test-1",
		Broker:  httpapi.NewBroker(),
		Metrics: metrics.NewSampler(),
	})
}

func TestNewRequiresRegistry(t *testing.T) {
	t.Parallel()

	deps := testDeps(t)
	deps.Registry = nil

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("New(Deps without Registry) did not panic")
		}
		msg, ok := rec.(string)
		if !ok || !strings.Contains(msg, "Registry") {
			t.Fatalf("panic = %v, want message about Registry", rec)
		}
	}()

	httpapi.New(deps)
}

func TestNewRequiresRunner(t *testing.T) {
	t.Parallel()

	deps := testDeps(t)
	deps.Runner = nil

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("New(Deps without Runner) did not panic")
		}
		msg, ok := rec.(string)
		if !ok || !strings.Contains(msg, "Runner") {
			t.Fatalf("panic = %v, want message about Runner", rec)
		}
	}()

	httpapi.New(deps)
}

func TestNewRequiresStore(t *testing.T) {
	t.Parallel()

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("New(Deps without Store) did not panic")
		}
		msg, ok := rec.(string)
		if !ok || !strings.Contains(msg, "Store") {
			t.Fatalf("panic = %v, want message about Store", rec)
		}
	}()

	httpapi.New(httpapi.Deps{
		Version: "test-1",
		Broker:  httpapi.NewBroker(),
		Metrics: metrics.NewSampler(),
		Rollups: stubRollups{},
		Auth:    &stubAuth{},
	})
}
