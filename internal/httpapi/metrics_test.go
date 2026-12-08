package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"bellhop/internal/metrics"
)

// emptyHistory — пустая история без состояния: безопасна при параллельных
// запросах, поэтому годится для гонок и тестов без данных.
type emptyHistory struct{}

// History всегда отдаёт пустую историю.
func (emptyHistory) History(context.Context, int64, int64, int64, int64) ([]metrics.Point, error) {
	return nil, nil
}

// newMetricsServer собирает сервер с пустым источником истории.
func newMetricsServer(t *testing.T) (*Server, *Broker) {
	t.Helper()

	return newMetricsServerWith(t, emptyHistory{})
}

// newMetricsServerWith собирает сервер, чей сэмплер публикует замеры в брокер.
func newMetricsServerWith(t *testing.T, history RollupStore) (*Server, *Broker) {
	t.Helper()

	broker := NewBroker()
	sampler := metrics.NewSampler()
	sampler.OnSample = func(snap metrics.Snapshot) {
		broker.Publish(Event{Name: MetricsEventName, Data: snap})
	}

	return New(withScriptDeps(t, Deps{
		Version: "test-1",
		Broker:  broker,
		Metrics: sampler,
		Rollups: history,
		Auth:    stubAuth{},
	})), broker
}

// makeHistory наполняет кольцо замерами с шагом step, заканчивая последним.
func makeHistory(srv *Server, count int, step time.Duration) []metrics.Snapshot {
	now := time.Now()
	snaps := make([]metrics.Snapshot, count)
	for index := range count {
		snaps[index] = metrics.Snapshot{
			At:  now.Add(time.Duration(index-count+1) * step),
			CPU: float64(index),
		}
		srv.deps.Metrics.Ring.Add(snaps[index])
	}

	return snaps
}

func TestMetricsNowWithoutData(t *testing.T) {
	t.Parallel()

	srv, _ := newMetricsServer(t)
	rec := metricsGet(t, srv, "/api/metrics/now")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "no_data" {
		t.Errorf("code = %q, want no_data", body.Code)
	}
}

func TestMetricsNowReturnsLastSnapshot(t *testing.T) {
	t.Parallel()

	srv, _ := newMetricsServer(t)
	srv.deps.Metrics.Ring.Add(metrics.Snapshot{At: time.Now(), CPU: 42, MemTotal: 1024})

	rec := metricsGet(t, srv, "/api/metrics/now")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var snap metrics.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if snap.CPU != 42 || snap.MemTotal != 1024 {
		t.Errorf("snapshot = %+v, want CPU 42 MemTotal 1024", snap)
	}
}

// errFakeHistory — сбой подменного источника истории.
var errFakeHistory = errors.New("fake history failure")

// fakeHistory — подменный источник истории метрик.
type fakeHistory struct {
	res, from, to, bucket int64
	points                []metrics.Point
	err                   error
}

// History запоминает параметры запроса и отдаёт заготовленный результат.
func (fake *fakeHistory) History(_ context.Context, res, from, to, bucket int64) ([]metrics.Point, error) {
	fake.res, fake.from, fake.to, fake.bucket = res, from, to, bucket
	if fake.err != nil {
		return nil, fake.err
	}

	return fake.points, nil
}

// newRollupServer собирает сервер с подменным источником истории.
func newRollupServer(t *testing.T, history RollupStore) *Server {
	t.Helper()

	srv, _ := newMetricsServerWith(t, history)

	return srv
}

func TestMetricsHistoryRangesFromStore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		query  string
		res    int64
		bucket int64
		window time.Duration
	}{
		{name: "hour", query: "?range=1h", res: metrics.Res10s, bucket: metrics.Res10s, window: time.Hour},
		{name: "eight hours", query: "?range=8h", res: metrics.Res1m, bucket: metrics.Res1m, window: 8 * time.Hour},
		{name: "day", query: "?range=24h", res: metrics.Res1m, bucket: 300, window: 24 * time.Hour},
		{name: "week", query: "?range=7d", res: metrics.Res10m, bucket: 1800, window: 7 * 24 * time.Hour},
		{name: "month", query: "?range=30d", res: metrics.Res10m, bucket: 7200, window: 30 * 24 * time.Hour},
		{name: "year", query: "?range=365d", res: metrics.Res1h, bucket: 86400, window: 365 * 24 * time.Hour},
		{name: "default is a day", query: "", res: metrics.Res1m, bucket: 300, window: 24 * time.Hour},
		{name: "empty range value", query: "?range=", res: metrics.Res1m, bucket: 300, window: 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			history := &fakeHistory{points: []metrics.Point{{At: time.Now(), CPU: 7}}}
			srv := newRollupServer(t, history)
			points := getPoints(t, srv, tt.query)
			if len(points) != 1 || points[0].CPU != 7 {
				t.Fatalf("points = %+v, want one point with CPU 7", points)
			}
			if history.res != tt.res || history.bucket != tt.bucket {
				t.Errorf("query = res %d bucket %d, want res %d bucket %d",
					history.res, history.bucket, tt.res, tt.bucket)
			}
			span := time.Duration(history.to-history.from) * time.Second
			if span < tt.window || span >= tt.window+time.Duration(tt.bucket)*time.Second {
				t.Errorf("window = %v, want [%v, %v)", span, tt.window,
					tt.window+time.Duration(tt.bucket)*time.Second)
			}
			if history.from%tt.bucket != 0 {
				t.Errorf("from = %d is not aligned to bucket %d", history.from, tt.bucket)
			}
		})
	}
}

