package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/metrics"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// fakeExecutor — подменный исполнитель: печатает заданные строки и либо
// завершается сразу, либо ждёт gate (nil — сразу), либо Kill.
type fakeExecutor struct {
	output     []string
	gate       <-chan struct{}
	panics     bool
	ignoreKill bool
}

// Start запускает поддельный процесс.
//
//nolint:gocritic // подпись повторяет интерфейс Executor, Script передаётся по значению.
func (fake *fakeExecutor) Start(_ context.Context, _ scripts.Script) (scripts.Proc, error) {
	if fake.panics {
		if fake.gate != nil {
			<-fake.gate
		}
		panic("fake executor panic")
	}

	finished := make(chan struct{})
	var once sync.Once
	kill := func() { once.Do(func() { close(finished) }) }
	if fake.ignoreKill {
		kill = func() {}
	}

	proc := scripts.Proc{
		Reader:   fake.reader(),
		Kill:     kill,
		ExitCode: func() int { return 0 },
	}
	if fake.gate == nil {
		kill()
		proc.Wait = func() error { return nil }

		return proc, nil
	}
	proc.Wait = func() error {
		select {
		case <-fake.gate:
		case <-finished:
		}

		return nil
	}

	return proc, nil
}

// reader отдаёт заданный вывод процесса.
func (fake *fakeExecutor) reader() io.ReadCloser {
	if len(fake.output) == 0 {
		return io.NopCloser(strings.NewReader(""))
	}

	return io.NopCloser(strings.NewReader(strings.Join(fake.output, "\n") + "\n"))
}

// withScriptDeps достраивает Deps обязательными зависимостями скриптов.
//
//nolint:gocritic // Deps передаётся значением по контракту API.
func withScriptDeps(t *testing.T, deps Deps) Deps {
	t.Helper()

	deps.Store = storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	deps.Registry = scripts.NewRegistry(t.TempDir())
	deps.Runner = scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()})

	return deps
}

// newScriptServer собирает сервер с временной базой и подменным исполнителем.
func newScriptServer(t *testing.T, exec scripts.Executor) (*Server, *store.Store, *Broker) {
	t.Helper()

	return newScriptServerWith(t, exec, scripts.Config{})
}

// newScriptServerWith собирает сервер с заданной конфигурацией раннера.
func newScriptServerWith(t *testing.T, exec scripts.Executor, cfg scripts.Config) (*Server, *store.Store, *Broker) {
	t.Helper()

	srv, st, broker, _ := newScriptServerWithDir(t, exec, cfg)

	return srv, st, broker
}

// newScriptServerWithDir делает то же, но возвращает папку скриптов: тестам
// создания path-скрипта нужен путь к разрешённому файлу.
func newScriptServerWithDir(t *testing.T, exec scripts.Executor, cfg scripts.Config) (*Server, *store.Store, *Broker, string) {
	t.Helper()

	cfg.LogDir = t.TempDir()
	scriptsDir := t.TempDir()
	st := storetest.Open(t, filepath.Join(t.TempDir(), "bellhop.db"))
	broker := NewBroker()
	srv := New(Deps{
		Version:  "test-1",
		Broker:   broker,
		Metrics:  metrics.NewSampler(),
		Rollups:  &fakeHistory{},
		Auth:     stubAuth{},
		Passkeys: &stubPasskeys{},
		Store:    st,
		Registry: scripts.NewRegistry(scriptsDir),
		Runner:   scripts.NewRunner(exec, cfg),
	})

	return srv, st, broker, scriptsDir
}

// writeScriptFile создаёт исполняемый файл в папке скриптов теста.
func writeScriptFile(t *testing.T, dir, name string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\ntrue\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod script: %v", err)
	}

	return path
}

// seedScript сохраняет включённый файловый скрипт с реальным исполняемым
// файлом в папке реестра и возвращает запись: запуск проходит повторную
// проверку Validate.
func seedScript(t *testing.T, srv *Server, st *store.Store, name string) scripts.Script {
	t.Helper()

	created, err := st.CreateScript(t.Context(), &scripts.Script{
		Name:    name,
		Kind:    scripts.KindPath,
		Path:    writeScriptFile(t, srv.deps.Registry.Dir(), name+".sh"),
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}

	return created
}

// doScriptRequest выполняет запрос с cookie сессии: stubAuth принимает любую.
func doScriptRequest(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("X-Requested-With", "bellhop")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

// decodeScriptBody разбирает JSON-ответ в T.
func decodeScriptBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()

	var value T
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}

	return value
}

// waitRunTerminal ждёт, пока запуск получит терминальный статус.
func waitRunTerminal(t *testing.T, st *store.Store, id int64) scripts.Run {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		run, err := st.GetRun(t.Context(), id)
		if err != nil {
			t.Fatalf("get run %d: %v", id, err)
		}
		if run.Status != scripts.StatusRunning {
			return run
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("run %d is still running", id)

	return scripts.Run{}
}

// waitRunFree ждёт, пока сервер снимет регистрацию запуска скрипта.
func waitRunFree(t *testing.T, srv *Server, scriptID int64) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.runs.mu.Lock()
		_, busy := srv.runs.active[scriptID]
		srv.runs.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("script %d is still registered as running", scriptID)
}

// runScript запускает скрипт через API и возвращает ID запуска.
func runScript(t *testing.T, srv *Server, scriptID int64) int64 {
	t.Helper()

	path := "/api/scripts/" + strconv.FormatInt(scriptID, 10) + "/run"
	rec := doScriptRequest(t, srv.Handler(), http.MethodPost, path, "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run status = %d, want 202: %s", rec.Code, rec.Body)
	}

	return decodeScriptBody[runStartedBody](t, rec).RunID
}

