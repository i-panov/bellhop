// Package httpapi содержит HTTP-слой Bellhop: роутинг, middleware, SSE.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bellhop/internal/dockerx"
	"bellhop/internal/metrics"
	"bellhop/internal/procs"
	"bellhop/internal/push"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/webui"
)

// RollupStore — персистентная история метрик; реализуется *store.Store.
type RollupStore interface {
	History(ctx context.Context, res, from, to, bucket int64) ([]metrics.Point, error)
}

// Pusher — WebPush-подписки и рассылка уведомлений. Реализуется
// *push.Service; интерфейс позволяет тестам подменить транспорт.
type Pusher interface {
	// PublicKey возвращает публичный VAPID-ключ для подписки браузера.
	PublicKey() string
	// Subscribe сохраняет подписку устройства.
	Subscribe(ctx context.Context, deviceID int64, sub push.Subscription) error
	// Unsubscribe удаляет подписку по endpoint.
	Unsubscribe(ctx context.Context, endpoint string) error
	// NotifyAsync ставит уведомление в очередь, не блокируя вызывающего.
	NotifyAsync(p push.Payload)
}

// Deps — зависимости HTTP-слоя.
type Deps struct {
	Version string
	Logger  *slog.Logger
	// Broker обязателен: сервер не создаёт его сам, чтобы владелец мог
	// раздавать события нескольким потребителям.
	Broker *Broker
	// Metrics обязателен: из его кольца читают /api/metrics и поток метрик.
	Metrics *metrics.Sampler
	// Rollups обязателен: из него читается история метрик всех диапазонов.
	Rollups RollupStore
	// Auth обязателен: он проверяет сессии и обменивает токены пейринга.
	Auth Authenticator
	// Passkeys необязателен: без WebAuthn (LAN-режим) церемонии passkey и
	// step-up отвечают 503, а опасные действия недоступны.
	Passkeys PasskeyAuth
	// TrustProxy разрешает брать адрес клиента из X-Forwarded-For.
	TrustProxy bool
	// Store обязателен: из него читаются и пишутся скрипты и запуски.
	Store *store.Store
	// Registry обязателен: он проверяет записи скриптов перед сохранением.
	Registry *scripts.Registry
	// Runner обязателен: он исполняет скрипты и пишет логи запусков.
	Runner *scripts.Runner
	// Push необязателен: без него WebPush-маршруты отвечают 503, а
	// завершённые запуски не шлют уведомлений.
	Push Pusher
	// Docker необязателен: nil или недоступный демон дают 503 на маршрутах
	// раздела Docker, не мешая остальной панели.
	Docker dockerx.API
	// Procs необязателен: без него /api/processes отвечает 503
	// proc_unavailable, а остальная панель работает.
	Procs ProcLister
	// ProcSignals необязателен: без него сигналы процессам отвечают 503.
	ProcSignals ProcSignaler
	// KillPolicy — allowlist процессов для SIGTERM/SIGKILL. Пустая политика
	// запрещает сигналы всем.
	KillPolicy procs.SignalPolicy
	// Sensors необязателен: без него /api/sensors отвечает 503
	// sensors_unavailable (сбор датчиков выключен в конфиге).
	Sensors *metrics.Sensors
	// Series необязателен: без него история и список серий отвечают 503.
	Series SensorSeries
	// Settings — хранилище настроек панели (период опроса метрик); nil
	// означает Deps.Store, потому что база уже реализует этот интерфейс.
	Settings SettingsStore
	// PublicOrigin — хост публичного адреса панели (public_url без схемы).
	// Проверка Origin принимает его наравне с Host запроса: за обратным
	// прокси они могут различаться.
	PublicOrigin string
	// LocalMode выключает флаг Secure у cookie сессии: панель демонстрируется
	// по plain HTTP на loopback. Флаг приходит явно из config.Config.LocalMode,
	// а не выводится из PublicOrigin: здесь хранится только хост без схемы,
	// поэтому схему из него не восстановить.
	LocalMode bool
	// RunPruner необязателен: после каждого десятого завершённого запуска
	// HTTP-слой просит владельца подрезать историю запусков. nil отключает
	// оппортунистическую чистку.
	RunPruner func(ctx context.Context)
}

