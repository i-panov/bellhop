package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"bellhop/internal/metrics"
	"bellhop/internal/procs"
)

// errProcUnavailable — подменный сбой чтения procfs.
var errProcUnavailable = errors.New("fake procfs failure")

// stubProcs — подменный источник списка процессов.
type stubProcs struct {
	list  procs.List
	err   error
	calls int
	grace time.Duration
}

// Read отдаёт заготовленный срез и запоминает остаток дедлайна контекста.
func (stub *stubProcs) Read(ctx context.Context) (procs.List, error) {
	stub.calls++
	if deadline, ok := ctx.Deadline(); ok {
		stub.grace = time.Until(deadline)
	}

	return stub.list, stub.err
}

// newProcessesServer собирает сервер с заданным источником процессов.
func newProcessesServer(t *testing.T, lister ProcLister) *Server {
	t.Helper()

	return New(withScriptDeps(t, Deps{
		Version: "test-1",
		Broker:  NewBroker(),
		Metrics: metrics.NewSampler(),
		Rollups: emptyHistory{},
		Auth:    stubAuth{},
		Procs:   lister,
	}))
}

// processesGet выполняет GET списка процессов; withSession добавляет cookie.
func processesGet(t *testing.T, srv *Server, withSession bool) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/processes", nil)
	if withSession {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	return rec
}

func TestProcessesRequiresSession(t *testing.T) {
	t.Parallel()

	lister := &stubProcs{}
	srv := newProcessesServer(t, lister)
	rec := processesGet(t, srv, false)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "unauthorized" {
		t.Errorf("code = %q, want unauthorized", body.Code)
	}
	if lister.calls != 0 {
		t.Errorf("procfs was read %d times for an unauthorized request", lister.calls)
	}
}

func TestProcessesUnavailableWithoutReader(t *testing.T) {
	t.Parallel()

	srv := newProcessesServer(t, nil)
	rec := processesGet(t, srv, true)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "proc_unavailable" {
		t.Errorf("code = %q, want proc_unavailable", body.Code)
	}
}

func TestProcessesReturnsTopLists(t *testing.T) {
	t.Parallel()

	generatedAt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	lister := &stubProcs{list: procs.List{
		GeneratedAt: generatedAt,
		TopCPU: []procs.Entry{
			{PID: 1, Name: "nginx", Cmdline: "nginx: master", CPU: 12.5, RSS: 10 << 20, State: "S"},
		},
		TopRAM: []procs.Entry{
			{PID: 2, Name: "postgres", Cmdline: "postgres -D /var/lib", CPU: 1.5, RSS: 20 << 20, State: "R"},
		},
	}}
	srv := newProcessesServer(t, lister)
	rec := processesGet(t, srv, true)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	var body struct {
		GeneratedAt time.Time `json:"generatedAt"`
		TopCPU      []struct {
			PID     int     `json:"pid"`
			Name    string  `json:"name"`
			Cmdline string  `json:"cmdline"`
			CPU     float64 `json:"cpu"`
			RSS     uint64  `json:"rss"`
			State   string  `json:"state"`
		} `json:"topCPU"` //nolint:tagliatelle // контракт API: ключ topCPU, а не topCpu.
		TopRAM []struct {
			PID int `json:"pid"`
		} `json:"topRAM"` //nolint:tagliatelle // контракт API: ключ topRAM, а не topRam.
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	if !body.GeneratedAt.Equal(generatedAt) {
		t.Errorf("generatedAt = %v, want %v", body.GeneratedAt, generatedAt)
	}
	if len(body.TopCPU) != 1 {
		t.Fatalf("topCPU length = %d, want 1", len(body.TopCPU))
	}
	entry := body.TopCPU[0]
	if entry.PID != 1 || entry.Name != "nginx" || entry.Cmdline != "nginx: master" {
		t.Errorf("topCPU identity = %+v", entry)
	}
	if entry.CPU != 12.5 || entry.RSS != 10<<20 || entry.State != "S" {
		t.Errorf("topCPU metrics = %+v", entry)
	}
	if len(body.TopRAM) != 1 || body.TopRAM[0].PID != 2 {
		t.Errorf("topRAM = %+v", body.TopRAM)
	}
}

func TestProcessesReadError(t *testing.T) {
	t.Parallel()

	srv := newProcessesServer(t, &stubProcs{err: errProcUnavailable})
	rec := processesGet(t, srv, true)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "proc_unavailable" {
		t.Errorf("code = %q, want proc_unavailable", body.Code)
	}
}

func TestProcessesHandlerTimeoutBounded(t *testing.T) {
	t.Parallel()

	lister := &stubProcs{list: procs.List{TopCPU: []procs.Entry{}, TopRAM: []procs.Entry{}}}
	srv := newProcessesServer(t, lister)
	if rec := processesGet(t, srv, true); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if lister.grace <= 0 || lister.grace > procTimeout {
		t.Errorf("handler deadline = %v, want within (0, %v]", lister.grace, procTimeout)
	}
}
