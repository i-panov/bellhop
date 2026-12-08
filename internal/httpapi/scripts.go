package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/push"
	"bellhop/internal/scripts"
)

const (
	// maxScriptBody — предел тела запроса скрипта в байтах.
	maxScriptBody = 64 << 10
	// defaultRunListLimit — сколько запусков отдаётся без параметра limit.
	defaultRunListLimit = 50
	// minRunListLimit и maxRunListLimit ограничивают параметр limit.
	minRunListLimit = 1
	maxRunListLimit = 200
	// defaultCancelWait — сколько ручка отмены ждёт записи терминального статуса.
	defaultCancelWait = 5 * time.Second
	// replayLineLimit — сколько строк лога отдаётся при повторной подписке.
	replayLineLimit = 200
	// maxLogTail — предел строк, которые можно запросить параметром tail.
	maxLogTail = 5000
	// logTruncatedMarker — маркер обрезки ответа ручки лога: совпадает с
	// маркером раннера при достижении run.log_max_bytes. Байтовый кап
	// действует и на чтение, а не только на запись файла.
	logTruncatedMarker = "--- log truncated ---\n"
	// topicRunPrefix — префикс темы запуска; сама тема — "run:<id>".
	topicRunPrefix = "run:"
	// eventLine и eventDone — имена событий SSE запуска.
	eventLine = "line"
	eventDone = "done"
	// notifySuccessTitle и notifyFailedTitle — заголовки push о завершении.
	notifySuccessTitle = "Скрипт завершён"
	notifyFailedTitle  = "Скрипт не выполнен"
	// opportunisticPruneEvery — как часто завершённый запуск просит
	// подрезать историю: чистка на каждый запуск была бы лишним запросом.
	opportunisticPruneEvery = 10
)

// activeRunEntry — запись активного запуска: ID запуска, имя скрипта и момент
// старта. Хранятся в реестре, чтобы снимок /api/runs/active не ходил в базу.
type activeRunEntry struct {
	runID      int64
	scriptName string
	startedAt  time.Time
}

// runRegistry — активные запуски: скрипт → запуск, отмена и канал завершения.
// Мьютекс закрывает проверку занятости и регистрацию: два запроса к одному
// скрипту не могут одновременно пройти проверку и стартовать процесс.
type runRegistry struct {
	mu      sync.Mutex
	active  map[int64]activeRunEntry
	cancels map[int64]context.CancelFunc
	done    map[int64]chan struct{}
	// stopping запрещает новые запуски: выставляется CancelRuns при
	// остановке сервиса, старты после него отклоняются not_active.
	stopping bool
}

// scriptPatch — поля скрипта, которые можно изменить; nil означает «не менять».
type scriptPatch struct {
	Name           *string       `json:"name"`
	Description    *string       `json:"description"`
	Kind           *scripts.Kind `json:"kind"`
	Path           *string       `json:"path"`
	Inline         *string       `json:"inline"`
	Args           *[]string     `json:"args"`
	TimeoutSec     *int          `json:"timeoutSec"`
	RequireConfirm *bool         `json:"requireConfirm"`
	Dangerous      *bool         `json:"dangerous"`
	Notify         *bool         `json:"notify"`
	Group          *string       `json:"group"`
	Enabled        *bool         `json:"enabled"`
}

// lineBody — данные события line.
type lineBody struct {
	Line string `json:"line"`
}

// doneBody — данные события done завершённого запуска.
type doneBody struct {
	Status   string `json:"status"`
	ExitCode int    `json:"exitCode"`
}

// runStartedBody — ответ POST /api/scripts/{id}/run.
type runStartedBody struct {
	RunID int64 `json:"runId"`
}

// runConflictBody — ответ на конфликт запуска: занятый скрипт или лимит.
type runConflictBody struct {
	Code  string `json:"code"`
	RunID int64  `json:"runId,omitempty"`
}

// newRunRegistry создаёт пустой реестр активных запусков.
func newRunRegistry() *runRegistry {
	return &runRegistry{
		active:  make(map[int64]activeRunEntry),
		cancels: make(map[int64]context.CancelFunc),
		done:    make(map[int64]chan struct{}),
	}
}

// finish снимает регистрацию запуска и будит ожидающих его завершения.
func (reg *runRegistry) finish(scriptID, runID int64) {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	if entry, found := reg.active[scriptID]; found && entry.runID == runID {
		delete(reg.active, scriptID)
	}
	delete(reg.cancels, runID)
	if done, found := reg.done[runID]; found {
		close(done)
		delete(reg.done, runID)
	}
}