// Server собирает маршруты и middleware.
type Server struct {
	deps Deps
	mux  *http.ServeMux
	// pairLimits ограничивает попытки пейринга по адресу клиента.
	pairLimits *attemptLimiter
	// loginLimits ограничивает попытки входа по passkey: маршрут публичный.
	loginLimits *attemptLimiter
	// runs хранит активные запуски: их отмену и каналы завершения.
	runs *runRegistry
	// cancelWait ограничивает ожидание записи итога при отмене запуска;
	// поле, а не константа, чтобы тест проверял таймаут без пяти секунд.
	cancelWait time.Duration
	// finishedRuns считает завершённые запуски для оппортунистической чистки.
	finishedRuns atomic.Uint64
	// pruneEvery — период чистки в завершённых запусках; поле, а не
	// константа, чтобы тест не выполнял десять запусков.
	pruneEvery uint64
	// health хранит кэш подсистем /api/health: проверка Docker — сетевой
	// вызов, а health опрашивают часто.
	healthMu   sync.RWMutex
	healthSubs subsystemBody
	healthAt   time.Time
	healthTTL  time.Duration
	healthNow  func() time.Time
}

// healthBody — ответ /api/health. Поля status и version сохранены для
// существующих потребителей, subsystems добавляет состояние необязательных
// зависимостей.
type healthBody struct {
	Status     string        `json:"status"`
	Version    string        `json:"version"`
	Subsystems subsystemBody `json:"subsystems"`
}

// subsystemBody — состояние необязательных подсистем: ok, unavailable или
// disabled (зависимость не настроена).
type subsystemBody struct {
	Docker  string `json:"docker"`
	Push    string `json:"push"`
	Passkey string `json:"passkey"`
}

// errorBody — единый конверт ошибки API.
type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

const (
	// apiHeaderName и apiHeaderValue — CSRF-контракт: фронтенд шлёт этот
	// заголовок во всех изменяющих запросах, форма без него не проходит.
	apiHeaderName  = "X-Requested-With"
	apiHeaderValue = "bellhop"
	// healthCacheTTL — сколько живёт кэш состояния подсистем.
	healthCacheTTL = 30 * time.Second
	// dockerProbeTimeout — предел проверки Docker в /api/health.
	dockerProbeTimeout = 2 * time.Second
	// Статусы подсистем в /api/health.
	subsystemOK          = "ok"
	subsystemUnavailable = "unavailable"
	subsystemDisabled    = "disabled"
)

// statusWriter запоминает код и объём ответа для access-лога и сообщает
// recoverer'у, начат ли уже ответ.
type statusWriter struct {
	http.ResponseWriter

	status int
	bytes  int
	wrote  bool
}