func TestScriptCRUD(t *testing.T) {
	t.Parallel()

	srv, _, _, scriptsDir := newScriptServerWithDir(t, &fakeExecutor{}, scripts.Config{})
	handler := srv.Handler()
	file := writeScriptFile(t, scriptsDir, "backup.sh")
	payload, err := json.Marshal(map[string]any{
		"name": "Backup", "kind": "path", "path": file, "enabled": true,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	created := doScriptRequest(t, handler, http.MethodPost, "/api/scripts", string(payload))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body)
	}
	script := decodeScriptBody[scripts.Script](t, created)
	if script.ID == 0 {
		t.Fatal("created script has no id")
	}
	if script.TimeoutSec != 300 {
		t.Errorf("timeout = %d, want default 300", script.TimeoutSec)
	}
	if script.Kind != scripts.KindPath || script.Path != file {
		t.Errorf("created = %+v, want path script %q", script, file)
	}
	path := "/api/scripts/" + strconv.FormatInt(script.ID, 10)

	listed := doScriptRequest(t, handler, http.MethodGet, "/api/scripts", "")
	if listed.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", listed.Code)
	}
	items := decodeScriptBody[[]scripts.Script](t, listed)
	if len(items) != 1 || items[0].ID != script.ID {
		t.Fatalf("list = %+v, want the created script", items)
	}

	patched := doScriptRequest(t, handler, http.MethodPatch, path, `{"name":"Renamed","timeoutSec":60}`)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200: %s", patched.Code, patched.Body)
	}
	updated := decodeScriptBody[scripts.Script](t, patched)
	if updated.Name != "Renamed" || updated.TimeoutSec != 60 {
		t.Errorf("patched = %+v, want Renamed/60", updated)
	}
	if updated.Path != file || updated.Kind != scripts.KindPath {
		t.Errorf("patch changed unset fields: %+v", updated)
	}

	invalid := doScriptRequest(t, handler, http.MethodPatch, path, `{"kind":"bogus"}`)
	if invalid.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid patch status = %d, want 422: %s", invalid.Code, invalid.Body)
	}
	if got := decodeScriptBody[errorBody](t, invalid).Code; got != "invalid_script" {
		t.Errorf("invalid patch code = %q, want invalid_script", got)
	}

	missing := doScriptRequest(t, handler, http.MethodPatch, "/api/scripts/999", `{"name":"X"}`)
	if missing.Code != http.StatusNotFound {
		t.Errorf("patch unknown status = %d, want 404", missing.Code)
	}

	deleted := doScriptRequest(t, handler, http.MethodDelete, path, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", deleted.Code)
	}
	if again := doScriptRequest(t, handler, http.MethodDelete, path, ""); again.Code != http.StatusNotFound {
		t.Errorf("second delete status = %d, want 404", again.Code)
	}
	empty := doScriptRequest(t, handler, http.MethodGet, "/api/scripts", "")
	if items := decodeScriptBody[[]scripts.Script](t, empty); len(items) != 0 {
		t.Errorf("list after delete = %+v, want empty", items)
	}
}

func TestScriptFilesList(t *testing.T) {
	t.Parallel()

	srv, _, _, scriptsDir := newScriptServerWithDir(t, &fakeExecutor{}, scripts.Config{})
	writeScriptFile(t, scriptsDir, "b.sh")
	writeScriptFile(t, scriptsDir, "a.sh")

	rec := doScriptRequest(t, srv.Handler(), http.MethodGet, "/api/scripts/files", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("files status = %d, want 200: %s", rec.Code, rec.Body)
	}
	list := decodeScriptBody[scripts.FileList](t, rec)
	if list.Dir != scriptsDir {
		t.Errorf("dir = %q, want %q", list.Dir, scriptsDir)
	}
	if len(list.Files) != 2 || list.Files[0].Name != "a.sh" || list.Files[1].Name != "b.sh" {
		t.Errorf("files = %+v, want a.sh and b.sh", list.Files)
	}
}

func TestScriptCreateValidates(t *testing.T) {
	t.Parallel()

	srv, _, _ := newScriptServer(t, &fakeExecutor{})
	handler := srv.Handler()

	escape := doScriptRequest(t, handler, http.MethodPost, "/api/scripts",
		`{"name":"Escape","kind":"path","path":"/etc/passwd","enabled":true}`)
	if escape.Code != http.StatusUnprocessableEntity {
		t.Fatalf("outside roots status = %d, want 422: %s", escape.Code, escape.Body)
	}
	if got := decodeScriptBody[errorBody](t, escape).Code; got != "invalid_script" {
		t.Errorf("code = %q, want invalid_script", got)
	}

	badJSON := doScriptRequest(t, handler, http.MethodPost, "/api/scripts", "{")
	if badJSON.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", badJSON.Code)
	}

	unknownRun := doScriptRequest(t, handler, http.MethodPost, "/api/scripts/999/run", "")
	if unknownRun.Code != http.StatusNotFound {
		t.Errorf("run unknown script status = %d, want 404", unknownRun.Code)
	}
}