// finished возвращает канал завершения запуска, если сервер его отслеживает.
func (reg *runRegistry) finished(runID int64) (<-chan struct{}, bool) {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	done, found := reg.done[runID]

	return done, found
}

// snapshot копирует отмены и каналы завершения под мьютексом, чтобы ожидание
// не держало блокировку.
func (reg *runRegistry) snapshot() ([]context.CancelFunc, []<-chan struct{}) {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	cancels := make([]context.CancelFunc, 0, len(reg.cancels))
	for _, cancel := range reg.cancels {
		cancels = append(cancels, cancel)
	}
	waiters := make([]<-chan struct{}, 0, len(reg.done))
	for _, done := range reg.done {
		waiters = append(waiters, done)
	}

	return cancels, waiters
}

// CancelRuns отменяет все активные запуски. Вызывается при остановке сервиса,
// чтобы процессы получили Kill, а их итог успел попасть в базу.
func (srv *Server) CancelRuns(ctx context.Context) {
	srv.runs.mu.Lock()
	srv.runs.stopping = true
	srv.runs.mu.Unlock()
	cancels, _ := srv.runs.snapshot()
	for _, cancel := range cancels {
		cancel()
	}
	if len(cancels) > 0 {
		srv.deps.Logger.InfoContext(ctx, "cancelling active runs", "runs", len(cancels))
	}
}

// WaitRuns ждёт завершения запусков, активных на момент вызова, до отмены ctx.
// Таймаут означает, что их записи останутся в running до стартовой сверки.
func (srv *Server) WaitRuns(ctx context.Context) error {
	_, waiters := srv.runs.snapshot()
	for _, done := range waiters {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return nil
}

// registerScriptRoutes добавляет маршруты реестра скриптов и запусков.
func (srv *Server) registerScriptRoutes() {
	srv.mux.HandleFunc("GET /api/scripts", srv.requireSession(srv.handleScriptsList))
	srv.mux.HandleFunc("GET /api/scripts/files", srv.requireSession(srv.handleScriptFiles))
	srv.mux.HandleFunc("POST /api/scripts", srv.requireSession(srv.handleScriptCreate))
	srv.mux.HandleFunc("PATCH /api/scripts/{id}", srv.requireSession(srv.handleScriptPatch))
	srv.mux.HandleFunc("DELETE /api/scripts/{id}", srv.requireSession(srv.handleScriptDelete))
	srv.mux.HandleFunc("POST /api/scripts/{id}/run", srv.requireSession(srv.handleScriptRun))
	srv.mux.HandleFunc("GET /api/runs", srv.requireSession(srv.handleRunsList))
	srv.mux.HandleFunc("GET /api/runs/{id}", srv.requireSession(srv.handleRunGet))
	srv.mux.HandleFunc("POST /api/runs/{id}/cancel", srv.requireSession(srv.handleRunCancel))
	srv.mux.HandleFunc("GET /api/runs/{id}/log", srv.requireSession(srv.handleRunLog))
	srv.mux.HandleFunc("GET /api/stream/runs/{id}", srv.requireSession(srv.handleRunStream))
}

// handleScriptsList отдаёт все записи реестра.
func (srv *Server) handleScriptsList(w http.ResponseWriter, r *http.Request) {
	items, err := srv.deps.Store.ListScripts(r.Context())
	if err != nil {
		srv.writeInternalError(w, "list scripts", err)

		return
	}
	srv.writeJSON(w, http.StatusOK, items)
}

// handleScriptFiles отдаёт список исполняемых файлов в папке скриптов.
func (srv *Server) handleScriptFiles(w http.ResponseWriter, _ *http.Request) {
	list, err := srv.deps.Registry.ListFiles()
	if err != nil {
		srv.writeInternalError(w, "list script files", err)

		return
	}
	srv.writeJSON(w, http.StatusOK, list)
}

// handleScriptCreate проверяет и сохраняет новый скрипт.
func (srv *Server) handleScriptCreate(w http.ResponseWriter, r *http.Request) {
	var input scripts.Script
	if !srv.decodeScript(w, r, &input) {
		return
	}
	// Создание скрипта — это потенциальное выполнение кода: требуем passkey
	// независимо от флага dangerous.
	if !srv.requireStepUp(w, r) {
		return
	}
	normalized, err := srv.deps.Registry.Validate(input)
	if err != nil {
		srv.writeError(w, http.StatusUnprocessableEntity, "invalid_script", err.Error())

		return
	}
	created, err := srv.deps.Store.CreateScript(r.Context(), &normalized)
	if err != nil {
		srv.writeInternalError(w, "create script", err)

		return
	}
	srv.publishScriptChanged(created.ID, scriptActionCreated)
	srv.writeJSON(w, http.StatusCreated, created)
}

// handleScriptPatch меняет только присланные поля и сохраняет запись.
func (srv *Server) handleScriptPatch(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "script id must be a positive number")

		return
	}
	// Любая правка скрипта может изменить выполняемый код: passkey обязателен.
	if !srv.requireStepUp(w, r) {
		return
	}
	script, err := srv.deps.Store.GetScript(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get script", "script", err)

		return
	}
	var patch scriptPatch
	if !srv.decodeScript(w, r, &patch) {
		return
	}
	normalized, err := srv.deps.Registry.Validate(patch.apply(script))
	if err != nil {
		srv.writeError(w, http.StatusUnprocessableEntity, "invalid_script", err.Error())

		return
	}
	if err := srv.deps.Store.UpdateScript(r.Context(), &normalized); err != nil {
		srv.writeStoreError(w, "update script", "script", err)

		return
	}
	srv.publishScriptChanged(normalized.ID, scriptActionUpdated)
	srv.writeJSON(w, http.StatusOK, normalized)
}