// New создаёт сервер с базовыми маршрутами. Deps.Broker, Deps.Metrics,
// Deps.Rollups, Deps.Auth, Deps.Store, Deps.Registry и Deps.Runner обязательны;
// Deps.Docker, Deps.Push, Deps.Procs, Deps.Sensors и Deps.Series необязательны:
// без них разделы Docker, WebPush, список процессов и датчики отвечают 503, а
// остальная панель работает. Deps.Settings по умолчанию — Deps.Store.
// Logger по умолчанию — slog.Default().
func New(deps Deps) *Server { //nolint:gocritic // Deps передаётся значением по контракту API.
	if deps.Broker == nil {
		panic("httpapi: Deps.Broker is required")
	}
	if deps.Metrics == nil {
		panic("httpapi: Deps.Metrics is required")
	}
	if deps.Rollups == nil {
		panic("httpapi: Deps.Rollups is required")
	}
	if deps.Auth == nil {
		panic("httpapi: Deps.Auth is required")
	}
	if deps.Store == nil {
		panic("httpapi: Deps.Store is required")
	}
	if deps.Settings == nil {
		deps.Settings = deps.Store
	}
	if deps.Registry == nil {
		panic("httpapi: Deps.Registry is required")
	}
	if deps.Runner == nil {
		panic("httpapi: Deps.Runner is required")
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	srv := &Server{
		deps:        deps,
		mux:         http.NewServeMux(),
		pairLimits:  newAttemptLimiter(pairAttempts, pairRateWindow),
		loginLimits: newAttemptLimiter(pairAttempts, pairRateWindow),
		runs:        newRunRegistry(),
		cancelWait:  defaultCancelWait,
		pruneEvery:  opportunisticPruneEvery,
		healthTTL:   healthCacheTTL,
		healthNow:   time.Now,
	}
	srv.routes()

	return srv
}

// Handler возвращает готовый обработчик. Access-лог оборачивает recoverer,
// поэтому запись в лог появляется и для запросов, завершившихся паникой.
// Handler обязан оставаться самым внешним слоем: recoverer переиспускает
// панику с http.ErrAbortHandler, а корректно оборвать соединение по ней
// умеет только net/http. Проверка Origin и X-Requested-With стоит перед
// mux: она отсекает межсайтовые изменяющие запросы до маршрутизации.
func (srv *Server) Handler() http.Handler {
	return srv.logging(srv.recoverer(srv.sameOrigin(srv.mux)))
}

func (srv *Server) routes() {
	srv.mux.HandleFunc("GET /api/health", srv.handleHealth)
	srv.mux.HandleFunc("GET /api/metrics/now", srv.requireSession(srv.handleMetricsNow))
	srv.mux.HandleFunc("GET /api/metrics/history", srv.requireSession(srv.handleMetricsHistory))
	srv.mux.HandleFunc("GET /api/stream/metrics", srv.requireSession(srv.handleMetricsStream))
	srv.mux.HandleFunc("GET /api/stream/events", srv.requireSession(srv.handleEventsStream))
	srv.mux.HandleFunc("GET /api/runs/active", srv.requireSession(srv.handleActiveRuns))
	srv.mux.HandleFunc("GET /api/processes", srv.requireSession(srv.handleProcesses))
	srv.mux.HandleFunc("POST /api/processes/{pid}/terminate", srv.requireSession(srv.handleProcessTerminate))
	srv.mux.HandleFunc("POST /api/processes/{pid}/kill", srv.requireSession(srv.handleProcessKill))
	srv.mux.HandleFunc("GET /api/settings", srv.requireSession(srv.handleSettings))
	srv.mux.HandleFunc("PUT /api/settings/metrics", srv.requireSession(srv.handleSetMetrics))
	srv.mux.HandleFunc("POST /api/pair", srv.handlePair)
	srv.mux.HandleFunc("GET /api/session", srv.requireSession(srv.handleSession))
	srv.mux.HandleFunc("DELETE /api/session", srv.requireSession(srv.handleLogout))
	srv.mux.HandleFunc("GET /api/devices", srv.requireSession(srv.handleDevices))
	srv.mux.HandleFunc("PATCH /api/devices/{id}", srv.requireSession(srv.handleRenameDevice))
	srv.mux.HandleFunc("POST /api/devices/revoke-others", srv.requireSession(srv.handleRevokeOthers))
	srv.mux.HandleFunc("DELETE /api/devices/{id}", srv.requireSession(srv.handleRevokeDevice))
	srv.registerPasskeyRoutes()
	srv.registerScriptRoutes()
	srv.registerDockerRoutes()
	srv.registerPushRoutes()
	srv.registerSensorRoutes()
	// Catch-all API отдаёт JSON-конверт вместо text/plain от mux и SPA.
	srv.mux.HandleFunc("/api/", srv.handleAPINotFound)
	// Остальные пути — статика SPA; более специфичные шаблоны /api/... её
	// перехватывают независимо от порядка регистрации.
	srv.mux.Handle("/", webui.Handler())
}

func (srv *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	srv.writeJSON(w, http.StatusOK, healthBody{
		Status:     "ok",
		Version:    srv.deps.Version,
		Subsystems: srv.subsystems(r.Context()),
	})
}

// subsystems отдаёт состояние необязательных зависимостей, переиспользуя
// закэшированный результат healthCacheTTL. Проб идёт без лока: висящий
// Docker-проб не сериализует параллельные /api/health. Запись под локом с
// double-check: если другой запрос уже обновил кэш, свежее не перезаписываем.
func (srv *Server) subsystems(ctx context.Context) subsystemBody {
	now := srv.healthNow()
	srv.healthMu.RLock()
	cached, at := srv.healthSubs, srv.healthAt
	ttl := srv.healthTTL
	srv.healthMu.RUnlock()
	if !at.IsZero() && now.Sub(at) < ttl {
		return cached
	}
	// Проверка идемпотентна и кэшируется: обрыв клиента не должен оставить
	// в кэше ложное unavailable.
	probed := srv.probeSubsystems(context.WithoutCancel(ctx))
	srv.healthMu.Lock()
	defer srv.healthMu.Unlock()
	if !srv.healthAt.IsZero() && now.Sub(srv.healthAt) < srv.healthTTL {
		return srv.healthSubs
	}
	srv.healthSubs, srv.healthAt = probed, now

	return probed
}

// probeSubsystems опрашивает необязательные зависимости. Единственный
// сетевой вызов — docker.Available с собственным таймаутом; push и passkey
// считаются доступными, если сервис собран.
func (srv *Server) probeSubsystems(ctx context.Context) subsystemBody {
	return subsystemBody{
		Docker:  srv.dockerStatus(ctx),
		Push:    optionalSubsystem(srv.deps.Push != nil),
		Passkey: srv.passkeyStatus(),
	}
}

// passkeyStatus проверяет не только наличие сервиса, но и настройку WebAuthn:
// в LAN-режиме маршруты passkey отвечают 503, и health обязан это показывать.
func (srv *Server) passkeyStatus() string {
	if srv.deps.Passkeys == nil {
		return subsystemDisabled
	}
	if availability, ok := srv.deps.Passkeys.(PasskeyAvailability); ok && !availability.PasskeyAvailable() {
		return subsystemUnavailable
	}

	return subsystemOK
}

// dockerStatus проверяет демон Docker, не дольше dockerProbeTimeout.
func (srv *Server) dockerStatus(ctx context.Context) string {
	if srv.deps.Docker == nil {
		return subsystemDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, dockerProbeTimeout)
	defer cancel()
	if srv.deps.Docker.Available(ctx) {
		return subsystemOK
	}

	return subsystemUnavailable
}

// optionalSubsystem переводит наличие необязательной зависимости в статус.
func optionalSubsystem(configured bool) string {
	if configured {
		return subsystemOK
	}

	return subsystemDisabled
}

// handleAPINotFound отвечает JSON-конвертом на неизвестные API-пути
// и на несовпадение метода.
func (srv *Server) handleAPINotFound(w http.ResponseWriter, _ *http.Request) {
	srv.writeError(w, http.StatusNotFound, "not_found", "not found")
}

// writeJSON отдаёт значение как JSON; ошибку кодирования пишет в лог,
// потому что заголовки и статус уже отправлены.
func (srv *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		srv.deps.Logger.Error("encode response", "status", status, "error", err)
	}
}

