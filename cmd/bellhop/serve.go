package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"bellhop/internal/auth"
	"bellhop/internal/config"
	"bellhop/internal/dockerx"
	"bellhop/internal/httpapi"
	"bellhop/internal/metrics"
	"bellhop/internal/procs"
	"bellhop/internal/push"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/version"
)

const (
	// dataDirMode — права каталога данных: доступ только владельцу.
	dataDirMode os.FileMode = 0o700
	// dbFileName — имя файла базы в каталоге данных.
	dbFileName = "bellhop.db"
	// runLogDir — подкаталог логов запусков внутри каталога данных.
	runLogDir = "runs"
	// runConcurrency — сколько запусков разрешено одновременно.
	runConcurrency = 3
	// runHistoryPerScript — сколько последних запусков хранится на скрипт.
	runHistoryPerScript = 50
	// runHistoryTotal — сколько последних запусков хранится всего.
	runHistoryTotal = 200
	// runPruneInterval — период фоновой чистки истории запусков.
	runPruneInterval = 24 * time.Hour
	// readHeaderTimeout — предел чтения заголовков запроса.
	readHeaderTimeout = 10 * time.Second
	// idleTimeout — предел простоя keep-alive соединения.
	idleTimeout = 120 * time.Second
	// shutdownTimeout — сколько ждём мягкого завершения перед обрывом SSE.
	shutdownTimeout = 10 * time.Second
	// runDrainTimeout — сколько при остановке ждём активные запуски.
	runDrainTimeout = 5 * time.Second
	// rpDisplayName — имя панели в диалоге создания passkey.
	rpDisplayName = "Bellhop"
)

// app — собранные зависимости сервиса. Поля разделены, чтобы тесты могли
// проверить композицию, не поднимая сокет.
type app struct {
	cfg     config.Config
	st      *store.Store
	broker  *httpapi.Broker
	sampler *metrics.Sampler
	sensors *metrics.Sensors
	auth    *auth.Manager
	server  *httpapi.Server
	// lock — эксклюзивная блокировка каталога данных: второй serve на том же
	// каталоге не должен пометить живые запуски первого как failed.
	lock *os.File
}

