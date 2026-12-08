package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"bellhop/internal/metrics"
)

// Параметры /api/metrics/history.
const (
	// metricsHistoryPoints — сколько точек отдаётся из кольца в памяти.
	// Совпадает с числом десятисекундных бакетов часового диапазона.
	metricsHistoryPoints = 360
	// defaultHistoryRange — диапазон при пустом значении range.
	defaultHistoryRange = "24h"
	// MetricsEventName — имя SSE-события с замером.
	MetricsEventName = "metrics"
)

// historyRange — окно, разрешение и бакет выборки истории.
type historyRange struct {
	window time.Duration
	res    int64
	bucket int64
}

// historyRanges — диапазоны API, собранные из таблицы разрешений metrics.
// Ключ — значение query-параметра range.
var historyRanges = buildHistoryRanges()

// buildHistoryRanges разворачивает metrics.Tiers() в карту диапазонов, чтобы
// разрешения, сроки хранения и диапазоны жили в одной таблице.
func buildHistoryRanges() map[string]historyRange {
	ranges := make(map[string]historyRange)
	for _, tier := range metrics.Tiers() {
		for _, span := range tier.Ranges {
			ranges[span.Name] = historyRange{window: span.Duration, res: tier.Res, bucket: span.Bucket}
		}
	}

	return ranges
}

// handleMetricsNow отдаёт последний замер или no_data, если замеров ещё нет.
func (srv *Server) handleMetricsNow(w http.ResponseWriter, _ *http.Request) {
	snap, ok := srv.deps.Metrics.Ring.Last()
	if !ok {
		srv.writeError(w, http.StatusServiceUnavailable, "no_data", "no metrics collected yet")

		return
	}
	srv.writeJSON(w, http.StatusOK, snap)
}

// handleMetricsHistory отдаёт историю метрик за выбранный диапазон. Пустой
// range даёт 24h, неизвестный — 400 bad_range, как у сенсоров.
func (srv *Server) handleMetricsHistory(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("range")
	if raw == "" {
		raw = defaultHistoryRange
	}
	rng, ok := historyRanges[raw]
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_range",
			"range must be one of "+strings.Join(historyRangeNames(), ", "))

		return
	}
	now := time.Now()
	if rng.res == metrics.Res10s {
		srv.serveShortHistory(w, r, now)

		return
	}
	srv.serveRollupHistory(w, r, rng, now)
}

// historyRangeNames перечисляет имена диапазонов для текста ошибки bad_range.
func historyRangeNames() []string {
	names := make([]string, 0, len(historyRanges))
	for name := range historyRanges {
		names = append(names, name)
	}
	slices.Sort(names)

	return names
}

// serveShortHistory отдаёт часовую историю из десятисекундных агрегатов,
// пока их нет — из кольца в памяти (оно живёт до заполнения базы).
func (srv *Server) serveShortHistory(w http.ResponseWriter, r *http.Request, now time.Time) {
	points, err := srv.queryHistory(r.Context(), metrics.Res10s, metrics.Res10s, time.Hour, now)
	if err != nil {
		srv.writeHistoryError(w, err)

		return
	}
	if len(points) > 0 {
		srv.writeJSON(w, http.StatusOK, points)

		return
	}
	srv.writeJSON(w, http.StatusOK, srv.ringHistory())
}

// serveRollupHistory отдаёт историю из старших агрегатов базы.
func (srv *Server) serveRollupHistory(w http.ResponseWriter, r *http.Request, rng historyRange, now time.Time) {
	points, err := srv.queryHistory(r.Context(), rng.res, rng.bucket, rng.window, now)
	if err != nil {
		srv.writeHistoryError(w, err)

		return
	}
	srv.writeJSON(w, http.StatusOK, points)
}

// ringHistory отдаёт часовую историю из кольца в памяти в форме точек API:
// замеры прореживаются до metricsHistoryPoints точек.
func (srv *Server) ringHistory() []metrics.Point {
	snaps := metrics.Downsample(srv.deps.Metrics.Ring.Window(time.Hour), metricsHistoryPoints)
	points := make([]metrics.Point, len(snaps))
	for index := range snaps {
		points[index] = snaps[index].Point()
	}

	return points
}

// queryHistory запрашивает точки истории за window до now; начало диапазона
// выравнивается по границе бакета, чтобы первый бакет был целым.
func (srv *Server) queryHistory(ctx context.Context, res, bucket int64, window time.Duration, now time.Time) ([]metrics.Point, error) {
	from := now.Add(-window).Unix()
	from -= from % bucket
	points, err := srv.deps.Rollups.History(ctx, res, from, now.Unix(), bucket)
	if err != nil {
		return nil, fmt.Errorf("query history: %w", err)
	}
	if points == nil {
		points = []metrics.Point{}
	}

	return points, nil
}

// writeHistoryError логирует сбой выборки и отвечает внутренней ошибкой.
func (srv *Server) writeHistoryError(w http.ResponseWriter, err error) {
	srv.deps.Logger.Error("metrics history", "error", err)
	srv.writeError(w, http.StatusInternalServerError, "internal", "history unavailable")
}

// handleMetricsStream отдаёт текущий замер сразу, а затем события брокера.
func (srv *Server) handleMetricsStream(w http.ResponseWriter, r *http.Request) {
	source, unsubscribe := srv.deps.Broker.Subscribe()
	defer unsubscribe()
	srv.serveSSE(w, r, srv.streamMetrics(r.Context(), source))
}

// streamMetrics возвращает канал, который начинается с последнего замера,
// а затем транслирует события метрик из брокера до отмены ctx. События других
// имён отбрасываются: у глобального брокера может появиться второй публикатор.
func (srv *Server) streamMetrics(ctx context.Context, source <-chan Event) <-chan Event {
	out := make(chan Event, brokerBuffer)
	if snap, ok := srv.deps.Metrics.Ring.Last(); ok {
		out <- Event{Name: MetricsEventName, Data: snap}
	}
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-source:
				if !ok {
					return
				}
				if ev.Name != MetricsEventName {
					continue
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return out
}