// handleScriptDelete удаляет скрипт, его запуски и файлы их логов. Активный
// запуск блокирует удаление: процесс писал бы в удалённую запись.
func (srv *Server) handleScriptDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "script id must be a positive number")

		return
	}
	// Удаление скрипта тоже меняет набор доступного кода: passkey обязателен.
	if !srv.requireStepUp(w, r) {
		return
	}
	// Критическая секция удаления под мьютексом реестра: проверка занятости и
	// удаление записи сериализованы со startRun, иначе стартовавший между ними
	// запуск оставит процесс-призрак. Вызовы базы под мьютексом осознанны:
	// удаление редко, блокировка короткая.
	srv.runs.mu.Lock()
	defer srv.runs.mu.Unlock()
	if entry, found := srv.runs.active[id]; found {
		srv.writeJSON(w, http.StatusConflict, runConflictBody{Code: "script_running", RunID: entry.runID})

		return
	}
	logs, err := srv.deps.Store.RunLogPaths(r.Context(), id)
	if err != nil {
		srv.writeInternalError(w, "script run logs", err)

		return
	}
	if err := srv.deps.Store.DeleteScript(r.Context(), id); err != nil {
		srv.writeStoreError(w, "delete script", "script", err)

		return
	}
	srv.publishScriptChanged(id, scriptActionDeleted)
	if err := scripts.RemoveLogFiles(srv.deps.Runner.LogDir(), logs); err != nil {
		srv.deps.Logger.Warn("remove run logs", "script_id", id, "error", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleScriptRun регистрирует запуск и отвечает 202; выполнение идёт в горутине.
func (srv *Server) handleScriptRun(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "script id must be a positive number")

		return
	}
	script, err := srv.deps.Store.GetScript(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get script", "script", err)

		return
	}
	// Спецификация требует свежий passkey-ассерт для опасных скриптов: без
	// step-up такой запуск не начинается.
	if script.Dangerous && !srv.requireStepUp(w, r) {
		return
	}
	srv.startRun(w, r, script)
}