// newApp собирает зависимости сервиса по конфигу: без сети и без обработки
// сигналов, поэтому композицию можно проверить в тесте. Сначала берётся
// эксклюзивная блокировка каталога данных, и только потом запуски, оставшиеся
// в running после падения прошлого процесса, помечаются failed: второй serve
// не должен трогать историю живого первого.
//
//nolint:gocritic // cfg — неизменяемый снимок конфига; копия отделяет приложение от правок вызывающего.
func newApp(ctx context.Context, cfg config.Config) (*app, error) {
	if err := os.MkdirAll(cfg.DataDir, dataDirMode); err != nil {
		return nil, fmt.Errorf("data dir %q: %w", cfg.DataDir, err)
	}
	if err := ensurePrivateDir(cfg.DataDir); err != nil {
		return nil, err
	}
	lock, err := acquireInstanceLock(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, filepath.Join(cfg.DataDir, dbFileName))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open store: %w", err), releaseInstanceLock(lock))
	}
	stale, err := st.MarkStaleRuns(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("mark stale runs: %w", err), st.Close(), releaseInstanceLock(lock))
	}
	if stale > 0 {
		slog.Default().Info("marked stale runs as failed", "runs", stale)
	}
	if _, sweepErr := sweepOrphanRunLogs(ctx, st, filepath.Join(cfg.DataDir, runLogDir), slog.Default()); sweepErr != nil {
		slog.Default().Warn("sweep orphan run logs", "error", sweepErr)
	}

	broker := httpapi.NewBroker()
	sampler := metrics.NewSampler()
	sampler.Store = st
	sampler.OnSample = func(snapshot metrics.Snapshot) {
		broker.Publish(httpapi.Event{Name: httpapi.MetricsEventName, Data: snapshot})
	}
	// Период опроса из базы важнее конфига: выбор из UI переживает перезапуск.
	sampler.SetInterval(metricsInterval(ctx, st, cfg.MetricsInterval))
	// Датчики и история серий необязательны: выключенный сбор оставляет
	// маршруты /api/sensors за 503, а остальная панель работает.
	var sensors *metrics.Sensors
	if cfg.SensorsEnabled {
		sensors = metrics.NewSensors()
		sensors.PingTargets = cfg.PingTargets
		sensors.SMARTEnabled = cfg.SMARTEnabled
		sensors.SMARTLabels = cfg.SMARTLabels
		sampler.Sensors = sensors
		sampler.SeriesRolluper = metrics.NewSeriesRolluper()
		sampler.SeriesStore = st
	}

	authMgr := auth.NewManager(st, cfg, newWebAuthn(cfg.PublicURL, slog.Default()))
	var series httpapi.SensorSeries
	if sensors != nil {
		series = st
	}
	procReader := procs.NewReader("")
	deps := httpapi.Deps{
		Version:      version.Info(),
		Logger:       slog.Default(),
		Broker:       broker,
		Metrics:      sampler,
		Rollups:      st,
		Auth:         authMgr,
		Passkeys:     authMgr,
		TrustProxy:   cfg.TrustProxy,
		PublicOrigin: publicOriginHost(cfg.PublicURL),
		LocalMode:    cfg.LocalMode,
		Store:        st,
		Settings:     st,
		Procs:        procReader,
		ProcSignals:  procReader,
		KillPolicy:   procs.NewSignalPolicy(cfg.KillableProcs),
		Sensors:      sensors,
		Series:       series,
		Registry:     scripts.NewRegistry(cfg.ScriptsDir),
		Runner: scripts.NewRunner(
			scripts.ShellExecutor{RunPath: cfg.RunPath, RunHome: cfg.RunHome},
			scripts.Config{
				LogDir:        filepath.Join(cfg.DataDir, runLogDir),
				LogMax:        cfg.RunLogMax,
				MaxConcurrent: runConcurrency,
			},
		),
		RunPruner: func(pruneCtx context.Context) {
			pruneRuns(pruneCtx, st, filepath.Join(cfg.DataDir, runLogDir), slog.Default())
		},
	}
	// Docker не обязателен: сбой конструктора оставляет раздел выключенным,
	// а остальная панель продолжает работать.
	if dockerClient, dockerErr := dockerx.New(cfg.DockerHost); dockerErr != nil {
		slog.Default().Warn("docker client disabled", "host", cfg.DockerHost, "error", dockerErr)
	} else {
		deps.Docker = dockerClient
	}
	// WebPush: пара VAPID создаётся при первом старте. Сбой ключей оставляет
	// push выключенным (маршруты отвечают 503), панель при этом работает.
	if keys, keysErr := push.EnsureKeys(ctx, st); keysErr != nil {
		slog.Default().Warn("push disabled", "error", keysErr)
	} else {
		deps.Push = push.NewService(st, keys, slog.Default())
	}
	srv := httpapi.New(deps)

	return &app{
		cfg:     cfg,
		st:      st,
		broker:  broker,
		sampler: sampler,
		sensors: sensors,
		auth:    authMgr,
		server:  srv,
		lock:    lock,
	}, nil
}

// metricsInterval выбирает период опроса метрик при старте: сохранённая
// настройка важнее конфига, а испорченное или недопустимое значение
// игнорируется, чтобы панель поднялась с рабочим периодом.
func metricsInterval(ctx context.Context, st *store.Store, fallback time.Duration) time.Duration {
	seconds, found, err := st.MetricsInterval(ctx)
	if err != nil {
		slog.Default().Warn("read metrics interval", "error", err)

		return fallback
	}
	if !found || !metrics.ValidIntervalSeconds(seconds) {
		return fallback
	}

	return metrics.IntervalFromSeconds(seconds)
}

// localModeWarning — текст предупреждения о старте без TLS. Cookie сессии в
// локальном режиме идут без Secure: браузер отправит их и по http, поэтому
// такой режим годится только для демонстрации на loopback, не для сети.
func localModeWarning() string {
	return "local mode: http without TLS, cookies are not Secure — use a domain + Caddy in production"
}

// ensurePrivateDir приводит каталог данных к 0700: MkdirAll не меняет права
// существующего каталога, а в нём лежат база с сессиями и ключами push.
func ensurePrivateDir(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("data dir %q: %w", path, err)
	}
	if info.Mode().Perm()&0o077 == 0 {
		return nil
	}
	if err := os.Chmod(path, dataDirMode); err != nil {
		return fmt.Errorf("chmod data dir %q: %w", path, err)
	}

	return nil
}

// listenOnLoopback сообщает, что адрес прослушивания петлевой: панель
// рассчитана на Caddy впереди, прямой доступ по сети обходит TLS.
func listenOnLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

