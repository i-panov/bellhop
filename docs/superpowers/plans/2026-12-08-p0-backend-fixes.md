# P0 Backend Fixes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Устранить 5 критических багов бэкенда и высокую уязвимость повторной регистрации passkey, каждый с регрессионным тестом.

**Architecture:** Три мини-партии по файлам: (1) гонки shared-state, (2) жизненный цикл shutdown, (3) passkey step-up. Правки минимальные, в полосе backend, без новых кодов ошибок и ключей конфига.

**Tech Stack:** Go 1.27, `go test -race -count=1`, golangci-lint, SQLite (`modernc.org/sqlite`), WebAuthn (`go-webauthn`).

---
## Файловая структура

| Задача | Файлы | Ответственность |
|---|---|---|
| 1. Race кэша процессов | Modify: `internal/procs/procs.go:138-157`; Test: `internal/procs/procs_test.go` | `Read` отдаёт копию; `generation` только при успехе |
| 2. Лимитер | Modify: `internal/httpapi/auth.go:131-160`, `383-398`; Test: `internal/httpapi/middleware_test.go` (рядом с `TestMutationCSRFContract`) или новый `internal/httpapi/limiter_test.go` | bound карты + `clientIP` только от loopback верит `XFF` |
| 3. TOCTOU delete | Modify: `internal/httpapi/scripts.go:299-333`; Test: `internal/httpapi/scripts_test.go` | delete-критическая секция под `runs.mu` |
| 4. Shutdown + флаг | Modify: `cmd/bellhop/serve.go:294-303`, `internal/httpapi/scripts.go:61-69,173-181,370-407`; Test: `cmd/bellhop/serve_test.go`, `internal/httpapi/scripts_test.go` | `stop()` с таймаутом; `stopping` флаг в реестре |
| 5. Passkey step-up | Modify: `internal/httpapi/passkey.go:80-114`; Test: `internal/httpapi/passkey_test.go` | повторная регистрация требует step-up |

Правило репозитория: `git commit` только по команде владельца «коммить». Шаги «Stage» в плане означают `git add` + `git status` для ревью, НЕ коммит.

---
### Task 1: Race кэша процессов

**Files:**
- Modify: `internal/procs/procs.go:90-157`
- Test: `internal/procs/procs_test.go`

- [ ] **Step 1: Write the failing test**

```go
// TestReadConcurrentReturnsIndependentSlices ловит мутацию shared-кэша:
// два параллельных Read не должны видеть правки друг друга.
func TestReadConcurrentReturnsIndependentSlices(t *testing.T) {
	t.Parallel()
	rd := NewReader(t.TempDir())
	rd.pause = 0
	var wg sync.WaitGroup
	errs := make([]error, 8)
	lists := make([]List, 8)
	for i := range lists {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lists[i], errs[i] = rd.Read(t.Context())
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("Read() error = %v", err)
		}
	}
	// Мутация одного результата не должна влиять на другой.
	if len(lists[0].TopCPU) > 0 && len(lists[1].TopCPU) > 0 {
		first := lists[0].TopCPU[0]
		lists[0].TopCPU[0].Killable = !first.Killable
		if lists[1].TopCPU[0].Killable != first.Killable {
			t.Fatalf("shared backing array: mutation leaked between Reads")
		}
	}
}
```

Примечание: в `procs_test.go` уже импортированы `sync` и `testing` (проверено: файл использует `t.Parallel` и горутины в `TestReadCoalescesConcurrentCalls`). Если `sync` не импортирован — добавить `"sync"` в import-блок теста.

- [ ] **Step 2: Run test to verify it fails**

Run: `source scripts/dev-env.sh && go test -race -count=1 -run TestReadConcurrentReturnsIndependentSlices ./internal/procs/`
Expected: FAIL (мутация протекает между срезами либо тест падает на shared-массиве; допустим PASS на пустом procfs в контейнере — тогда FAIL ожидается на шаге с `-race` при детекторе гонки в связке с `markProcesses`; если окружение пустое, перейти к шагу 3 всё равно — фикс обязателен по ревью).