// startRun занимает слот запуска, отвечает 202 и уходит в горутину. Проверки
// занятости и лимита идут под мьютексом вместе с записью в базу, поэтому
// ответ на конфликт всегда предшествует старту процесса. Горутина стартует
// раньше записи ответа: паника исполнения не должна оставить запись без
// обработчика.
//
//nolint:gocritic // Script передаётся по значению по контракту API.
func (srv *Server) startRun(w http.ResponseWriter, r *http.Request, script scripts.Script) {
	if !script.Enabled {
		srv.writeJSON(w, http.StatusConflict, runConflictBody{Code: "script_disabled"})

		return
	}
	srv.runs.mu.Lock()
	if srv.runs.stopping {
		srv.runs.mu.Unlock()
		srv.writeJSON(w, http.StatusConflict, runConflictBody{Code: "not_active"})

		return
	}
	if activeID, found := srv.runs.active[script.ID]; found {
		srv.runs.mu.Unlock()
		srv.writeJSON(w, http.StatusConflict, runConflictBody{Code: "already_running", RunID: activeID.runID})

		return
	}
	if len(srv.runs.active) >= srv.deps.Runner.MaxConcurrent() {
		srv.runs.mu.Unlock()
		srv.writeJSON(w, http.StatusConflict, runConflictBody{Code: "too_many_runs"})

		return
	}
	runID, err := srv.deps.Store.StartRun(r.Context(), script.ID, r.UserAgent(), srv.clientIP(r))
	if err != nil {
		srv.runs.mu.Unlock()
		srv.writeStoreError(w, "start run", "script", err)

		return
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	startedAt := time.Now().UTC()
	srv.runs.active[script.ID] = activeRunEntry{
		runID:      runID,
		scriptName: script.Name,
		startedAt:  startedAt,
	}
	srv.runs.cancels[runID] = cancel
	srv.runs.done[runID] = make(chan struct{})
	srv.runs.mu.Unlock()

	// Событие started публикуется до старта горутины: подписчик другого
	// устройства гарантированно увидит started раньше finished, даже если
	// исполнитель падает сразу.
	srv.publishRunStarted(script.ID, script.Name, runID)
	go srv.executeRun(runCtx, cancel, runID, script, startedAt)
	srv.writeJSON(w, http.StatusAccepted, runStartedBody{RunID: runID})
}

// executeRun исполняет скрипт, пишет итог и раздаёт вывод в тему запуска.
// Событие line может потеряться при переполнении буфера подписчика, поэтому
// авторитетный done публикуется последним и дублируется каналом завершения
// запуска: поток перечитывает итог из базы (см. streamRun).
//
// Путь файла лога сохраняется в базе до старта процесса: журнал доступен
// через GET /api/runs/{id}/log во время выполнения, а стартовая уборка не
// удаляет файл, если процесс упадёт до FinishRun.
//
//nolint:gocritic // Script передаётся по значению по контракту API.
func (srv *Server) executeRun(
	ctx context.Context,
	cancel context.CancelFunc,
	runID int64,
	script scripts.Script,
	startedAt time.Time,
) {

	defer cancel()
	defer srv.runs.finish(script.ID, runID)

	topic := runTopic(runID)
	sequence := 0
	nextID := func() string {
		sequence++
		return strconv.Itoa(sequence)
	}
	// finalize публикует итог запуска ровно один раз: обычный путь и паника
	// делят один флаг, поэтому паника после публикации (например, в
	// notifyRunFinished) не дублирует done и повторный FinishRun.
	finalized := false
	finalize := func(run *scripts.Run) {
		if finalized {
			return
		}
		finalized = true
		srv.finishRun(ctx, runID, run)
		srv.pruneRunsAfterFinish(ctx)
		srv.publishDone(topic, nextID(), run.Status, run.ExitCode)
		srv.publishRunFinished(script.ID, script.Name, runID, run.Status, run.ExitCode)
	}
	// Паника исполнителя не должна оставлять запись в running и подписчиков
	// без done: закрываем запуск и публикуем итог.
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		srv.deps.Logger.Error("run panicked",
			"run", runID, "script_id", script.ID,
			"recover", rec, "stack", string(debug.Stack()),
		)
		failed := scripts.Run{
			ScriptID:   script.ID,
			Status:     scripts.StatusFailed,
			ExitCode:   -1,
			StartedAt:  startedAt,
			FinishedAt: time.Now().UTC(),
		}
		finalize(&failed)
	}()

	run, err := srv.deps.Runner.RunWithLogPath(ctx, script, func(line string) {
		srv.deps.Broker.PublishTopic(topic, Event{ID: nextID(), Name: eventLine, Data: lineBody{Line: truncateSSELine(line)}})
	}, func(logPath string) {
		srv.storeRunLogPath(ctx, runID, logPath)
	})
	if err != nil {
		srv.deps.Logger.Warn("run not started", "run", runID, "script_id", script.ID, "error", err)
	}
	run.ID, run.ScriptID = runID, script.ID
	finalize(&run)
	srv.notifyRunFinished(&script, &run)
}

// storeRunLogPath сохраняет путь файла лога и не мешает запуску при сбое:
// журнал останется доступен только после завершения, как раньше. Удалённая
// запись (скрипт убрали во время запуска) даёт ErrNotFound и тоже не мешает.
func (srv *Server) storeRunLogPath(ctx context.Context, runID int64, logPath string) {
	if err := srv.deps.Store.SetRunLogPath(context.WithoutCancel(ctx), runID, logPath); err != nil {
		srv.deps.Logger.Warn("store run log path", "run", runID, "error", err)
	}
}

// notifyRunFinished ставит уведомление о завершении запуска, если скрипт его
// просит и WebPush включён. Рассылка асинхронная: завершение запуска не ждёт
// push-сервисы.
func (srv *Server) notifyRunFinished(script *scripts.Script, run *scripts.Run) {
	if !script.Notify || srv.deps.Push == nil {
		return
	}
	title := notifyFailedTitle
	if run.Status == scripts.StatusSuccess {
		title = notifySuccessTitle
	}
	duration := formatRunDuration(run.FinishedAt.Sub(run.StartedAt))
	srv.deps.Push.NotifyAsync(push.Payload{
		Title: title,
		Body:  script.Name + " · код " + strconv.Itoa(run.ExitCode) + " · " + duration,
		URL:   "/runs/" + strconv.FormatInt(run.ID, 10),
	})
}