// publicOriginHost возвращает хост публичного адреса панели без схемы и пути:
// проверка Origin принимает его наравне с Host запроса.
func publicOriginHost(publicURL string) string {
	parsed, err := url.Parse(publicURL)
	if err != nil {
		return ""
	}

	return parsed.Host
}

// newWebAuthn собирает обёртку WebAuthn для публичного адреса панели: rpID —
// хост без порта, origin — сам адрес без хвостового слэша. Сбой не мешает
// старту: панель работает в LAN-режиме, passkey-маршруты отвечают 503, а
// опасные действия недоступны, пока passkey не настроен.
//
//nolint:ireturn // интерфейс возвращается намеренно: менеджер принимает его и в тестах.
func newWebAuthn(publicURL string, logger *slog.Logger) auth.WebAuthn {
	parsed, err := url.Parse(publicURL)
	// WebAuthn работает только в защищённом контексте: без https-домена
	// браузер отклонит церемонию, поэтому обёртка не собирается.
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		logger.Warn("passkey disabled: public url is not an https origin", "public_url", publicURL)

		return nil
	}
	web, err := auth.NewWebAuthn(parsed.Hostname(), strings.TrimSuffix(publicURL, "/"), rpDisplayName)
	if err != nil {
		logger.Warn("passkey disabled", "public_url", publicURL, "error", err)

		return nil
	}

	return web
}

// close освобождает ресурсы приложения. База закрывается до блокировки:
// второй процесс не должен открыть каталог, пока первый ещё пишет в базу.
func (a *app) close() error {
	return errors.Join(a.st.Close(), releaseInstanceLock(a.lock))
}

// stop гасит активные запуски, дожидается фоновых циклов, останавливает
// сэмплер и закрывает базу. Порядок важен: FinishRun отменённых запусков
// пишет в базу, поэтому она закрывается последней. Если ожидание не
// уложилось в ctx, записи останутся в running до стартовой сверки.
func (a *app) stop(ctx context.Context, background <-chan struct{}, logger *slog.Logger) error {
	a.server.CancelRuns(ctx)
	if err := a.server.WaitRuns(ctx); err != nil {
		logger.Warn("runs did not finish before shutdown", "error", err)
	}
	select {
	case <-background:
	case <-time.After(shutdownTimeout):
		logger.Warn("background did not stop before shutdown", "timeout", shutdownTimeout)
	}
	a.sampler.Stop(context.WithoutCancel(ctx))

	return a.close()
}

// pruneRunsWith удаляет запуски сверх лимитов истории и их файлы логов.
// runsDir ограничивает удаление каталогом логов: повреждённая строка в базе
// не должна удалять произвольный файл.
func pruneRunsWith(ctx context.Context, st *store.Store, runsDir string, perScript, total int, logger *slog.Logger) {
	paths, err := st.PruneRuns(ctx, perScript, total)
	if err != nil {
		logger.Warn("prune runs", "error", err)

		return
	}
	if err := scripts.RemoveLogFiles(runsDir, paths); err != nil {
		logger.Warn("remove pruned run logs", "error", err)
	}
	if len(paths) > 0 {
		logger.Info("pruned runs", "logs", len(paths))
	}
}

// pruneRuns применяет штатные лимиты истории запусков.
func pruneRuns(ctx context.Context, st *store.Store, runsDir string, logger *slog.Logger) {
	pruneRunsWith(ctx, st, runsDir, runHistoryPerScript, runHistoryTotal, logger)
}

// pruneChallenges удаляет истёкшие церемонии WebAuthn: брошенные входы и
// подтверждения иначе оставались бы в базе навсегда.
func pruneChallenges(ctx context.Context, st *store.Store, logger *slog.Logger) {
	removed, err := st.PruneExpiredChallenges(ctx, time.Now())
	if err != nil {
		logger.Warn("prune challenges", "error", err)

		return
	}
	if removed > 0 {
		logger.Info("pruned challenges", "keys", removed)
	}
}

// pruneExpiredAuth удаляет истёкшие сессии и токены пейринга: без чистки
// таблицы растут от каждого входа и каждой команды pair.
func pruneExpiredAuth(ctx context.Context, st *store.Store, logger *slog.Logger) {
	sessions, tokens, err := st.PruneExpiredAuth(ctx, time.Now())
	if err != nil {
		logger.Warn("prune auth", "error", err)

		return
	}
	if sessions > 0 || tokens > 0 {
		logger.Info("pruned auth", "sessions", sessions, "pair_tokens", tokens)
	}
}