// TestScriptRunRevalidatesFile проверяет TOCTOU-защиту запуска: файл,
// ставший неисполняемым после сохранения, и симлинк с подменённой целью
// дают 422 invalid_script без старта процесса и активной записи.
func TestScriptRunRevalidatesFile(t *testing.T) {
	t.Parallel()

	t.Run("revoked exec bit", func(t *testing.T) {
		t.Parallel()

		srv, st, _, scriptsDir := newScriptServerWithDir(t, &fakeExecutor{}, scripts.Config{})
		script := createScriptRecord(t, st, scriptsDir, "Toctou", false)
		if err := os.Chmod(script.Path, 0o644); err != nil {
			t.Fatalf("chmod: %v", err)
		}

		assertRunInvalid(t, srv, script.ID)
	})

	t.Run("swapped symlink target", func(t *testing.T) {
		t.Parallel()

		srv, st, _, scriptsDir := newScriptServerWithDir(t, &fakeExecutor{}, scripts.Config{})
		outside := writeScriptFile(t, t.TempDir(), "target.sh")
		link := filepath.Join(scriptsDir, "linked.sh")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		created, err := st.CreateScript(t.Context(), &scripts.Script{
			Name: "Linked", Kind: scripts.KindPath, Path: link, Enabled: true,
		})
		if err != nil {
			t.Fatalf("create script: %v", err)
		}
		// Подмена цели: тот же путь линка теперь ведёт на неисполняемый файл.
		if err := os.Remove(outside); err != nil {
			t.Fatalf("remove target: %v", err)
		}
		if err := os.WriteFile(outside, []byte("true\n"), 0o644); err != nil {
			t.Fatalf("write plain target: %v", err)
		}

		assertRunInvalid(t, srv, created.ID)
	})
}

// assertRunInvalid проверяет, что запуск даёт 422 invalid_script без
// активного запуска.
func assertRunInvalid(t *testing.T, srv *Server, scriptID int64) {
	t.Helper()

	rec := doScriptRequest(t, srv.Handler(), http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(scriptID, 10)+"/run", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("run status = %d, want 422: %s", rec.Code, rec.Body)
	}
	if got := decodeScriptBody[errorBody](t, rec).Code; got != "invalid_script" {
		t.Fatalf("code = %q, want invalid_script", got)
	}
	if _, raw := activeRunsBody(t, srv); raw != "[]" {
		t.Errorf("active runs = %s, want empty after rejected start", raw)
	}
}

func TestScriptRunPublishesDone(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	srv, st, broker := newScriptServer(t, &fakeExecutor{output: []string{"hello"}, gate: gate})
	script := seedScript(t, srv, st, "Run")

	runID := runScript(t, srv, script.ID)
	events, unsubscribe := broker.SubscribeTopic(runTopic(runID))
	t.Cleanup(unsubscribe)

	close(gate)
	var done Event
	for {
		event := receive(t, events)
		if event.Name == eventDone {
			done = event
			break
		}
		if event.Name != eventLine {
			t.Fatalf("unexpected event %+v", event)
		}
	}
	if done.ID == "" {
		t.Error("done event has no id")
	}
	payload, ok := done.Data.(doneBody)
	if !ok {
		t.Fatalf("done data = %T, want doneBody", done.Data)
	}
	if payload.Status != scripts.StatusSuccess || payload.ExitCode != 0 {
		t.Errorf("done = %+v, want success/0", payload)
	}
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusSuccess {
		t.Errorf("stored status = %q, want success", run.Status)
	}
}

func TestScriptRunAlreadyRunningAndCancel(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	srv, st, _ := newScriptServer(t, &fakeExecutor{gate: gate})
	script := seedScript(t, srv, st, "Long")
	handler := srv.Handler()

	runID := runScript(t, srv, script.ID)

	conflict := doScriptRequest(t, handler, http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(script.ID, 10)+"/run", "")
	if conflict.Code != http.StatusConflict {
		t.Fatalf("second run status = %d, want 409: %s", conflict.Code, conflict.Body)
	}
	body := decodeScriptBody[runConflictBody](t, conflict)
	if body.Code != "already_running" || body.RunID != runID {
		t.Errorf("conflict = %+v, want already_running for run %d", body, runID)
	}

	runPath := "/api/runs/" + strconv.FormatInt(runID, 10)
	canceled := doScriptRequest(t, handler, http.MethodPost, runPath+"/cancel", "")
	if canceled.Code != http.StatusNoContent {
		t.Fatalf("cancel status = %d, want 204: %s", canceled.Code, canceled.Body)
	}
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusCanceled {
		t.Errorf("status after cancel = %q, want canceled", run.Status)
	}

	again := doScriptRequest(t, handler, http.MethodPost, runPath+"/cancel", "")
	if again.Code != http.StatusConflict {
		t.Fatalf("second cancel status = %d, want 409", again.Code)
	}
	if got := decodeScriptBody[runConflictBody](t, again).Code; got != "not_running" {
		t.Errorf("second cancel code = %q, want not_running", got)
	}
}