// formatRunDuration печатает длительность запуска компактно: «3s», «1m 3s»,
// «2h 5m 9s». Отрицательная длительность (неизвестные отметки времени) даёт
// «0s», а не знак минус.
func formatRunDuration(d time.Duration) string {
	seconds := max(int64(d.Round(time.Second)/time.Second), 0)
	minutes, seconds := seconds/60, seconds%60
	hours, minutes := minutes/60, minutes%60
	switch {
	case hours > 0:
		return fmt.Sprintf("%dh %dm %ds", hours, minutes, seconds)
	case minutes > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// finishRun записывает итог запуска. Удалённая запись (скрипт убрали во время
// запуска) не считается сбоем: каскад уже удалил её из базы.
func (srv *Server) finishRun(ctx context.Context, runID int64, run *scripts.Run) {
	if err := srv.deps.Store.FinishRun(context.WithoutCancel(ctx), runID, run); err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			srv.deps.Logger.Debug("run row is gone", "run", runID)

			return
		}
		srv.deps.Logger.Error("finish run", "run", runID, "error", err)
	}
}

// pruneRunsAfterFinish просит владельца подрезать историю запусков после
// каждого pruneEvery-го завершённого запуска. Чистка идёт в горутине запуска:
// HTTP-ответ давно отправлен, а следующий запуск не ждёт базы.
func (srv *Server) pruneRunsAfterFinish(ctx context.Context) {
	if srv.deps.RunPruner == nil || srv.pruneEvery == 0 {
		return
	}
	if srv.finishedRuns.Add(1)%srv.pruneEvery != 0 {
		return
	}
	srv.deps.RunPruner(context.WithoutCancel(ctx))
}

// publishDone публикует итог запуска в его тему.
func (srv *Server) publishDone(topic, eventID, status string, exitCode int) {
	srv.deps.Broker.PublishTopic(topic, Event{
		ID:   eventID,
		Name: eventDone,
		Data: doneBody{Status: status, ExitCode: exitCode},
	})
}

// handleRunsList отдаёт последние запуски с фильтром по скрипту.
func (srv *Server) handleRunsList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	scriptID, ok := parseScriptFilter(query.Get("script_id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "script_id must be a non-negative number")

		return
	}
	limit, ok := parseRunLimit(query.Get("limit"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_limit", "limit must be a number")

		return
	}
	items, err := srv.deps.Store.ListRuns(r.Context(), scriptID, limit)
	if err != nil {
		srv.writeInternalError(w, "list runs", err)

		return
	}
	srv.writeJSON(w, http.StatusOK, items)
}

// handleRunGet отдаёт один запуск.
func (srv *Server) handleRunGet(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "run id must be a positive number")

		return
	}
	run, err := srv.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get run", "run", err)

		return
	}
	srv.writeJSON(w, http.StatusOK, run)
}