// pruneRunsLoop чистит историю, истёкшие церемонии и сессии сразу при старте
// и далее раз в сутки.
func pruneRunsLoop(ctx context.Context, st *store.Store, runsDir string, logger *slog.Logger) {
	ticker := time.NewTicker(runPruneInterval)
	defer ticker.Stop()

	pruneRuns(ctx, st, runsDir, logger)
	pruneChallenges(ctx, st, logger)
	pruneExpiredAuth(ctx, st, logger)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pruneRuns(ctx, st, runsDir, logger)
			pruneChallenges(ctx, st, logger)
			pruneExpiredAuth(ctx, st, logger)
		}
	}
}

// runServe поднимает сервис по настройкам окружения и работает до отмены ctx
// или сигнала SIGINT/SIGTERM, после чего мягко гасит HTTP, запуски и сэмплер.
//
//nolint:gocritic // Config передаётся значением по контракту CLI.
func runServe(ctx context.Context, cfg config.Config, configPath string) error {
	logger := slog.Default()
	logger.Info("using config file", "path", configPath)
	if cfg.LocalMode {
		logger.Warn(localModeWarning(), "public_url", cfg.PublicURL)
	}
	if !listenOnLoopback(cfg.Listen) {
		logger.Warn("listen is not loopback: expose the panel through the reverse proxy only",
			"listen", cfg.Listen)
	}

	runCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	application, err := newApp(runCtx, cfg)
	if err != nil {
		return err
	}

	backgroundDone := make(chan struct{})
	go func() {
		defer close(backgroundDone)

		var group sync.WaitGroup
		group.Go(func() { application.sampler.Run(runCtx) })
		group.Go(func() { metrics.PruneLoop(runCtx, application.st, cfg.MetricsTiers(), logger) })
		group.Go(func() { metrics.PruneSeriesLoop(runCtx, application.st, metrics.SeriesTiers(), logger) })
		group.Go(func() {
			pruneRunsLoop(runCtx, application.st, filepath.Join(application.cfg.DataDir, runLogDir), logger)
		})
		if application.sensors != nil {
			group.Go(func() { application.sensors.RunFast(runCtx, application.sampler.CurrentInterval) })
			group.Go(func() { application.sensors.RunPeriodic(runCtx) })
		}
		group.Wait()
	}()

	// WriteTimeout не задаётся: SSE-потоки живут дольше любого разумного
	// таймаута ответа, а обрыв медленных клиентов делает их отмена.
	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           application.server.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		BaseContext: func(net.Listener) context.Context {
			return runCtx
		},
	}
	logger.Info(fmt.Sprintf("bellhop %s listening on %s; pair with: bellhop pair", version.Info(), cfg.Listen))

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.ListenAndServe()
	}()

	err = waitForShutdown(runCtx, server, serveErr, stop, logger)
	// Отмена runCtx останавливает фоновые циклы; активные запуски отвязаны от
	// неё и получают отмену отдельно через CancelRuns.
	stop()
	drainCtx, cancelDrain := context.WithTimeout(context.WithoutCancel(runCtx), runDrainTimeout)
	defer cancelDrain()
	if stopErr := application.stop(drainCtx, backgroundDone, logger); stopErr != nil {
		logger.Warn("close app", "error", stopErr)
	}
	if err != nil {
		return err
	}
	logger.Info("bellhop stopped", "version", version.Info())

	return nil
}

// waitForShutdown ждёт ошибку прослушивания или отмену ctx. По отмене гасит
// сервер мягко, а если SSE-потоки не отпустили соединения за shutdownTimeout —
// обрывает их принудительно.
func waitForShutdown(
	ctx context.Context,
	server *http.Server,
	serveErr <-chan error,
	stopContext func(),
	logger *slog.Logger,
) error {

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("listen %s: %w", server.Addr, err)
		}

		return nil
	case <-ctx.Done():
	}

	// Отменяем базовый контекст запросов до Shutdown: SSE-обработчики
	// завершатся по r.Context().Done(), а не будут ждать дедлайна.
	stopContext()
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("shutdown: %w", err)
		}
		logger.Warn("shutdown deadline exceeded, closing connections", "timeout", shutdownTimeout)
		if err := server.Close(); err != nil {
			return fmt.Errorf("close server: %w", err)
		}
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}

	return nil
}