func TestScriptRunTooManyRuns(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	srv, st, _ := newScriptServerWith(t, &fakeExecutor{gate: gate}, scripts.Config{MaxConcurrent: 1})
	first := seedScript(t, srv, st, "First")
	second := seedScript(t, srv, st, "Second")
	handler := srv.Handler()

	runID := runScript(t, srv, first.ID)
	rec := doScriptRequest(t, handler, http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(second.ID, 10)+"/run", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("run above the limit status = %d, want 409: %s", rec.Code, rec.Body)
	}
	if body := decodeScriptBody[runConflictBody](t, rec); body.Code != "too_many_runs" {
		t.Errorf("conflict = %+v, want too_many_runs", body)
	}

	// Отменяем первый запуск, чтобы горутина гарантированно завершилась до
	// закрытия базы в конце теста.
	cancel := doScriptRequest(t, handler, http.MethodPost,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/cancel", "")
	if cancel.Code != http.StatusNoContent {
		t.Fatalf("cancel status = %d, want 204", cancel.Code)
	}
}

func TestRunsListFiltersAndClampsLimit(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "List")
	other := seedScript(t, srv, st, "Other")

	first := runScript(t, srv, script.ID)
	waitRunTerminal(t, st, first)
	waitRunFree(t, srv, script.ID)
	second := runScript(t, srv, script.ID)
	waitRunTerminal(t, st, second)
	waitRunFree(t, srv, script.ID)
	otherRun := runScript(t, srv, other.ID)
	waitRunTerminal(t, st, otherRun)

	handler := srv.Handler()
	filtered := doScriptRequest(t, handler, http.MethodGet,
		"/api/runs?script_id="+strconv.FormatInt(script.ID, 10)+"&limit=0", "")
	if filtered.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", filtered.Code)
	}
	items := decodeScriptBody[[]scripts.Run](t, filtered)
	if len(items) != 1 {
		t.Fatalf("limit=0 runs = %d, want 1 (clamped)", len(items))
	}
	if items[0].ID != second {
		t.Errorf("run id = %d, want the newest %d", items[0].ID, second)
	}

	all := doScriptRequest(t, handler, http.MethodGet, "/api/runs?limit=999", "")
	if items := decodeScriptBody[[]scripts.Run](t, all); len(items) != 3 {
		t.Errorf("all runs = %d, want 3", len(items))
	}

	badLimit := doScriptRequest(t, handler, http.MethodGet, "/api/runs?limit=abc", "")
	if badLimit.Code != http.StatusBadRequest {
		t.Errorf("bad limit status = %d, want 400", badLimit.Code)
	}

	single := doScriptRequest(t, handler, http.MethodGet, "/api/runs/"+strconv.FormatInt(first, 10), "")
	if single.Code != http.StatusOK {
		t.Fatalf("get run status = %d, want 200", single.Code)
	}
	if run := decodeScriptBody[scripts.Run](t, single); run.ID != first {
		t.Errorf("get run id = %d, want %d", run.ID, first)
	}
	unknown := doScriptRequest(t, handler, http.MethodGet, "/api/runs/99999", "")
	if unknown.Code != http.StatusNotFound {
		t.Errorf("unknown run status = %d, want 404", unknown.Code)
	}
}

