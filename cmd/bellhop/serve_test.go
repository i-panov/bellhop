package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bellhop/internal/config"
	"bellhop/internal/errs"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// testConfig возвращает валидный конфиг с каталогами внутри временного.
func testConfig(t *testing.T) config.Config {
	t.Helper()

	dir := t.TempDir()

	return config.Config{
		Listen:     "127.0.0.1:0",
		PublicURL:  "https://bellhop.test",
		DataDir:    filepath.Join(dir, "data"),
		ScriptsDir: filepath.Join(dir, "scripts"),
		RunLogMax:  1 << 20,
		RunPath:    "/usr/bin:/bin",
		RunHome:    dir,
		PairTTL:    time.Minute,
		SessionTTL: time.Hour,
		StepUpTTL:  time.Minute,
	}
}

// apiCall выполняет запрос к тестовому серверу с cookie сессии.
func apiCall(t *testing.T, baseURL, cookie, method, path, body string) (int, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "bellhop")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "__Host-bellhop_session", Value: cookie})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}

	return resp.StatusCode, raw
}

// pairDevice обменивает токен пейринга на cookie сессии.
func pairDevice(t *testing.T, baseURL, token string) string {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+"/api/pair",
		strings.NewReader(`{"token":"`+token+`"}`))
	if err != nil {
		t.Fatalf("new pair request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "bellhop")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read pair response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair status = %d: %s", resp.StatusCode, raw)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "__Host-bellhop_session" {
			return cookie.Value
		}
	}
	t.Fatal("pair response has no session cookie")

	return ""
}

func TestRunServeRejectsInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "public_url: http://insecure.test\nscripts_dir: " + dir + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	err := run(context.Background(), []string{"serve", "--config", path}, io.Discard)
	if err == nil {
		t.Fatal("runServe with an http public url = nil, want error")
	}
	if !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("runServe error = %v, want errs.ErrInvalid", err)
	}
	if !strings.Contains(err.Error(), "config:") {
		t.Errorf("runServe error = %q, want a config prefix", err)
	}
}

func TestNewAppServesHealth(t *testing.T) {
	t.Parallel()

	application, err := newApp(t.Context(), testConfig(t))
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	t.Cleanup(func() {
		if err := application.close(); err != nil {
			t.Errorf("close app: %v", err)
		}
	})

	if application.broker == nil || application.sampler == nil || application.auth == nil {
		t.Fatal("newApp left dependencies unset")
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/health", http.NoBody)
	application.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, `"status":"ok"`) {
		t.Errorf("health body = %q, want status ok", body)
	}
}

