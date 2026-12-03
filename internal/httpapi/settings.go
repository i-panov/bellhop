package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bellhop/internal/metrics"
)

// settingsBodyLimit — предел тела запроса настроек: там помещается один объект
// с числом, всё остальное — ошибка клиента.
const settingsBodyLimit int64 = 1 << 10

// SettingsStore — хранилище настроек панели, которые меняются из UI.
// Реализуется *store.Store.
type SettingsStore interface {
	// MetricsInterval возвращает сохранённый период опроса метрик в секундах.
	MetricsInterval(ctx context.Context) (int, bool, error)
	// SetMetricsInterval сохраняет период опроса метрик в секундах.
	SetMetricsInterval(ctx context.Context, seconds int) error
}

// settingsBody — ответ GET /api/settings. Поля добавляются по мере появления
// новых настроек; клиент обязан игнорировать незнакомые ключи.
type settingsBody struct {
	MetricsIntervalSec int `json:"metricsIntervalSec"`
}

// metricsSettingsRequest — тело PUT /api/settings/metrics. Указатель отличает
// отсутствующее поле от нуля: оба значения недопустимы, но сообщение об
// ошибке одинаковое.
type metricsSettingsRequest struct {
	IntervalSec *int `json:"intervalSec"`
}

// handleSettings отдаёт настройки панели. Если сохранённого периода нет или
// он испорчен, отдаётся действующий период сэмплера: он всегда валиден.
func (srv *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	seconds, found, err := srv.deps.Settings.MetricsInterval(r.Context())
	if err != nil {
		srv.deps.Logger.Error("read settings", "error", err)
		srv.writeError(w, http.StatusInternalServerError, "internal", "settings unavailable")

		return
	}
	if !found || !metrics.ValidIntervalSeconds(seconds) {
		seconds = int(srv.deps.Metrics.CurrentInterval() / time.Second)
	}
	srv.writeJSON(w, http.StatusOK, settingsBody{MetricsIntervalSec: seconds})
}

// handleSetMetrics сохраняет выбранный период опроса и сразу перезагружает
// тикер сэмплера: следующий замер и SSE-событие придут через новый период.
func (srv *Server) handleSetMetrics(w http.ResponseWriter, r *http.Request) {
	var body metricsSettingsRequest
	if !srv.decodeJSON(w, r, &body, settingsBodyLimit) {
		return
	}
	if body.IntervalSec == nil || !metrics.ValidIntervalSeconds(*body.IntervalSec) {
		srv.writeError(w, http.StatusUnprocessableEntity, "invalid_interval",
			"intervalSec must be one of "+intervalOptionsText())

		return
	}
	if err := srv.deps.Settings.SetMetricsInterval(r.Context(), *body.IntervalSec); err != nil {
		srv.deps.Logger.Error("set metrics interval", "error", err)
		srv.writeError(w, http.StatusInternalServerError, "internal", "settings unavailable")

		return
	}
	srv.deps.Metrics.SetInterval(metrics.IntervalFromSeconds(*body.IntervalSec))
	srv.publishSettingsChanged(*body.IntervalSec)
	w.WriteHeader(http.StatusNoContent)
}

// intervalOptionsText перечисляет допустимые периоды для сообщения об ошибке.
func intervalOptionsText() string {
	options := metrics.IntervalOptions()
	parts := make([]string, len(options))
	for index, seconds := range options {
		parts[index] = strconv.Itoa(seconds)
	}

	return strings.Join(parts, ", ")
}