func TestRunLogDownload(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{output: []string{"alpha", "beta"}})
	script := seedScript(t, srv, st, "Log")
	runID := runScript(t, srv, script.ID)
	waitRunTerminal(t, st, runID)

	rec := doScriptRequest(t, srv.Handler(), http.MethodGet,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/log", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("log status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if kind := rec.Header().Get("Content-Type"); !strings.HasPrefix(kind, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", kind)
	}
	if body := rec.Body.String(); body != "alpha\nbeta\n" {
		t.Errorf("log body = %q, want alpha/beta", body)
	}

	partial := doScriptRequest(t, srv.Handler(), http.MethodGet,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/log?tail=1", "")
	if partial.Code != http.StatusOK || partial.Body.String() != "beta\n" {
		t.Errorf("tail log = %d %q, want 200 and beta", partial.Code, partial.Body.String())
	}
	badTail := doScriptRequest(t, srv.Handler(), http.MethodGet,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/log?tail=x", "")
	if badTail.Code != http.StatusBadRequest {
		t.Errorf("bad tail status = %d, want 400", badTail.Code)
	}

	missing := doScriptRequest(t, srv.Handler(), http.MethodGet, "/api/runs/99999/log", "")
	if missing.Code != http.StatusNotFound {
		t.Errorf("unknown run log status = %d, want 404", missing.Code)
	}

	noLog, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := st.FinishRun(t.Context(), noLog, &scripts.Run{Status: scripts.StatusSuccess}); err != nil {
		t.Fatalf("finish run: %v", err)
	}
	rec = doScriptRequest(t, srv.Handler(), http.MethodGet,
		"/api/runs/"+strconv.FormatInt(noLog, 10)+"/log", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing log status = %d, want 404", rec.Code)
	}
	if code := decodeScriptBody[errorBody](t, rec).Code; code != "no_log" {
		t.Errorf("missing log code = %q, want no_log", code)
	}
}

// TestRunLogRespectsLogMax проверяет, что обе ветки ручки лога (tail и
// полный файл) ограничены текущим RunLogMax с маркером обрезки.
func TestRunLogRespectsLogMax(t *testing.T) {
	t.Parallel()

	const logMax = 1024
	srv, st, _ := newScriptServerWith(t, &fakeExecutor{}, scripts.Config{LogMax: logMax})
	script := seedScript(t, srv, st, "BigLog")
	handler := srv.Handler()

	const marker = "--- log truncated ---\n"
	runID, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	path := filepath.Join(srv.deps.Runner.LogDir(), "big.log")
	lines := make([]string, 0, 500)
	for index := range 500 {
		lines = append(lines, "line "+strconv.Itoa(index)+" "+strings.Repeat("y", 50))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if err := st.FinishRun(t.Context(), runID, &scripts.Run{
		Status: scripts.StatusSuccess, LogPath: path,
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}

	full := doScriptRequest(t, handler, http.MethodGet,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/log", "")
	if full.Code != http.StatusOK {
		t.Fatalf("full log status = %d, want 200: %s", full.Code, full.Body)
	}
	if got := full.Body.Len(); got != logMax+len(marker) {
		t.Errorf("full log size = %d, want %d (cap + marker)", got, logMax+len(marker))
	}
	if !strings.HasSuffix(full.Body.String(), marker) {
		t.Errorf("full log has no trailing %q marker", marker)
	}

	tailed := doScriptRequest(t, handler, http.MethodGet,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/log?tail=5000", "")
	if tailed.Code != http.StatusOK {
		t.Fatalf("tail log status = %d, want 200: %s", tailed.Code, tailed.Body)
	}
	if got := tailed.Body.Len(); got > logMax+len(marker)+128 {
		t.Errorf("tail log size = %d, want <= %d (cap + marker + slack)", got, logMax+len(marker)+128)
	}
	if !strings.Contains(tailed.Body.String(), marker) {
		t.Errorf("tail log has no %q marker", marker)
	}
}

// TestRunLogRejectsSymlink проверяет, что подмена файла лога симлинком на
// чужой файл не отдаёт чужое содержимое: обе ветки ручки отвечают ошибкой.
func TestRunLogRejectsSymlink(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "LinkLog")
	handler := srv.Handler()

	runID, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	path := filepath.Join(srv.deps.Runner.LogDir(), "run.log")
	if err := os.WriteFile(path, []byte("real log\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if err := st.FinishRun(t.Context(), runID, &scripts.Run{
		Status: scripts.StatusSuccess, LogPath: path,
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP-SECRET\n"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove log: %v", err)
	}
	if err := os.Symlink(secretPath, path); err != nil {
		t.Fatalf("symlink log: %v", err)
	}

	logPath := "/api/runs/" + strconv.FormatInt(runID, 10) + "/log"
	for _, query := range []string{"", "?tail=5"} {
		rec := doScriptRequest(t, handler, http.MethodGet, logPath+query, "")
		if rec.Code == http.StatusOK {
			t.Errorf("GET %s status = 200, want an error", logPath+query)
		}
		if strings.Contains(rec.Body.String(), "TOP-SECRET") {
			t.Errorf("GET %s leaked symlink target contents", logPath+query)
		}
	}
}

func TestRunStreamReplaysFinishedLog(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{output: []string{"first", "second", "third"}})
	script := seedScript(t, srv, st, "Replay")
	runID := runScript(t, srv, script.ID)
	waitRunTerminal(t, st, runID)

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		ts.URL+"/api/stream/runs/"+strconv.FormatInt(runID, 10), http.NoBody)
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
	if prelude := readBlock(t, scanner); len(prelude) != 2 {
		t.Fatalf("prelude = %q, want retry/connected", prelude)
	}
	for _, want := range []string{"first", "second", "third"} {
		block := readBlock(t, scanner)
		if len(block) != 3 || block[0] != "event: line" || block[2] != `data: {"line":"`+want+`"}` {
			t.Fatalf("line frame = %q, want %q", block, want)
		}
	}
	done := readBlock(t, scanner)
	if len(done) != 3 || done[0] != "event: done" {
		t.Fatalf("done frame = %q", done)
	}
	var payload doneBody
	if err := json.Unmarshal([]byte(strings.TrimPrefix(done[2], "data: ")), &payload); err != nil {
		t.Fatalf("decode done: %v", err)
	}
	if payload.Status != scripts.StatusSuccess || payload.ExitCode != 0 {
		t.Errorf("done = %+v, want success/0", payload)
	}
}

func TestScriptRoutesRequireSession(t *testing.T) {
	t.Parallel()

	srv, _, _ := newScriptServer(t, &fakeExecutor{})
	handler := srv.Handler()
	requests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/scripts"},
		{http.MethodPost, "/api/scripts"},
		{http.MethodPatch, "/api/scripts/1"},
		{http.MethodDelete, "/api/scripts/1"},
		{http.MethodPost, "/api/scripts/1/run"},
		{http.MethodGet, "/api/runs"},
		{http.MethodGet, "/api/runs/1"},
		{http.MethodPost, "/api/runs/1/cancel"},
		{http.MethodGet, "/api/runs/1/log"},
		{http.MethodGet, "/api/stream/runs/1"},
	}
	for _, request := range requests {
		t.Run(request.method+" "+request.path, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), request.method, request.path, http.NoBody)
			req.Header.Set("X-Requested-With", "bellhop")
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
		})
	}
}

// TestScriptRunTruncatesLongUserAgent проверяет, что сырой User-Agent не
// пишется в базу целиком: колонка device ограничена 64 рунами, как имя
// устройства в пейринге.
func TestScriptRunTruncatesLongUserAgent(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "LongUA")

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(script.ID, 10)+"/run", nil)
	req.Header.Set("X-Requested-With", "bellhop")
	req.Header.Set("User-Agent", strings.Repeat("ы", 5000))
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run status = %d, want 202: %s", rec.Code, rec.Body)
	}
	runID := decodeScriptBody[runStartedBody](t, rec).RunID
	waitRunTerminal(t, st, runID)

	run, err := st.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if got := len([]rune(run.Device)); got > 64 {
		t.Errorf("device runes = %d, want <= 64", got)
	}
}

func TestScriptRunDisabled(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	created, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "Off", Kind: scripts.KindPath, Path: writeScriptFile(t, srv.deps.Registry.Dir(), "off.sh"), Enabled: false,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}

	rec := doScriptRequest(t, srv.Handler(), http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(created.ID, 10)+"/run", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("disabled run status = %d, want 409: %s", rec.Code, rec.Body)
	}
	if body := decodeScriptBody[runConflictBody](t, rec); body.Code != "script_disabled" {
		t.Errorf("conflict = %+v, want script_disabled", body)
	}
}