// seedMetricsInterval сохраняет период опроса в базе каталога данных до
// запуска приложения.
//
//nolint:gocritic // cfg — неизменяемый снимок конфига, как и в newApp.
func seedMetricsInterval(t *testing.T, cfg config.Config, seconds int) {
	t.Helper()

	if err := os.MkdirAll(cfg.DataDir, dataDirMode); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	st, err := store.Open(t.Context(), filepath.Join(cfg.DataDir, dbFileName))
	if err != nil {
		t.Fatalf("open seed store: %v", err)
	}
	if err := st.SetMetricsInterval(t.Context(), seconds); err != nil {
		t.Fatalf("set metrics interval: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}
}

// closeApp закрывает приложение после теста.
func closeApp(t *testing.T, application *app) {
	t.Helper()

	t.Cleanup(func() {
		if err := application.close(); err != nil {
			t.Errorf("close app: %v", err)
		}
	})
}

// TestNewAppAppliesPersistedMetricsInterval проверяет, что newApp берёт
// сохранённый период из базы и применяет его до Run.
func TestNewAppAppliesPersistedMetricsInterval(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	cfg.MetricsInterval = 5 * time.Second
	seedMetricsInterval(t, cfg, 30)

	application, err := newApp(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	closeApp(t, application)

	if got := application.sampler.CurrentInterval(); got != 30*time.Second {
		t.Errorf("sampler interval = %v, want the persisted 30s", got)
	}
}

// TestNewAppUsesConfigMetricsInterval проверяет запасной вариант: без
// сохранённой настройки действует период из конфига.
func TestNewAppUsesConfigMetricsInterval(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	cfg.MetricsInterval = 10 * time.Second

	application, err := newApp(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	closeApp(t, application)

	if got := application.sampler.CurrentInterval(); got != 10*time.Second {
		t.Errorf("sampler interval = %v, want the configured 10s", got)
	}
}

// TestNewAppIgnoresInvalidPersistedInterval проверяет, что испорченное
// значение в базе не ломает старт: остаётся период из конфига.
func TestNewAppIgnoresInvalidPersistedInterval(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	cfg.MetricsInterval = 5 * time.Second
	if err := os.MkdirAll(cfg.DataDir, dataDirMode); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	seed, err := store.Open(t.Context(), filepath.Join(cfg.DataDir, dbFileName))
	if err != nil {
		t.Fatalf("open seed store: %v", err)
	}
	if err := seed.SetSetting(t.Context(), "metrics_interval_sec", "7"); err != nil {
		t.Fatalf("set setting: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}

	application, err := newApp(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	closeApp(t, application)

	if got := application.sampler.CurrentInterval(); got != 5*time.Second {
		t.Errorf("sampler interval = %v, want the configured 5s", got)
	}
}

func TestLocalModeWarning(t *testing.T) {
	t.Parallel()

	want := "local mode: http without TLS, cookies are not Secure — use a domain + Caddy in production"
	if got := localModeWarning(); got != want {
		t.Errorf("localModeWarning() = %q, want %q", got, want)
	}
}

func TestNewWebAuthnDisabled(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	// http на loopback — тоже не https: passkey деградирует в 503, панель
	// продолжает работать.
	for _, publicURL := range []string{"", "ftp://bellhop.test", "https://", "http://127.0.0.1:8090"} {
		if web := newWebAuthn(publicURL, logger); web != nil {
			t.Errorf("newWebAuthn(%q) = %v, want nil", publicURL, web)
		}
	}
	if web := newWebAuthn("https://bellhop.test", logger); web == nil {
		t.Error("newWebAuthn(https://bellhop.test) = nil, want a wrapper")
	}
}

func TestNewAppMarksStaleRuns(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	if err := os.MkdirAll(cfg.DataDir, dataDirMode); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	seed, err := store.Open(t.Context(), filepath.Join(cfg.DataDir, dbFileName))
	if err != nil {
		t.Fatalf("open seed store: %v", err)
	}
	script, err := seed.CreateScript(t.Context(), &scripts.Script{
		Name: "stale", Kind: scripts.KindPath, Path: "/bin/true", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	runID, err := seed.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}

	application, err := newApp(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	t.Cleanup(func() {
		if err := application.close(); err != nil {
			t.Errorf("close app: %v", err)
		}
	})

	run, err := application.st.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if run.Status != scripts.StatusFailed || run.ExitCode != -1 || run.FinishedAt.IsZero() {
		t.Errorf("stale run = %+v, want failed with exit -1 and finish time", run)
	}
}

func TestPruneRunsRemovesLogFiles(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	logDir := t.TempDir()
	logger := slog.New(slog.DiscardHandler)

	scriptA, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "A", Kind: scripts.KindPath, Path: "/bin/true", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script A: %v", err)
	}
	scriptB, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "B", Kind: scripts.KindPath, Path: "/bin/true", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script B: %v", err)
	}

	paths := make([]string, 0, 6)
	for index := range 4 {
		paths = append(paths, writeRunLog(t, logDir, fmt.Sprintf("a-%d.log", index)))
		finishRun(t, st, scriptA.ID, paths[len(paths)-1])
	}
	for index := range 2 {
		paths = append(paths, writeRunLog(t, logDir, fmt.Sprintf("b-%d.log", index)))
		finishRun(t, st, scriptB.ID, paths[len(paths)-1])
	}

	// Пер-скриптовый лимит: у A остаются два свежих запуска, у B чистки нет.
	pruneRunsWith(t.Context(), st, logDir, 2, 100, logger)
	for index := range 2 {
		if _, err := os.Stat(paths[index]); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("pruned log %q still exists: %v", paths[index], err)
		}
	}
	for index := 2; index < len(paths); index++ {
		if _, err := os.Stat(paths[index]); err != nil {
			t.Errorf("kept log %q is missing: %v", paths[index], err)
		}
	}

	// Общий лимит: из четырёх записей остаются три самые свежие.
	pruneRunsWith(t.Context(), st, logDir, 2, 3, logger)
	if _, err := os.Stat(paths[2]); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("globally pruned log %q still exists: %v", paths[2], err)
	}
	runs, err := st.ListRuns(t.Context(), 0, 200)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 3 {
		t.Fatalf("runs left = %d, want 3", len(runs))
	}
	for _, run := range runs {
		if _, err := os.Stat(run.LogPath); err != nil {
			t.Errorf("log %q of a kept run is missing: %v", run.LogPath, err)
		}
	}
}

// writeRunLog создаёт файл лога и возвращает его путь.
func writeRunLog(t *testing.T, dir, name string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("log\n"), 0o600); err != nil {
		t.Fatalf("write log %q: %v", path, err)
	}

	return path
}

// finishRun создаёт завершённый запуск с логом path.
func finishRun(t *testing.T, st *store.Store, scriptID int64, path string) int64 {
	t.Helper()

	id, err := st.StartRun(t.Context(), scriptID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := st.FinishRun(t.Context(), id, &scripts.Run{
		Status: scripts.StatusSuccess, ExitCode: 0, LogPath: path,
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}

	return id
}

func TestStopWaitsForRunsAndClosesStore(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	application, err := newApp(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	ts := httptest.NewServer(application.server.Handler())
	t.Cleanup(ts.Close)

	token, err := application.auth.NewPairToken(t.Context())
	if err != nil {
		t.Fatalf("pair token: %v", err)
	}
	cookie := pairDevice(t, ts.URL, token)

	if err := os.MkdirAll(cfg.ScriptsDir, 0o755); err != nil {
		t.Fatalf("create scripts dir: %v", err)
	}
	scriptPath := filepath.Join(cfg.ScriptsDir, "drain.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	script, err := application.st.CreateScript(t.Context(), &scripts.Script{
		Name: "Drain", Kind: scripts.KindPath, Path: scriptPath, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}

	status, raw := apiCall(t, ts.URL, cookie, http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(script.ID, 10)+"/run", "")
	if status != http.StatusAccepted {
		t.Fatalf("run status = %d: %s", status, raw)
	}
	var started struct {
		RunID int64 `json:"runId"`
	}
	if err := json.Unmarshal(raw, &started); err != nil {
		t.Fatalf("decode run: %v", err)
	}

	runPath := "/api/runs/" + strconv.FormatInt(started.RunID, 10)
	deadline := time.Now().Add(2 * time.Second)
	for {
		status, raw = apiCall(t, ts.URL, cookie, http.MethodGet, runPath, "")
		if status != http.StatusOK {
			t.Fatalf("get run status = %d: %s", status, raw)
		}
		var run scripts.Run
		if err := json.Unmarshal(raw, &run); err != nil {
			t.Fatalf("decode run: %v", err)
		}
		if run.Status == scripts.StatusRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run finished before stop: %+v", run)
		}
		time.Sleep(time.Millisecond)
	}

	// Фоновые циклы в тесте не запускались: их канал уже закрыт.
	background := make(chan struct{})
	close(background)
	drainCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := application.stop(drainCtx, background, slog.Default()); err != nil {
		t.Fatalf("stop: %v", err)
	}

	if _, err := application.st.GetRun(t.Context(), started.RunID); err == nil {
		t.Fatal("store is still open after stop")
	}

	reopened, err := store.Open(t.Context(), filepath.Join(cfg.DataDir, dbFileName))
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("close reopened store: %v", err)
		}
	})
	run, err := reopened.GetRun(t.Context(), started.RunID)
	if err != nil {
		t.Fatalf("get run after reopen: %v", err)
	}
	if run.Status != scripts.StatusCanceled {
		t.Errorf("run status after stop = %q, want canceled (FinishRun must precede store close)", run.Status)
	}
}

// TestSweepOrphanRunLogs проверяет уборку файлов логов, на которые не
// ссылается ни одна запись runs.log_path.
func TestSweepOrphanRunLogs(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "sweep.db"))
	logDir := t.TempDir()
	logger := slog.New(slog.DiscardHandler)
	script, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "Sweep", Kind: scripts.KindPath, Path: "/bin/true", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	referenced := writeRunLog(t, logDir, "kept.log")
	finishRun(t, st, script.ID, referenced)
	orphan := writeRunLog(t, logDir, "orphan.log")
	foreign := writeRunLog(t, logDir, "notes.txt")

	removed, err := sweepOrphanRunLogs(t.Context(), st, logDir, logger)
	if err != nil {
		t.Fatalf("sweepOrphanRunLogs: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("orphan log %q still exists: %v", orphan, err)
	}
	if _, err := os.Stat(referenced); err != nil {
		t.Errorf("referenced log %q is missing: %v", referenced, err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("non-log file %q is missing: %v", foreign, err)
	}
}

// TestNewAppRejectsSecondInstance проверяет, что второй процесс на том же
// каталоге данных не стартует и не трогает историю первого.
func TestNewAppRejectsSecondInstance(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	first, err := newApp(t.Context(), cfg)
	if err != nil {
		t.Fatalf("first newApp: %v", err)
	}

	second, secondErr := newApp(t.Context(), cfg)
	if secondErr == nil {
		if closeErr := second.close(); closeErr != nil {
			t.Errorf("close second app: %v", closeErr)
		}
		t.Fatal("second newApp on the same data dir = nil, want errAnotherInstance")
	}
	if !errors.Is(secondErr, errAnotherInstance) {
		t.Errorf("second newApp error = %v, want errAnotherInstance", secondErr)
	}
	if !strings.Contains(secondErr.Error(), "another bellhop instance is running") {
		t.Errorf("second newApp error = %q, want the instance message", secondErr)
	}

	// Первый экземпляр продолжает работать, пока держит блокировку.
	rec := httptest.NewRecorder()
	first.server.Handler().ServeHTTP(rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/health", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Errorf("first instance health = %d, want 200", rec.Code)
	}

	if err := first.close(); err != nil {
		t.Fatalf("close first app: %v", err)
	}

	third, err := newApp(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newApp after release: %v", err)
	}
	t.Cleanup(func() {
		if err := third.close(); err != nil {
			t.Errorf("close third app: %v", err)
		}
	})
}

// TestStopDoesNotHangBackground зависший фон не вешает остановку:
// stop возвращается за shutdownTimeout и всё равно закрывает базу.
func TestStopDoesNotHangBackground(t *testing.T) {
	t.Parallel()

	application, err := newApp(t.Context(), testConfig(t))
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}

	// Фон никогда не завершается: зависший smartctl/ping не должен вешать
	// остановку. stop ждёт его не дольше shutdownTimeout, базу закрывает сам.
	background := make(chan struct{})
	drainCtx, cancel := context.WithTimeout(t.Context(), shutdownTimeout+30*time.Second)
	defer cancel()

	done := make(chan error, 1)
	started := time.Now()
	go func() { done <- application.stop(drainCtx, background, slog.New(slog.DiscardHandler)) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
	case <-time.After(shutdownTimeout + 30*time.Second):
		t.Fatal("stop не вернулся за shutdownTimeout: зависший фон вешает остановку")
	}
	if elapsed := time.Since(started); elapsed < shutdownTimeout-2*time.Second {
		t.Errorf("stop вернулся за %v, быстрее shutdownTimeout %v: фон не дождались", elapsed, shutdownTimeout)
	}

	if _, err := application.st.GetRun(t.Context(), 1); err == nil {
		t.Error("store is still open after stop")
	}
}