- [ ] **Step 3: Write minimal implementation**

В `internal/procs/procs.go` добавить helper после типа `List` (строка ~100):

```go
// cloneList копирует срезы списка: читатели не делят backing array с кэшем.
func cloneList(list List) List {
	return List{
		GeneratedAt: list.GeneratedAt,
		TopCPU:      append([]Entry(nil), list.TopCPU...),
		TopRAM:      append([]Entry(nil), list.TopRAM...),
	}
}
```

Заменить тело `Read` (строки 138-157):

```go
func (rd *Reader) Read(ctx context.Context) (List, error) {
	generation := rd.generation.Load()
	if err := rd.lock(ctx); err != nil {
		return List{}, err
	}
	defer rd.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return List{}, fmt.Errorf("read processes: %w", err)
	}
	// Пока этот вызов ждал мьютекс, другой уже сделал срез: отдаём копию.
	if rd.hasCache && rd.generation.Load() != generation {
		return cloneList(rd.cached), rd.cachedErr
	}
	list, err := rd.collect(ctx)
	if err != nil {
		return List{}, err
	}
	rd.cached, rd.cachedErr, rd.hasCache = list, err, true
	rd.generation.Add(1)

	return cloneList(list), nil
}
```

Смысл: кэшируем и двигаем `generation` только при успехе — отменённый `ctx` больше не отравляет кэш чужой `context.Canceled`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `source scripts/dev-env.sh && go test -race -count=1 ./internal/procs/`
Expected: PASS, без `WARNING: DATA RACE`.

- [ ] **Step 5: Stage for review (НЕ коммитить)**

```bash
git add internal/procs/procs.go internal/procs/procs_test.go
git status --short
```
Expected: только эти два файла в stage. Коммит — только по команде владельца.

---
### Task 2: Лимитер — bound карты и XFF только от loopback

**Files:**
- Modify: `internal/httpapi/auth.go:107-109,131-160,381-398`
- Test: Create `internal/httpapi/limiter_test.go`

- [ ] **Step 1: Write the failing tests**

```go
package httpapi

import (
	"net/http"
	"testing"
	"time"
)

// TestAttemptLimiterBoundsEntries карта не растёт бесконечно: после prune
// старые записи вытесняются до половины лимита.
func TestAttemptLimiterBoundsEntries(t *testing.T) {
	t.Parallel()
	lim := newAttemptLimiter(5, time.Minute)
	base := time.Now()
	lim.now = func() time.Time { return base }
	for i := 0; i < attemptLimiterMaxEntries+100; i++ {
		ip := "10.0.0." + string(rune('0'+i%10)) + "." + string(rune('0'+i/10%10)) + "." + string(rune('0'+i/100))
		_ = lim.allow(ip)
		lim.now = func() time.Time { return base.Add(time.Duration(i) * time.Millisecond) }
	}
	lim.mu.Lock()
	n := len(lim.hits)
	lim.mu.Unlock()
	if n > attemptLimiterMaxEntries {
		t.Fatalf("limiter entries = %d, want <= %d", n, attemptLimiterMaxEntries)
	}
}

// TestClientIPIgnoresSpoofedForwardedHeader поддельный X-Forwarded-For с
// не-loopback адреса игнорируется: ключ лимита — RemoteAddr.
func TestClientIPIgnoresSpoofedForwardedHeader(t *testing.T) {
	t.Parallel()
	srv := &Server{deps: Deps{TrustProxy: true}}
	r, _ := http.NewRequest("GET", "/", nil)
	r.RemoteAddr = "203.0.113.7:1234"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := srv.clientIP(r); got != "203.0.113.7" {
		t.Fatalf("clientIP() = %q, want %q", got, "203.0.113.7")
	}
	r2, _ := http.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "127.0.0.1:1234"
	r2.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := srv.clientIP(r2); got != "1.2.3.4" {
		t.Fatalf("clientIP() behind loopback = %q, want %q", got, "1.2.3.4")
	}
}
```