func TestScriptCreateRejectsBadBody(t *testing.T) {
	t.Parallel()

	srv, _, _ := newScriptServer(t, &fakeExecutor{})
	handler := srv.Handler()

	t.Run("too large", func(t *testing.T) {
		t.Parallel()

		body := `{"name":"` + strings.Repeat("x", maxScriptBody+1) + `"}`
		rec := doScriptRequest(t, handler, http.MethodPost, "/api/scripts", body)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized body status = %d, want 413: %s", rec.Code, rec.Body)
		}
		if code := decodeScriptBody[errorBody](t, rec).Code; code != "body_too_large" {
			t.Errorf("code = %q, want body_too_large", code)
		}
	})

	t.Run("trailing data", func(t *testing.T) {
		t.Parallel()

		body := `{"name":"A","kind":"path","path":"/bin/true","enabled":true}{"extra":1}`
		rec := doScriptRequest(t, handler, http.MethodPost, "/api/scripts", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("trailing data status = %d, want 400: %s", rec.Code, rec.Body)
		}
		if code := decodeScriptBody[errorBody](t, rec).Code; code != "bad_json" {
			t.Errorf("code = %q, want bad_json", code)
		}
	})

	t.Run("ignores removed inline field", func(t *testing.T) {
		t.Parallel()

		srv, _, _, scriptsDir := newScriptServerWithDir(t, &fakeExecutor{}, scripts.Config{})
		file := writeScriptFile(t, scriptsDir, "legacy.sh")
		body := `{"name":"Legacy","kind":"path","path":` + strconv.Quote(file) +
			`,"inline":"evil","enabled":true}`
		rec := doScriptRequest(t, srv.Handler(), http.MethodPost, "/api/scripts", body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("legacy body status = %d, want 201: %s", rec.Code, rec.Body)
		}
		script := decodeScriptBody[scripts.Script](t, rec)
		if script.Kind != scripts.KindPath || script.Path != file {
			t.Errorf("created = %+v, want path script %q", script, file)
		}
		// Удалённое поле не пережило round-trip: JSON-ключа inline в ответе нет
		// (путь temp-дира содержит имя субтеста, поэтому ищем ключ с кавычками).
		if strings.Contains(rec.Body.String(), `"inline"`) {
			t.Errorf("response leaks removed inline field: %s", rec.Body)
		}
	})
}

func TestRunCancelNotActive(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "Stale")
	runID, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}

	rec := doScriptRequest(t, srv.Handler(), http.MethodPost,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/cancel", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel status = %d, want 409: %s", rec.Code, rec.Body)
	}
	if code := decodeScriptBody[runConflictBody](t, rec).Code; code != "not_active" {
		t.Errorf("code = %q, want not_active", code)
	}
}

func TestScriptDeleteWhileRunning(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	srv, st, _ := newScriptServerWith(t, &fakeExecutor{gate: gate}, scripts.Config{})
	script := seedScript(t, srv, st, "Busy")
	handler := srv.Handler()
	runID := runScript(t, srv, script.ID)
	scriptPath := "/api/scripts/" + strconv.FormatInt(script.ID, 10)

	conflict := doScriptRequest(t, handler, http.MethodDelete, scriptPath, "")
	if conflict.Code != http.StatusConflict {
		t.Fatalf("delete while running status = %d, want 409: %s", conflict.Code, conflict.Body)
	}
	if body := decodeScriptBody[runConflictBody](t, conflict); body.Code != "script_running" || body.RunID != runID {
		t.Errorf("conflict = %+v, want script_running for run %d", body, runID)
	}

	canceled := doScriptRequest(t, handler, http.MethodPost,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/cancel", "")
	if canceled.Code != http.StatusNoContent {
		t.Fatalf("cancel status = %d, want 204", canceled.Code)
	}
	run, err := st.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if run.LogPath == "" {
		t.Fatal("finished run has no log path")
	}

	deleted := doScriptRequest(t, handler, http.MethodDelete, scriptPath, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204: %s", deleted.Code, deleted.Body)
	}
	if _, err := os.Stat(run.LogPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("run log %q still exists after script delete: %v", run.LogPath, err)
	}
}

func TestRunLogRejectsOutsidePath(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "Outside")
	runID, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := st.FinishRun(t.Context(), runID, &scripts.Run{
		Status: scripts.StatusSuccess, ExitCode: 0, LogPath: "/etc/passwd",
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}

	rec := doScriptRequest(t, srv.Handler(), http.MethodGet,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/log", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("outside log status = %d, want 404: %s", rec.Code, rec.Body)
	}
	if code := decodeScriptBody[errorBody](t, rec).Code; code != "no_log" {
		t.Errorf("code = %q, want no_log", code)
	}

	runJSON := doScriptRequest(t, srv.Handler(), http.MethodGet,
		"/api/runs/"+strconv.FormatInt(runID, 10), "")
	if runJSON.Code != http.StatusOK {
		t.Fatalf("get run status = %d, want 200", runJSON.Code)
	}
	if strings.Contains(runJSON.Body.String(), "logPath") {
		t.Errorf("run JSON leaks log path: %s", runJSON.Body)
	}
}

func TestRunStreamUntrackedRunningSendsFailed(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "Lost")
	runID, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		ts.URL+"/api/stream/runs/"+strconv.FormatInt(runID, 10), http.NoBody)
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
	if prelude := readBlock(t, scanner); len(prelude) != 2 {
		t.Fatalf("prelude = %q, want retry/connected", prelude)
	}
	done := readBlock(t, scanner)
	if len(done) < 2 || done[0] != "event: done" {
		t.Fatalf("frame = %q, want done", done)
	}
	var payload doneBody
	if err := json.Unmarshal([]byte(strings.TrimPrefix(done[len(done)-1], "data: ")), &payload); err != nil {
		t.Fatalf("decode done: %v", err)
	}
	if payload.Status != scripts.StatusFailed {
		t.Errorf("done = %+v, want failed for an untracked running row", payload)
	}
	if scanner.Scan() {
		t.Error("stream continued after the synthesized done")
	}
}