// writeError отдаёт ошибку в едином конверте.
func (srv *Server) writeError(w http.ResponseWriter, status int, code, message string) {
	srv.writeJSON(w, status, errorBody{Code: code, Message: message})
}

// decodeJSON читает JSON с ограничением размера тела и запретом хвоста:
// лишние данные после объекта означают ошибку клиента, а не тихо игнорируются.
func (srv *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := decoder.Decode(dst); err != nil {
		//nolint:errcheck // AsType возвращает найденное значение и признак, а не ошибку.
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			srv.writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body is too large")

			return false
		}
		srv.writeError(w, http.StatusBadRequest, "bad_json", "invalid body")

		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		srv.writeError(w, http.StatusBadRequest, "bad_json", "unexpected trailing data")

		return false
	}

	return true
}

// sameOrigin проверяет CSRF-контракт для изменяющих запросов: браузер обязан
// прислать X-Requested-With: bellhop, а Origin, если он есть, должен
// совпадать с Host запроса или с публичным хостом панели. GET/HEAD/OPTIONS
// не проверяются: SSE и чтение не меняют состояние.
func (srv *Server) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !safeMethod(r.Method) && !srv.apiRequestAllowed(r) {
			srv.writeError(w, http.StatusForbidden, "forbidden", "request rejected")

			return
		}
		next.ServeHTTP(w, r)
	})
}