// handleRunCancel отменяет активный запуск и ждёт записи итога. Ответ 204
// означает, что GET /api/runs/{id} уже отдаст терминальный статус; 409
// not_running — запуск завершён, not_active — сервер его не отслеживает,
// cancel_pending — процесс не завершился за отведённое время.
func (srv *Server) handleRunCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "run id must be a positive number")

		return
	}
	run, err := srv.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get run", "run", err)

		return
	}
	if run.Status != scripts.StatusRunning {
		srv.writeError(w, http.StatusConflict, "not_running", "run has already finished")

		return
	}

	srv.runs.mu.Lock()
	cancel := srv.runs.cancels[id]
	done := srv.runs.done[id]
	srv.runs.mu.Unlock()
	if cancel == nil {
		// Запись running без активного запуска: прошлый процесс упал или
		// запуск уже снят с учёта. Отменять нечего.
		srv.writeError(w, http.StatusConflict, "not_active", "run is not active")

		return
	}
	cancel()
	timedOut := false
	if done != nil {
		timer := time.NewTimer(srv.cancelWait)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
			timedOut = true
		case <-r.Context().Done():
			timer.Stop()

			return
		}
	}
	if timedOut {
		srv.writeCancelTimeout(w, r, id)

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeCancelTimeout дочитывает состояние после таймаута ожидания: успевший
// завершиться запуск отдаёт 204, ещё идущий — 409 cancel_pending.
func (srv *Server) writeCancelTimeout(w http.ResponseWriter, r *http.Request, runID int64) {
	srv.deps.Logger.Warn("cancel wait timeout", "run", runID)

	run, err := srv.deps.Store.GetRun(r.Context(), runID)
	if err != nil {
		srv.writeStoreError(w, "get run", "run", err)

		return
	}
	if run.Status == scripts.StatusRunning {
		srv.writeError(w, http.StatusConflict, "cancel_pending", "run is still finishing")

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRunLog отдаёт файл лога запуска как text/plain.
func (srv *Server) handleRunLog(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "run id must be a positive number")

		return
	}
	run, err := srv.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get run", "run", err)

		return
	}
	if !logPathInDir(srv.deps.Runner.LogDir(), run.LogPath) {
		srv.writeError(w, http.StatusNotFound, "no_log", "log file is missing")

		return
	}
	// Лексическая проверка выше не видит подмены цели: файл лога заменяют
	// симлинком на чужой файл, а os.Open идёт по ссылке. Отклоняем симлинк
	// до чтения в любой из веток ниже.
	if logFileIsSymlink(run.LogPath) {
		srv.writeLogSymlinkError(w, id, run.LogPath)

		return
	}
	tail, tailOK := parseLogTail(r.URL.Query().Get("tail"))
	if !tailOK {
		srv.writeError(w, http.StatusBadRequest, "bad_tail", "tail must be a positive number")

		return
	}
	logCap := srv.deps.Runner.LogMax()
	if tail > 0 {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		srv.writeTailCapped(w, id, run.LogPath, tail, logCap)

		return
	}
	file, err := openLogFile(run.LogPath)
	if err != nil {
		if logFileIsSymlink(run.LogPath) {
			srv.writeLogSymlinkError(w, id, run.LogPath)

			return
		}
		srv.writeError(w, http.StatusNotFound, "no_log", "log file is missing")

		return
	}
	defer file.Close() //nolint:errcheck // закрытие файла только на чтение не влияет на ответ.

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err := copyLogCapped(w, file, logCap); err != nil {
		srv.deps.Logger.Warn("write run log", "run", id, "error", err)
	}
}

// writeTailCapped отдаёт последние строки лога, ограничивая объём ответа
// капом в байтах: maxLogTail строк по 8 МиБ теоретически дают 40 ГиБ.
// Ответ, обрезанный капом, заканчивается маркером, как файл раннера при
// переполнении. Принимает только нужные поля запуска, а не весь Run.
func (srv *Server) writeTailCapped(w http.ResponseWriter, runID int64, logPath string, tail int, maxBytes int64) {
	// Файл больше капа: окно чтения с конца заведомо не покрыло весь лог,
	// ответ неполный даже если строки влезли в кап построчно.
	capped := false
	if info, err := os.Stat(filepath.Clean(logPath)); err == nil && info.Size() > maxBytes {
		capped = true
	}
	var written int64
	for _, line := range tailLines(logPath, srv.deps.Runner.LogDir(), tail, maxBytes) {
		if written+int64(len(line)+1) > maxBytes {
			capped = true

			break
		}
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			srv.deps.Logger.Warn("write run log", "run", runID, "error", err)

			return
		}
		written += int64(len(line) + 1)
	}
	if capped {
		if _, err := io.WriteString(w, logTruncatedMarker); err != nil {
			srv.deps.Logger.Warn("write run log", "run", runID, "error", err)
		}
	}
}

// copyLogCapped отдаёт файл лога, ограничивая объём капом в байтах.
// Превышение капа закрывается маркером, как обрезанный раннером файл.
func copyLogCapped(w io.Writer, file *os.File, maxBytes int64) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat log: %w", err)
	}
	if info.Size() <= maxBytes {
		_, err := io.Copy(w, file)

		return err
	}
	if _, err := io.CopyN(w, file, maxBytes); err != nil {
		return err
	}
	_, err = io.WriteString(w, logTruncatedMarker)

	return err
}

// writeLogSymlinkError отвечает 422 на симлинк вместо файла лога и
// предупреждает в журнале: подмена файла, созданного раннером, означает
// вмешательство в данные, молча отдавать чужой файл нельзя.
func (srv *Server) writeLogSymlinkError(w http.ResponseWriter, runID int64, path string) {
	srv.deps.Logger.Warn("run log is a symlink", "run", runID, "path", path)
	srv.writeError(w, http.StatusUnprocessableEntity, "invalid_script", "log file is invalid")
}