func TestStreamRunSynthesizesDoneFromStore(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "Synthetic")
	runID, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	finished := make(chan struct{})
	out := srv.streamRun(t.Context(), make(chan Event), finished, runID)

	// Фиксируем итог и закрываем канал так же, как это делает executeRun.
	if err := st.FinishRun(t.Context(), runID, &scripts.Run{
		Status: scripts.StatusSuccess, ExitCode: 0,
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}
	close(finished)

	event := receive(t, out)
	if event.Name != eventDone {
		t.Fatalf("event = %+v, want done", event)
	}
	payload, ok := event.Data.(doneBody)
	if !ok {
		t.Fatalf("done data = %T, want doneBody", event.Data)
	}
	if payload.Status != scripts.StatusSuccess || payload.ExitCode != 0 {
		t.Errorf("done = %+v, want success/0", payload)
	}
	if _, ok := <-out; ok {
		t.Error("stream stayed open after the synthesized done")
	}
}

func TestScriptRunPanics(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	srv, st, broker := newScriptServerWith(t, &fakeExecutor{gate: gate, panics: true}, scripts.Config{})
	script := seedScript(t, srv, st, "Panic")
	runID := runScript(t, srv, script.ID)
	events, unsubscribe := broker.SubscribeTopic(runTopic(runID))
	t.Cleanup(unsubscribe)

	close(gate)
	event := receive(t, events)
	if event.Name != eventDone {
		t.Fatalf("event = %+v, want done", event)
	}
	payload, ok := event.Data.(doneBody)
	if !ok {
		t.Fatalf("done data = %T, want doneBody", event.Data)
	}
	if payload.Status != scripts.StatusFailed || payload.ExitCode != -1 {
		t.Errorf("done = %+v, want failed/-1", payload)
	}
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusFailed || run.ExitCode != -1 {
		t.Errorf("stored run = %+v, want failed/-1", run)
	}
	waitRunFree(t, srv, script.ID)

	health := doScriptRequest(t, srv.Handler(), http.MethodGet, "/api/health", "")
	if health.Code != http.StatusOK {
		t.Errorf("health after panic = %d, want 200", health.Code)
	}
}

func TestRunCancelPending(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()

	srv, st, _ := newScriptServerWith(t, &fakeExecutor{gate: gate, ignoreKill: true}, scripts.Config{})
	srv.cancelWait = 20 * time.Millisecond
	script := seedScript(t, srv, st, "Stubborn")
	runID := runScript(t, srv, script.ID)

	rec := doScriptRequest(t, srv.Handler(), http.MethodPost,
		"/api/runs/"+strconv.FormatInt(runID, 10)+"/cancel", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel status = %d, want 409: %s", rec.Code, rec.Body)
	}
	if code := decodeScriptBody[runConflictBody](t, rec).Code; code != "cancel_pending" {
		t.Errorf("code = %q, want cancel_pending", code)
	}

	// Отпускаем процесс: отмена уже доставлена, итог обязан записаться.
	release()
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusCanceled {
		t.Errorf("status = %q, want canceled", run.Status)
	}
}

func TestRunFinishAfterScriptDeleted(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	srv, st, broker := newScriptServerWith(t, &fakeExecutor{gate: gate}, scripts.Config{})
	script := seedScript(t, srv, st, "Vanishing")
	runID := runScript(t, srv, script.ID)
	events, unsubscribe := broker.SubscribeTopic(runTopic(runID))
	t.Cleanup(unsubscribe)

	// Удаление в обход HTTP: маршрут такое запрещает, но каскад базы может
	// убрать запись запуска, пока процесс ещё идёт.
	if err := st.DeleteScript(t.Context(), script.ID); err != nil {
		t.Fatalf("delete script: %v", err)
	}
	close(gate)

	if event := receive(t, events); event.Name != eventDone {
		t.Fatalf("event = %+v, want done", event)
	}
	waitRunFree(t, srv, script.ID)

	if _, err := st.GetRun(t.Context(), runID); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("GetRun() error = %v, want errs.ErrNotFound", err)
	}
	health := doScriptRequest(t, srv.Handler(), http.MethodGet, "/api/health", "")
	if health.Code != http.StatusOK {
		t.Errorf("health after script delete = %d, want 200", health.Code)
	}
}