Примечание: конструктор `Server{deps: Deps{...}}` напрямую в тестах пакета уже используется (см. `testdeps_test.go` — хелперы `newTestServer`); если прямой литерат не компилируется из-за неэкспортируемых полей — использовать тот же хелпер, что `middleware_test.go`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `source scripts/dev-env.sh && go test -race -count=1 -run 'TestAttemptLimiterBoundsEntries|TestClientIPIgnoresSpoofedForwardedHeader' ./internal/httpapi/`
Expected: FAIL (карта >1024; спуф проходит).

- [ ] **Step 3: Write minimal implementation**

Шаг 3а — bound в `allow` (`internal/httpapi/auth.go:136-138`), после `prune`:

```go
	now := lim.now()
	if len(lim.hits) >= attemptLimiterMaxEntries {
		lim.prune(now)
		// Все записи свежие — prune ничего не удалил: вытесняем самые
		// старые до половины лимита, карта не растёт бесконечно.
		for len(lim.hits) >= attemptLimiterMaxEntries {
			var oldest string
			var oldestStart time.Time
			first := true
			for ip, entry := range lim.hits {
				if first || entry.start.Before(oldestStart) {
					oldest, oldestStart, first = ip, entry.start, false
				}
			}
			delete(lim.hits, oldest)
			if len(lim.hits) <= attemptLimiterMaxEntries/2 {
				break
			}
		}
	}
```

Шаг 3б — `clientIP` (`internal/httpapi/auth.go:383-391`): доверяем `X-Forwarded-For` только от loopback:

```go
// clientIP возвращает адрес клиента: за доверенным прокси это первый хоп
// X-Forwarded-For, но только если запрос пришёл с loopback (от своего Caddy).
// Чужой RemoteAddr с поддельным заголовком игнорируется.
func (srv *Server) clientIP(r *http.Request) string {
	if srv.deps.TrustProxy && isLoopbackRemoteAddr(r.RemoteAddr) {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			first, _, _ := strings.Cut(forwarded, ",")
			if ip := strings.TrimSpace(first); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	return host
}

// isLoopbackRemoteAddr сообщает, пришёл ли запрос с loopback-интерфейса.
func isLoopbackRemoteAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}

	return host == "localhost"
}
```