// handleRunStream отдаёт вывод запуска: хвост лога завершённого запуска или
// живую тему, пока не придёт done либо клиент не отключится.
func (srv *Server) handleRunStream(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "run id must be a positive number")

		return
	}
	// Подписка раньше чтения статуса: done, опубликованный после завершения
	// записи в базу, не потеряется между проверкой и подпиской.
	events, unsubscribe := srv.deps.Broker.SubscribeTopic(runTopic(id))
	defer unsubscribe()

	run, err := srv.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get run", "run", err)

		return
	}
	if run.Status != scripts.StatusRunning {
		srv.serveSSE(w, r, replayRun(run, srv.deps.Runner.LogDir(), srv.deps.Runner.LogMax()))

		return
	}
	finished, tracked := srv.runs.finished(id)
	if !tracked {
		// Запись running без активного запуска: падение прошлого процесса или
		// гонка завершения. Закрываем поток авторитетным done, а не висим.
		srv.serveSSE(w, r, srv.finalDone(r.Context(), id))

		return
	}
	srv.serveSSE(w, r, srv.streamRun(r.Context(), events, finished, id))
}

// replayRun отдаёт хвост лога завершённого запуска и событие done.
func replayRun(run scripts.Run, logDir string, maxBytes int64) <-chan Event { //nolint:gocritic // Run передаётся по значению из выборки базы.
	out := make(chan Event, replayLineLimit+1)
	sequence := 0
	nextID := func() string {
		sequence++
		return strconv.Itoa(sequence)
	}
	for _, line := range tailLines(run.LogPath, logDir, replayLineLimit, maxBytes) {
		out <- Event{ID: nextID(), Name: eventLine, Data: lineBody{Line: truncateSSELine(line)}}
	}
	out <- Event{ID: nextID(), Name: eventDone, Data: doneBody{Status: run.Status, ExitCode: run.ExitCode}}
	close(out)

	return out
}

// streamRun объединяет живые события темы с завершением запуска. Событие line
// может потеряться в буфере подписчика, а done обязано дойти: если брокер его
// вытеснил, итог перечитывается из базы по закрытию канала запуска.
func (srv *Server) streamRun(ctx context.Context, source <-chan Event, finished <-chan struct{}, runID int64) <-chan Event {
	out := make(chan Event, brokerBuffer)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				srv.sendFinalDone(ctx, out, runID)

				return
			case ev, ok := <-source:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
				if ev.Name == eventDone {
					return
				}
			}
		}
	}()

	return out
}

// sendFinalDone отдаёт авторитетный итог запуска из базы.
func (srv *Server) sendFinalDone(ctx context.Context, out chan<- Event, runID int64) {
	status, exitCode := srv.finalStatus(ctx, runID)
	select {
	case out <- Event{Name: eventDone, Data: doneBody{Status: status, ExitCode: exitCode}}:
	case <-ctx.Done():
	}
}

// finalDone отдаёт один кадр done по состоянию записи.
func (srv *Server) finalDone(ctx context.Context, runID int64) <-chan Event {
	out := make(chan Event, 1)
	status, exitCode := srv.finalStatus(ctx, runID)
	out <- Event{Name: eventDone, Data: doneBody{Status: status, ExitCode: exitCode}}
	close(out)

	return out
}

// finalStatus читает итог запуска; запись, всё ещё числящаяся running,
// считается failed: живого запуска за ней нет.
func (srv *Server) finalStatus(ctx context.Context, runID int64) (string, int) {
	run, err := srv.deps.Store.GetRun(context.WithoutCancel(ctx), runID)
	if err != nil || run.Status == scripts.StatusRunning {
		return scripts.StatusFailed, -1
	}

	return run.Status, run.ExitCode
}

// tailLines читает до limit последних строк файла, просматривая с конца не
// больше maxBytes (текущий run.log_max_bytes). Путь обязан лежать внутри
// каталога логов: запись в базе не должна давать чтение произвольного файла.
// Отсутствующий файл даёт пустой хвост.
func tailLines(path, dir string, limit int, maxBytes int64) []string {
	if limit <= 0 || !logPathInDir(dir, path) {
		return nil
	}
	// Нулевой кап означал бы пустое окно чтения: floor в 1 байт вместо паники.
	maxBytes = max(maxBytes, 1)
	file, err := openLogFile(path)
	if err != nil {
		return nil
	}
	defer file.Close() //nolint:errcheck // файл только читается.

	info, err := file.Stat()
	if err != nil {
		return nil
	}
	size := info.Size()
	// Читаем с конца блоками: для последних строк обычно хватает 64 КиБ,
	// окно расширяется только если строк в нём меньше нужного, но никогда
	// не вылезает за байтовый кап ответов ручки лога.
	window := min(int64(64<<10), maxBytes)
	var (
		data  []byte
		start int64
	)
	for {
		if window > size {
			window = size
		}
		start = size - window
		data = make([]byte, window)
		if _, err := file.ReadAt(data, start); err != nil && !errors.Is(err, io.EOF) {
			return nil
		}
		// Первая строка окна может быть обрезана, поэтому считаем только
		// переводы строк.
		if start == 0 || bytes.Count(data, []byte("\n")) >= limit || window >= maxBytes {
			break
		}
		window *= 2
	}
	lines := strings.Split(string(data), "\n")
	if start > 0 && len(lines) > 0 {
		// Первая строка окна обрезана: её начало осталось в файле.
		lines = lines[1:]
	}
	if last := len(lines) - 1; last >= 0 && lines[last] == "" {
		lines = lines[:last]
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}

	return lines
}