// apiRequestAllowed проверяет заголовки изменяющего запроса.
func (srv *Server) apiRequestAllowed(r *http.Request) bool {
	if r.Header.Get(apiHeaderName) != apiHeaderValue {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	host, ok := originHost(origin)
	if !ok {
		return false
	}
	if strings.EqualFold(host, r.Host) {
		return true
	}

	return srv.deps.PublicOrigin != "" && strings.EqualFold(host, srv.deps.PublicOrigin)
}

// safeMethod сообщает, что метод не меняет состояние и не требует CSRF-проверки.
func safeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// originHost достаёт хост из Origin; "null" и мусор дают false.
func originHost(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", false
	}

	return parsed.Host, true
}

func (srv *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			srv.deps.Logger.Error("panic",
				"path", r.URL.Path,
				"recover", rec,
				"stack", string(debug.Stack()),
			)
			// Ответ уже начат (например, SSE): JSON-конверт испортил бы поток,
			// поэтому обрываем соединение. net/http не логирует ErrAbortHandler.
			if sw, ok := w.(*statusWriter); ok && sw.wrote {
				panic(http.ErrAbortHandler)
			}
			srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
		}()
		next.ServeHTTP(w, r)
	})
}

func (srv *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestID := newRequestID()
		w.Header().Set("X-Request-ID", requestID)
		sw := &statusWriter{ResponseWriter: w}
		defer func() {
			status := sw.status
			if !sw.wrote {
				status = http.StatusOK
			}
			srv.deps.Logger.Info("http",
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"bytes", sw.bytes,
				"dur", time.Since(start),
				"remote", r.RemoteAddr,
				"request_id", requestID,
			)
		}()
		next.ServeHTTP(sw, r)
	})
}

// WriteHeader запоминает первый код ответа и передаёт его дальше.
func (sw *statusWriter) WriteHeader(code int) {
	if !sw.wrote {
		sw.status = code
		sw.wrote = true
	}
	sw.ResponseWriter.WriteHeader(code)
}

// Write пишет тело, учитывая объём и неявный статус 200.
func (sw *statusWriter) Write(b []byte) (int, error) {
	if !sw.wrote {
		sw.WriteHeader(http.StatusOK)
	}
	n, err := sw.ResponseWriter.Write(b)
	sw.bytes += n

	return n, err
}

// Unwrap открывает http.ResponseController доступ к исходному writer'у.
func (sw *statusWriter) Unwrap() http.ResponseWriter {
	return sw.ResponseWriter
}

// Flush реализует http.Flusher: сторонние обработчики, проверяющие поддержку
// сброса через type assertion, продолжают её видеть. Ошибку сброса вернуть
// некуда: http.Flusher её не отдаёт, поэтому она только гасит запись.
func (sw *statusWriter) Flush() {
	if err := sw.FlushError(); err != nil {
		return
	}
}

// FlushError сообщает ResponseController, поддерживает ли writer сброс буфера,
// и фиксирует неявный статус 200, если заголовки уже ушли.
func (sw *statusWriter) FlushError() error {
	if err := http.NewResponseController(sw.ResponseWriter).Flush(); err != nil {
		return err
	}
	if !sw.wrote {
		sw.wrote = true
		sw.status = http.StatusOK
	}

	return nil
}

// newRequestID возвращает 8 случайных hex-символов для заголовка X-Request-Id.
func newRequestID() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "00000000"
	}

	return hex.EncodeToString(buf[:])
}