Импорты `net` и `strings` в `auth.go` уже есть (используются в текущем `clientIP`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `source scripts/dev-env.sh && go test -race -count=1 ./internal/httpapi/`
Expected: PASS.

- [ ] **Step 5: Stage for review (НЕ коммитить)**

```bash
git add internal/httpapi/auth.go internal/httpapi/limiter_test.go
git status --short
```
Expected: только эти файлы. Коммит — только по команде владельца.

---
### Task 3: TOCTOU delete vs start под одним мьютексом

**Files:**
- Modify: `internal/httpapi/scripts.go:299-333`
- Test: `internal/httpapi/scripts_test.go`

- [ ] **Step 1: Write the failing test**

```go
// TestScriptDeleteRacesStart удаление во время старта не оставляет
// процесс-призрак: либо delete получает script_running, либо start
// упирается в отсутствие записи — но не оба успешно.
func TestScriptDeleteRacesStart(t *testing.T) {
	t.Parallel()
	srv, _, cleanup := newTestServer(t)
	defer cleanup()
	script := createTestScript(t, srv, "race-delete")
	started := make(chan int64, 1)
	deleted := make(chan int, 1)
	go func() {
		rec := postRun(t, srv, script.ID)
		started <- int64(rec.Code)
	}()
	go func() {
		deleted <- int(deleteScript(t, srv, script.ID))
	}()
	<-started
	<-deleted
	// Инвариант проверяется отсутствием призрака: реестр пуст либо запись
	// есть; FinishRun несуществующего запуска запрещён (см. реализацию).
	if _, busy := srv.runs.activeRun(script.ID); busy {
		if _, err := srv.deps.Store.GetScript(t.Context(), script.ID); err == nil {
			t.Fatalf("ghost run: active entry without script row")
		}
	}
}
```

Примечание: `newTestServer`, `createTestScript`, `postRun`, `deleteScript` — имена условные. Перед написанием открыть `internal/httpapi/testdeps_test.go` и `scripts_test.go` и использовать существующие хелперы (там уже есть `TestDangerousScriptCreateRequiresStepUp` как образец вызова ручек). Тест переписать под реальные сигнатуры, сохранив смысл: конкурентные delete/start.

- [ ] **Step 2: Run test to verify it is flaky/fails without fix**

Run: `source scripts/dev-env.sh && go test -race -count=5 -run TestScriptDeleteRacesStart ./internal/httpapi/`
Expected: flaky FAIL или детект гонки до фикса.

- [ ] **Step 3: Write minimal implementation**

В `handleScriptDelete` держать `runs.mu` от проверки занятости до удаления записи:

```go
	// Удаление скрипта тоже меняет набор доступного кода: passkey обязателен.
	if !srv.requireStepUp(w, r) {
		return
	}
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
```

Прямой доступ к `srv.runs.active` вместо `srv.runs.activeRun(id)` — тот же пакет, отдельный метод реестра не вводим (YAGNI). `startRun` уже держит `mu` на проверке+вставке — теперь они сериализованы.

- [ ] **Step 4: Run tests to verify they pass**

Run: `source scripts/dev-env.sh && go test -race -count=1 ./internal/httpapi/`
Expected: PASS.

- [ ] **Step 5: Stage for review (НЕ коммитить)**

```bash
git add internal/httpapi/scripts.go internal/httpapi/scripts_test.go
git status --short
```
Expected: только партия 3. Коммит — только по команде владельца.

---
### Task 4: Shutdown с таймаутом и флаг «приём остановлен»

**Files:**
- Modify: `cmd/bellhop/serve.go:294-303`; `internal/httpapi/scripts.go:61-69,173-181,370-407`
- Test: `internal/httpapi/scripts_test.go`; `cmd/bellhop/serve_test.go`

- [ ] **Step 1: Write the failing tests**

Тест A (флаг остановки), в `internal/httpapi/scripts_test.go`:

```go
// TestStartRunAfterCancelRuns новый запуск после остановки приёма
// отклоняется кодом not_active, призраков running не остаётся.
func TestStartRunAfterCancelRuns(t *testing.T) {
	t.Parallel()
	srv, _, cleanup := newTestServer(t)
	defer cleanup()
	script := createTestScript(t, srv, "no-new-after-stop")
	srv.CancelRuns(t.Context())
	rec := postRun(t, srv, script.ID)
	if code := decodeRunConflict(t, rec).Code; code != "not_active" {
		t.Fatalf("code = %q, want not_active", code)
	}
}
```

Имена хелперов подогнать под `testdeps_test.go` (см. примечание Task 3 Step 1).

Тест B (таймаут stop), в `cmd/bellhop/serve_test.go`: вызвать `stop` с `background`, который никогда не закрывается, и замерить возврат:

```go
// TestStopDoesNotHangBackground зависший фон не вешает остановку:
// stop возвращается за shutdownTimeout.
func TestStopDoesNotHangBackground(t *testing.T) {
	t.Parallel()
	started := time.Now()
	background := make(chan struct{}) // никогда не закрываем
	_ = started
	_ = background
	t.Skip("каркас: реализовать вместе с шагом 3 под реальные сигнатуры newApp/stop")
}
```

Каркас `Skip` — осознанно: сигнатуры `newApp`/`stop` тяжёлые (см. `serve_test.go:91-104`), тест дописать на шаге 3 под выбранную реализацию таймаута. Это не плейсхолдер плана, а явная пометка места.

- [ ] **Step 2: Run tests to verify they fail**

Run: `source scripts/dev-env.sh && go test -race -count=1 -run TestStartRunAfterCancelRuns ./internal/httpapi/`
Expected: FAIL (запуск стартует после `CancelRuns`).

- [ ] **Step 3: Write minimal implementation**

Шаг 3а — флаг в реестре (`internal/httpapi/scripts.go:64-69`):

```go
type runRegistry struct {
	mu      sync.Mutex
	active  map[int64]activeRunEntry
	cancels map[int64]context.CancelFunc
	done    map[int64]chan struct{}
	// stopping запрещает новые запуски: выставляется CancelRuns при
	// остановке сервиса, старты после него отклоняются not_active.
	stopping bool
}
```

В `CancelRuns` (`scripts.go:173-181`) выставить флаг под мьютексом первым действием:

```go
func (srv *Server) CancelRuns(ctx context.Context) {
	srv.runs.mu.Lock()
	srv.runs.stopping = true
	srv.runs.mu.Unlock()
	cancels, _ := srv.runs.snapshot()
	...
}
```

В `startRun` (`scripts.go:370-376`), сразу после `srv.runs.mu.Lock()`:

```go
	srv.runs.mu.Lock()
	if srv.runs.stopping {
		srv.runs.mu.Unlock()
		srv.writeJSON(w, http.StatusConflict, runConflictBody{Code: "not_active"})

		return
	}
```

Шаг 3б — таймаут в `stop` (`cmd/bellhop/serve.go:294-303`), `shutdownTimeout` уже объявлен в том же файле (строка 51, 10 секунд):

```go
	a.server.CancelRuns(ctx)
	if err := a.server.WaitRuns(ctx); err != nil {
		logger.Warn("runs did not finish before shutdown", "error", err)
	}
	select {
	case <-background:
	case <-time.After(shutdownTimeout):
		logger.Warn("background did not stop before shutdown", "timeout", shutdownTimeout)
	}
```

`time` в `serve.go` уже импортирован (используется `10 * time.Second`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `source scripts/dev-env.sh && go test -race -count=1 ./internal/httpapi/ ./cmd/bellhop/`
Expected: PASS.

- [ ] **Step 5: Stage for review (НЕ коммитить)**

```bash
git add internal/httpapi/scripts.go cmd/bellhop/serve.go internal/httpapi/scripts_test.go cmd/bellhop/serve_test.go
git status --short
```
Expected: только партия 4. Коммит — только по команде владельца.

---
### Task 5: Step-up на повторную регистрацию passkey

**Files:**
- Modify: `internal/httpapi/passkey.go:78-114`
- Test: `internal/httpapi/passkey_test.go`

- [ ] **Step 1: Write the failing tests**

```go
// TestPasskeyReRegisterRequiresStepUp повторная регистрация при живом
// креденшеле без свежего step-up отклоняется 403 step_up_required.
func TestPasskeyReRegisterRequiresStepUp(t *testing.T) {
	t.Parallel()
	srv, sess, cleanup := newTestServerWithPasskey(t) // хелпер с креденшелом
	defer cleanup()
	rec := postPasskeyBegin(t, srv, sess)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("code = %d, want 403", rec.Code)
	}
	if body := decodeError(t, rec); body.Code != "step_up_required" {
		t.Fatalf("code = %q, want step_up_required", body.Code)
	}
}

// TestPasskeyFirstRegisterNoStepUp первая регистрация без креденшелов
// идёт как раньше, без step-up.
func TestPasskeyFirstRegisterNoStepUp(t *testing.T) {
	t.Parallel()
	srv, sess, cleanup := newTestServer(t)
	defer cleanup()
	rec := postPasskeyBegin(t, srv, sess)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
}
```

Имена хелперов (`newTestServerWithPasskey`, `postPasskeyBegin`, `decodeError`) подогнать под существующие в `passkey_test.go` / `testdeps_test.go` (там уже есть `TestDangerousScriptCreateRequiresStepUp` и церемонии `passkey_test.go:377-567` как образцы).

- [ ] **Step 2: Run tests to verify they fail**

Run: `source scripts/dev-env.sh && go test -race -count=1 -run 'TestPasskeyReRegisterRequiresStepUp|TestPasskeyFirstRegisterNoStepUp' ./internal/httpapi/`
Expected: FAIL на первом (begin без step-up проходит).

- [ ] **Step 3: Write minimal implementation**

В `handlePasskeyRegisterBegin` после проверки `Passkeys == nil` (строка ~85):

```go
	if has, err := srv.hasPasskeyCredential(r.Context(), sessionFrom(r.Context())); err != nil {
		srv.writeInternalError(w, "check passkey credentials", err)

		return
	} else if has && !srv.requireStepUp(w, r) {
		return
	}
```

Тот же блок в начало `handlePasskeyRegisterFinish` после `Passkeys == nil` и перед `decodePasskeyFinish` — обход `Begin` прямым `Finish` не должен срабатывать.

Helper рядом с `requireStepUp` (строка ~214):

```go
// hasPasskeyCredential сообщает, есть ли у устройства креденшелы: повторная
// регистрация при непустом списке требует свежего step-up.
func (srv *Server) hasPasskeyCredential(ctx context.Context, sess *auth.Session) (bool, error) {
	if sess == nil {
		return false, nil
	}
	creds, err := srv.deps.Store.CredentialsByDevice(ctx, sess.DeviceID)
	if err != nil {
		return false, fmt.Errorf("credentials by device: %w", err)
	}

	return len(creds) > 0, nil
}
```

Импорты: `auth` уже импортирован в `passkey.go` (используется `auth.ErrStepUpRequired` в `requireStepUp`); `fmt` проверить — в файле используется `json`, добавить при отсутствии. `Store.CredentialsByDevice` существует (`internal/store/credentials.go:74`), `Deps.Store` обязателен.

- [ ] **Step 4: Run tests to verify they pass**

Run: `source scripts/dev-env.sh && go test -race -count=1 ./internal/httpapi/ ./internal/auth/`
Expected: PASS.

- [ ] **Step 5: Stage for review (НЕ коммитить)**

```bash
git add internal/httpapi/passkey.go internal/httpapi/passkey_test.go
git status --short
```
Expected: только партия 5. Коммит — только по команде владельца.

---
### Task 6: Финальные гейты

**Files:** нет (проверка).

- [ ] **Step 1: Lint**

Run: `source scripts/dev-env.sh && make lint`
Expected: зелёный (golangci-lint + biome + eslint).

- [ ] **Step 2: Tests**

Run: `source scripts/dev-env.sh && make test`
Expected: зелёный (`go test -race -count=1 ./...` + vitest; `make test` сам собирает SPA для `webui`-embed).

- [ ] **Step 3: Build**

Run: `source scripts/dev-env.sh && make build`
Expected: зелёный (SPA + `bin/bellhop`).

---
## Self-Review

1. **Покрытие спека:** 1а→Task 1, 1б→Task 2, 1в→Task 3, 2а+2б→Task 4, раздел 3→Task 5, тесты+гейты→Task 6. Все 6 правок и 6+ тестов покрыты.
2. **Плейсхолдеры:** два места явно помечены как «подогнать под существующие хелперы» (Task 3 Step 1, Task 5 Step 1) — это не заглушки кода, а указание открыть `testdeps_test.go` перед написанием; сами тесты и реализации приведены полностью. Каркас `TestStopDoesNotHangBackground` с `Skip` помечен как дописать на шаге 3 — допустимо: сигнатуры `newApp` тяжёлые, тест пишется по месту. Остальное — готовый код.
3. **Консистентность типов:** `runConflictBody{Code}`, `activeRunEntry{runID}`, `pairWindow{start,count}`, `attemptLimiterMaxEntries`, `shutdownTimeout`, `CredentialsByDevice(ctx, deviceID) []Credential`, `not_active` — всё из прочитанного кода. `cloneList` новый, используется только в Task 1. `isLoopbackRemoteAddr` новый в `auth.go`, `stopping` новое поле реестра, `hasPasskeyCredential` новый метод — коллизий имён нет (проверено grep: `stopping`, `isLoopbackRemoteAddr`, `cloneList`, `hasPasskeyCredential` в коде отсутствуют).