// runTopic возвращает тему SSE запуска.
func runTopic(id int64) string {
	return topicRunPrefix + strconv.FormatInt(id, 10)
}

// logPathInDir проверяет, что путь лога абсолютен и лежит внутри каталога,
// которым владеет раннер. Единая реализация — scripts.IsPathInDir.
func logPathInDir(dir, path string) bool {
	return scripts.IsPathInDir(dir, path)
}

// openLogFile открывает файл лога только для чтения, не переходя по симлинку
// в последнем компоненте пути (O_NOFOLLOW, Linux): подменённый лог даёт
// ошибку ELOOP вместо чужого содержимого. Путь уже проверен logPathInDir.
func openLogFile(path string) (*os.File, error) {
	return os.OpenFile(filepath.Clean(path), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// logFileIsSymlink сообщает, является ли путь симлинком (lstat без перехода).
// Отсутствующий файл — не симлинк: его обрабатывает обычная ветка no_log.
func logFileIsSymlink(path string) bool {
	info, err := os.Lstat(filepath.Clean(path))

	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// apply накладывает заданные поля на загруженный скрипт.
func (patch *scriptPatch) apply(script scripts.Script) scripts.Script { //nolint:gocritic // Script передаётся по значению по контракту API.
	if patch.Name != nil {
		script.Name = *patch.Name
	}
	if patch.Description != nil {
		script.Description = *patch.Description
	}
	if patch.Kind != nil {
		script.Kind = *patch.Kind
	}
	if patch.Path != nil {
		script.Path = *patch.Path
	}
	if patch.Inline != nil {
		script.Inline = *patch.Inline
	}
	if patch.Args != nil {
		script.Args = *patch.Args
	}
	if patch.TimeoutSec != nil {
		script.TimeoutSec = *patch.TimeoutSec
	}
	if patch.RequireConfirm != nil {
		script.RequireConfirm = *patch.RequireConfirm
	}
	if patch.Dangerous != nil {
		script.Dangerous = *patch.Dangerous
	}
	if patch.Notify != nil {
		script.Notify = *patch.Notify
	}
	if patch.Group != nil {
		script.Group = *patch.Group
	}
	if patch.Enabled != nil {
		script.Enabled = *patch.Enabled
	}

	return script
}

// decodeScript читает JSON скрипта с ограничением размера тела.
func (srv *Server) decodeScript(w http.ResponseWriter, r *http.Request, dst any) bool {
	return srv.decodeJSON(w, r, dst, maxScriptBody)
}

// parsePathID разбирает положительный идентификатор из пути.
func parsePathID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}

	return id, true
}

// parseScriptFilter разбирает script_id: пустое значение означает все скрипты.
func parseScriptFilter(raw string) (int64, bool) {
	if raw == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return 0, false
	}

	return id, true
}

// parseLogTail разбирает tail: пусто означает весь файл, положительное число
// зажимается в maxLogTail.
func parseLogTail(raw string) (int, bool) {
	if raw == "" {
		return 0, true
	}
	tail, err := strconv.Atoi(raw)
	if err != nil || tail <= 0 {
		return 0, false
	}

	return min(tail, maxLogTail), true
}

// parseRunLimit разбирает limit и зажимает его в диапазон 1..200.
func parseRunLimit(raw string) (int, bool) {
	if raw == "" {
		return defaultRunListLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}

	return min(max(limit, minRunListLimit), maxRunListLimit), true
}

// writeStoreError переводит отсутствие записи в 404, остальное — во 500.
func (srv *Server) writeStoreError(w http.ResponseWriter, operation, entity string, err error) {
	if errors.Is(err, errs.ErrNotFound) {
		srv.writeError(w, http.StatusNotFound, "not_found", entity+" not found")

		return
	}
	srv.writeInternalError(w, operation, err)
}

// writeInternalError логирует сбой и отвечает внутренней ошибкой.
func (srv *Server) writeInternalError(w http.ResponseWriter, operation string, err error) {
	srv.deps.Logger.Error(operation, "error", err)
	srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
}
