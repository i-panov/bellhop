package httpapi

import (
	"context"
	"net/http"
	"slices"
	"time"

	"bellhop/internal/metrics"
)

// SensorSeries — история и имена серий датчиков; реализуется *store.Store.
type SensorSeries interface {
	// SeriesHistory отдаёт точки серии за диапазон с бакетированием.
	SeriesHistory(ctx context.Context, series string, res int, from, to int64, bucket int) ([]metrics.Point, error)
	// SeriesNames возвращает имена всех известных серий.
	SeriesNames(ctx context.Context) ([]string, error)
}

// sensorRange — окно, разрешение и бакет выборки истории серий.
type sensorRange struct {
	window time.Duration
	res    int
	bucket int
}

// sensorRanges — допустимые значения query-параметра range.
var sensorRanges = map[string]sensorRange{
	"1h":  {window: time.Hour, res: int(metrics.SeriesRes1m), bucket: int(metrics.SeriesRes1m)},
	"8h":  {window: 8 * time.Hour, res: int(metrics.SeriesRes1m), bucket: int(metrics.SeriesRes1m)},
	"24h": {window: 24 * time.Hour, res: int(metrics.SeriesRes1m), bucket: 300},
	"7d":  {window: 7 * 24 * time.Hour, res: int(metrics.SeriesRes10m), bucket: 1800},
	"30d": {window: 30 * 24 * time.Hour, res: int(metrics.SeriesRes10m), bucket: 7200},
}

// defaultSensorRange — диапазон, когда параметр range не задан.
const defaultSensorRange = "24h"

// seriesPoint — точка истории серии в ответе API.
type seriesPoint struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

// seriesBody — ответ /api/sensors/series.
type seriesBody struct {
	Series []string `json:"series"`
}

// registerSensorRoutes регистрирует маршруты датчиков: все требуют сессии.
func (srv *Server) registerSensorRoutes() {
	srv.mux.HandleFunc("GET /api/sensors", srv.requireSession(srv.handleSensors))
	srv.mux.HandleFunc("GET /api/sensors/history", srv.requireSession(srv.handleSensorsHistory))
	srv.mux.HandleFunc("GET /api/sensors/series", srv.requireSession(srv.handleSensorSeries))
}

// handleSensors отдаёт текущий снимок датчиков или no_data до первого тика.
func (srv *Server) handleSensors(w http.ResponseWriter, _ *http.Request) {
	if srv.deps.Sensors == nil {
		srv.writeError(w, http.StatusServiceUnavailable, "sensors_unavailable", "sensors are disabled")

		return
	}
	snapshot := srv.deps.Sensors.Snapshot()
	if snapshot.At.IsZero() {
		srv.writeError(w, http.StatusServiceUnavailable, "no_data", "no sensors collected yet")

		return
	}
	srv.writeJSON(w, http.StatusOK, snapshot)
}

// handleSensorsHistory отдаёт историю одной серии за выбранный диапазон.
func (srv *Server) handleSensorsHistory(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	series := query.Get("series")
	window, ok := sensorRanges[query.Get("range")]
	if query.Get("range") == "" {
		window, ok = sensorRanges[defaultSensorRange]
	}
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_range",
			"range must be one of 1h, 8h, 24h, 7d, 30d")

		return
	}
	if srv.deps.Series == nil {
		srv.writeError(w, http.StatusServiceUnavailable, "sensors_unavailable", "sensors are disabled")

		return
	}
	names, err := srv.deps.Series.SeriesNames(r.Context())
	if err != nil {
		srv.writeSensorError(w, "series names", err)

		return
	}
	if !slices.Contains(names, series) {
		srv.writeError(w, http.StatusNotFound, "unknown_series", "unknown series")

		return
	}
	now := time.Now()
	from := now.Add(-window.window).Unix()
	from -= from % int64(window.bucket)
	points, err := srv.deps.Series.SeriesHistory(r.Context(), series, window.res, from, now.Unix(), window.bucket)
	if err != nil {
		srv.writeSensorError(w, "series history", err)

		return
	}
	response := make([]seriesPoint, 0, len(points))
	for _, point := range points {
		response = append(response, seriesPoint{At: point.At, Value: point.Value})
	}
	srv.writeJSON(w, http.StatusOK, response)
}

// handleSensorSeries отдаёт список серий для выбора в UI.
func (srv *Server) handleSensorSeries(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Series == nil {
		srv.writeError(w, http.StatusServiceUnavailable, "sensors_unavailable", "sensors are disabled")

		return
	}
	names, err := srv.deps.Series.SeriesNames(r.Context())
	if err != nil {
		srv.writeSensorError(w, "series names", err)

		return
	}
	if names == nil {
		names = []string{}
	}
	srv.writeJSON(w, http.StatusOK, seriesBody{Series: names})
}

// writeSensorError логирует сбой выборки и отвечает внутренней ошибкой.
func (srv *Server) writeSensorError(w http.ResponseWriter, what string, err error) {
	srv.deps.Logger.Error("sensors "+what, "error", err)
	srv.writeError(w, http.StatusInternalServerError, "internal", "sensors unavailable")
}