func TestMetricsHistoryShortFallsBackToRing(t *testing.T) {
	t.Parallel()

	history := &fakeHistory{}
	srv := newRollupServer(t, history)
	snaps := makeHistory(srv, 300, 24*time.Second)
	last := snaps[len(snaps)-1]

	points := getPoints(t, srv, "?range=1h")
	if len(points) == 0 || len(points) > metricsHistoryPoints {
		t.Fatalf("1h points = %d, want 1..%d", len(points), metricsHistoryPoints)
	}
	if want := countSince(snaps, last.At.Add(-time.Hour)); len(points) != want {
		t.Errorf("1h points = %d, want %d", len(points), want)
	}
	if !points[len(points)-1].At.Equal(last.At) {
		t.Errorf("last point At = %v, want %v", points[len(points)-1].At, last.At)
	}
	if history.res != metrics.Res10s || history.bucket != metrics.Res10s {
		t.Errorf("query = res %d bucket %d, want the 10s tier", history.res, history.bucket)
	}
}

func TestMetricsHistoryRingFallbackPointCount(t *testing.T) {
	t.Parallel()

	srv := newRollupServer(t, &emptyHistory{})
	makeHistory(srv, 721, 5*time.Second)

	points := getPoints(t, srv, "?range=1h")
	if len(points) != metricsHistoryPoints {
		t.Errorf("points = %d, want %d (same count as the DB path)", len(points), metricsHistoryPoints)
	}
}

func TestMetricsHistoryEmptyStoreReturnsArray(t *testing.T) {
	t.Parallel()

	srv := newRollupServer(t, &fakeHistory{})
	body := getHistoryBody(t, srv, "?range=24h")
	if got := strings.TrimSpace(string(body)); got != "[]" {
		t.Errorf("body = %q, want empty JSON array", got)
	}

	makeHistory(srv, 60, time.Minute)
	if points := getPoints(t, srv, "?range=1h"); len(points) == 0 {
		t.Fatal("1h points = 0, want the ring fallback")
	}
}

func TestMetricsHistoryStoreError(t *testing.T) {
	t.Parallel()

	srv := newRollupServer(t, &fakeHistory{err: errFakeHistory})
	rec := metricsGet(t, srv, "/api/metrics/history?range=8h")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "internal" {
		t.Errorf("code = %q, want internal", body.Code)
	}
}

// getPoints запрашивает историю и декодирует точки из базы.
func getPoints(t *testing.T, srv *Server, query string) []metrics.Point {
	t.Helper()

	var points []metrics.Point
	if err := json.Unmarshal(getHistoryBody(t, srv, query), &points); err != nil {
		t.Fatalf("decode points: %v", err)
	}

	return points
}

// getHistoryBody выполняет запрос истории и возвращает тело ответа.
func getHistoryBody(t *testing.T, srv *Server, query string) []byte {
	t.Helper()

	rec := metricsGet(t, srv, "/api/metrics/history"+query)
	if rec.Code != http.StatusOK {
		t.Fatalf("history%s status = %d, want 200", query, rec.Code)
	}

	return rec.Body.Bytes()
}

// countSince считает замеры, не старевшие cutoff.
func countSince(snaps []metrics.Snapshot, cutoff time.Time) int {
	count := 0
	for i := range snaps {
		if !snaps[i].At.Before(cutoff) {
			count++
		}
	}

	return count
}