func TestWaitRunsWaitsForRuns(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	srv, st, _ := newScriptServerWith(t, &fakeExecutor{gate: gate}, scripts.Config{})
	script := seedScript(t, srv, st, "Drain")
	runID := runScript(t, srv, script.ID)

	srv.CancelRuns(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := srv.WaitRuns(ctx); err != nil {
		t.Fatalf("WaitRuns() = %v, want nil", err)
	}
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusCanceled {
		t.Errorf("status = %q, want canceled", run.Status)
	}
	if err := srv.WaitRuns(ctx); err != nil {
		t.Errorf("WaitRuns() without runs = %v, want nil", err)
	}
}

func TestTailLines(t *testing.T) {
	t.Parallel()

	logDir := t.TempDir()
	path := filepath.Join(logDir, "run.log")
	lines := make([]string, 0, 250)
	for index := range 250 {
		lines = append(lines, "line "+strconv.Itoa(index))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	tail := tailLines(path, logDir, 200, 10<<20)
	if len(tail) != 200 {
		t.Fatalf("tail lines = %d, want 200", len(tail))
	}
	if tail[0] != "line 50" || tail[len(tail)-1] != "line 249" {
		t.Errorf("tail bounds = %q..%q, want line 50..line 249", tail[0], tail[len(tail)-1])
	}
	if got := tailLines(filepath.Join(logDir, "missing.log"), logDir, 10, 10<<20); got != nil {
		t.Errorf("missing log tail = %q, want nil", got)
	}
	outside := filepath.Join(t.TempDir(), "outside.log")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o600); err != nil {
		t.Fatalf("write outside log: %v", err)
	}
	if got := tailLines(outside, logDir, 10, 10<<20); got != nil {
		t.Errorf("outside log tail = %q, want nil", got)
	}
	// Байтовый кап режет окно чтения с конца: хвост не вылезает за кап.
	capped := tailLines(path, logDir, 200, 100)
	if len(capped) == 0 || capped[len(capped)-1] != "line 249" {
		t.Fatalf("capped tail = %q, want tail ending with line 249", capped)
	}
	if got := len(strings.Join(capped, "\n")) + 1; got > 256 {
		t.Errorf("capped tail size = %d, want <= 256", got)
	}
}

// TestFinishedRunPrunesHistory проверяет, что завершённый запуск просит
// владельца подрезать историю не чаще заданного периода.

// TestScriptDeleteRacesStart проверяет сериализацию удаления и старта:
// конкурентные delete/start не оставляют процесс-призрак (active-запись без
// строки скрипта в базе) — либо delete получает script_running, либо start
// упирается в отсутствие записи, но не оба успешно. Запуск заблокирован
// gate, поэтому оба успеха означают потерю сериализации, а не быстрый финиш.
func TestScriptDeleteRacesStart(t *testing.T) {
	t.Parallel()

	for i := range 50 {
		gate := make(chan struct{})
		srv, st, _ := newScriptServer(t, &fakeExecutor{gate: gate})
		script := seedScript(t, srv, st, "RaceDelete")
		handler := srv.Handler()
		scriptPath := "/api/scripts/" + strconv.FormatInt(script.ID, 10)

		start := make(chan struct{})
		var runRec, delRec *httptest.ResponseRecorder
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			runRec = doScriptRequest(t, handler, http.MethodPost, scriptPath+"/run", "")
		}()
		go func() {
			defer wg.Done()
			<-start
			delRec = doScriptRequest(t, handler, http.MethodDelete, scriptPath, "")
		}()
		close(start)
		wg.Wait()

		runOK := runRec.Code == http.StatusAccepted
		delOK := delRec.Code == http.StatusNoContent
		if runOK && delOK {
			srv.runs.mu.Lock()
			_, busy := srv.runs.active[script.ID]
			srv.runs.mu.Unlock()
			_, err := st.GetScript(t.Context(), script.ID)
			close(gate)
			if busy && errors.Is(err, errs.ErrNotFound) {
				t.Fatalf("призрак запуска (итерация %d): active-запись без строки скрипта", i)
			}
			t.Fatalf("delete и start оба успешны (итерация %d): run=%d delete=%d", i, runRec.Code, delRec.Code)
		}
		close(gate)
		if runOK {
			waitRunFree(t, srv, script.ID)
		}
	}
}

func TestFinishedRunPrunesHistory(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{output: []string{"ok"}})
	pruned := make(chan struct{}, 1)
	srv.deps.RunPruner = func(context.Context) { pruned <- struct{}{} }
	srv.pruneEvery = 1
	script := seedScript(t, srv, st, "Prune")
	runID := runScript(t, srv, script.ID)
	waitRunTerminal(t, st, runID)

	select {
	case <-pruned:
	case <-time.After(2 * time.Second):
		t.Fatal("finished run did not trigger history pruning")
	}
}

// TestStartRunAfterCancelRuns новый запуск после остановки приёма
// отклоняется кодом not_active, призраков running не остаётся.
func TestStartRunAfterCancelRuns(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{})
	script := seedScript(t, srv, st, "NoNewAfterStop")

	srv.CancelRuns(t.Context())

	rec := doScriptRequest(t, srv.Handler(), http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(script.ID, 10)+"/run", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("run after CancelRuns status = %d, want 409: %s", rec.Code, rec.Body)
	}
	if code := decodeScriptBody[runConflictBody](t, rec).Code; code != "not_active" {
		t.Fatalf("code = %q, want not_active", code)
	}

	// Призраков running не остаётся: ни записи в реестре, ни строк в базе.
	srv.runs.mu.Lock()
	_, busy := srv.runs.active[script.ID]
	srv.runs.mu.Unlock()
	if busy {
		t.Fatal("реестр содержит active-запись после отклонённого запуска")
	}
	runs, err := st.ListRuns(t.Context(), script.ID, 10)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	for _, run := range runs {
		if run.Status == scripts.StatusRunning {
			t.Fatalf("призрак running в базе: %+v", run)
		}
	}
}