func TestMetricsStreamSendsCurrentAndBrokerEvents(t *testing.T) {
	t.Parallel()

	srv, broker := newMetricsServer(t)
	srv.deps.Metrics.Ring.Add(metrics.Snapshot{At: time.Now(), CPU: 12})

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/stream/metrics", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })

	scanner := bufio.NewScanner(resp.Body)
	if got := readBlock(t, scanner); len(got) != 2 {
		t.Fatalf("prelude = %q, want retry/connected lines", got)
	}
	current := readBlock(t, scanner)
	if len(current) != 2 || current[0] != "event: "+MetricsEventName || !strings.HasPrefix(current[1], "data: ") {
		t.Fatalf("first frame = %q, want metrics event", current)
	}
	var snap metrics.Snapshot
	if err := json.Unmarshal([]byte(strings.TrimPrefix(current[1], "data: ")), &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snap.CPU != 12 {
		t.Errorf("snapshot CPU = %v, want 12", snap.CPU)
	}

	// Событие чужого имени не должно попасть в поток метрик.
	broker.Publish(Event{Name: "run", Data: map[string]int{"id": 3}})
	broker.Publish(Event{Name: MetricsEventName, Data: metrics.Snapshot{CPU: 55}})
	if got := readBlock(t, scanner); len(got) == 0 || got[0] != "event: "+MetricsEventName {
		t.Fatalf("broker frame = %q, want metrics event", got)
	}
}

// metricsGet выполняет GET метрик с cookie сессии: маршруты требуют сессию.
func metricsGet(t *testing.T, srv *Server, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	return rec
}

// TestMetricsRoutesRequireSession проверяет 401 на всех маршрутах метрик без
// cookie сессии.
func TestMetricsRoutesRequireSession(t *testing.T) {
	t.Parallel()

	srv, _ := newMetricsServer(t)
	handler := srv.Handler()
	for _, path := range []string{"/api/metrics/now", "/api/metrics/history", "/api/stream/metrics"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
			handler.ServeHTTP(rec, req)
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
		})
	}
}

func TestSamplePublishesMetricsEvent(t *testing.T) {
	t.Parallel()

	srv, broker := newMetricsServer(t)
	sampler := srv.deps.Metrics
	sampler.Interval = 5 * time.Millisecond

	ch, unsubscribe := broker.Subscribe()
	t.Cleanup(unsubscribe)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sampler.Run(ctx)
	}()

	ev := receive(t, ch)
	cancel()
	if ev.Name != MetricsEventName {
		t.Errorf("event name = %q, want %q", ev.Name, MetricsEventName)
	}
	snap, ok := ev.Data.(metrics.Snapshot)
	if !ok {
		t.Fatalf("event data = %T, want metrics.Snapshot", ev.Data)
	}
	if snap.At.IsZero() {
		t.Error("sampled snapshot has zero timestamp")
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after context cancel")
	}
	if _, ok := sampler.Ring.Last(); !ok {
		t.Error("Run did not store a snapshot in the ring")
	}
}

func TestMetricsRingConcurrentReads(t *testing.T) {
	t.Parallel()

	srv, _ := newMetricsServer(t)
	sampler := srv.deps.Metrics
	sampler.Interval = 2 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sampler.Run(ctx)
	}()

	handler := srv.Handler()
	deadline := time.Now().Add(200 * time.Millisecond)
	var wg sync.WaitGroup
	for worker := range 3 {
		wg.Go(func() {
			for request := 0; time.Now().Before(deadline); request++ {
				path := "/api/metrics/now"
				if (request+worker)%2 == 0 {
					path = "/api/metrics/history?range=1h"
				}
				req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
				req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK && rec.Code != http.StatusServiceUnavailable {
					t.Errorf("%s status = %d", path, rec.Code)

					return
				}
			}
		})
	}
	wg.Go(func() {
		for time.Now().Before(deadline) {
			sampler.Ring.Last()
			sampler.Ring.Window(time.Hour)
		}
	})
	wg.Wait()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after context cancel")
	}
}

// TestMetricsHistoryRejectsBadRange проверяет 400 bad_range на неизвестный
// диапазон, как у сенсоров: молча отдавать 24h нельзя.
func TestMetricsHistoryRejectsBadRange(t *testing.T) {
	t.Parallel()

	history := &fakeHistory{}
	srv := newRollupServer(t, history)
	rec := metricsGet(t, srv, "/api/metrics/history?range=42y")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "bad_range" {
		t.Errorf("code = %q, want bad_range", body.Code)
	}
	if history.res != 0 {
		t.Errorf("store was queried (res = %d), want no store call", history.res)
	}
}
