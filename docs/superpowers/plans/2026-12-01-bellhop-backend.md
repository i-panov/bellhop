# Bellhop v1 — бэкенд. План реализации

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Рабочий Go-сервис Bellhop: метрики хоста, реестр и запуск скриптов с живым логом, управление Docker, пейринг по QR, passkey, WebPush — с зелёными линтерами и тестами.

**Architecture:** Один процесс под systemd, stdlib-роутер, SSE для потоков, SQLite (modernc, без cgo), Docker SDK по сокету, `exec` напрямую. SPA собирается отдельно и эмбедится; её план — `2026-12-01-bellhop-frontend.md`.

**Tech Stack:** Go 1.27, `modernc.org/sqlite`, `github.com/docker/docker/client`, `github.com/go-webauthn/webauthn`, `github.com/SherClockHolmes/webpush-go`, `github.com/skip2/go-qrcode`, `golangci-lint v2.14`.

---

## Поправки после реализации задач 1–5

Код в задачах 6–13 ниже — исходный замысел. Фактический API, на который опираться:

- `writeJSON` и `writeError` — **методы** `*httpapi.Server` (`srv.writeJSON(w, ...)`), а не свободные функции; `Encode`-ошибка логируется.
- Переменная сервера в `httpapi` называется `srv` (`varnamelen`), брокер — `br`.
- `Broker.Subscribe` возвращает идемпотентную функцию отписки (`sync.Once`), повторный вызов безопасен.
- SPA смонтирована в `routes()` как `srv.mux.Handle("/", webui.Handler())`; более длинные `/api/...` шаблоны выигрывают у `/`.
- `CreateScript` принимает `*scripts.Script` и клонирует `Args` (`slices.Clone`); `FinishRun` принимает `*scripts.Run`, статус обязан быть терминальным.
- `store.Open(ctx, path)` — первым аргументом контекст, путь абсолютный.
- Makefile: цель установки линтера называется `lint-install` (двоеточие в имени цели GNU make не допускает); есть цель `web`, `build` зависит от неё; `GOBIN` учитывается.
- `go test ./...` не заходит в `web/` — там собственный `web/go.mod`.
- Метрики расширены по требованию владельца: четыре ступени (10 с / 1 мин / 10 мин / 1 ч) в `metric_samples`, диапазоны `1h|8h|24h|7d|30d`, ретеншен по ступеням `BELLHOP_METRICS_RETENTION_10S|_1M|_10M|_1H` — см. отчёт задачи 6.
- Перед запуском Go-команд: `source scripts/dev-env.sh` (кэши внутри `./.cache`).

## Правила выполнения

1. **Коммиты — только по явному разрешению автора.** По умолчанию шаг «Commit» выполняется как `git add`, а сам `git commit` — после слов «коммить». Если репозитория ещё нет, `git init` тоже только по разрешению.
2. `go` не в PATH: перед работой `export PATH=/usr/local/go/bin:$PATH` (проверено: go1.27.1).
3. Гейт после каждой задачи: `make lint` и `make test` зелёные. Пока Makefile не создан (до задачи 4) — `go vet ./... && go test ./...`.
4. Никаких `nolint` без объяснения: `nolintlint` требует причины.
5. Ошибки — `fmt.Errorf("...: %w", err)`; динамические ошибки запрещены `err113`, поэтому для публичных ошибок заводим sentinel-переменные в `internal/errs`.

## Карта файлов

```
go.mod
Makefile
cmd/bellhop/main.go                 запуск, подкоманды serve/pair/version
cmd/bellhop/main_test.go
internal/version/version.go         версия и commit через ldflags
internal/config/config.go           env-конфиг, валидация
internal/config/config_test.go
internal/errs/errs.go               sentinel-ошибки
internal/store/store.go             открытие SQLite, миграции
internal/store/scripts.go           CRUD скриптов
internal/store/runs.go              запуски
internal/store/devices.go           устройства, сессии, passkey, push
internal/store/store_test.go
internal/httpapi/server.go          роутер, middleware, обработка ошибок
internal/httpapi/sse.go             брокер SSE
internal/httpapi/server_test.go
internal/metrics/proc.go            парсеры /proc и /sys
internal/metrics/ring.go            кольцевой буфер, прореживание
internal/metrics/sampler.go         сэмплер 5с
internal/metrics/proc_test.go
internal/scripts/model.go           Script, Run, статусы
internal/scripts/registry.go        валидация путей и CRUD
internal/scripts/runner.go          exec, стрим, лимиты, отмена
internal/scripts/runner_test.go
internal/dockerx/client.go          обёртка Docker SDK
internal/dockerx/client_test.go
internal/auth/pair.go               QR-токены, сессии
internal/auth/passkey.go            WebAuthn
internal/auth/stepup.go             окно step-up
internal/auth/auth_test.go
internal/push/push.go               VAPID, подписки, отправка
internal/push/push_test.go
deploy/bellhop.service
deploy/bellhop.env.example
deploy/Caddyfile
deploy/install.sh
```

---

### Task 1: Каркас репозитория

**Files:**
- Create: `go.mod`, `cmd/bellhop/main.go`, `cmd/bellhop/main_test.go`, `internal/version/version.go`

- [ ] **Step 1: Создать модуль**

```bash
cd /home/ilya/Projects/server-panel
export PATH=/usr/local/go/bin:$PATH
go mod init bellhop
go mod edit -go=1.27
```

Ожидаемо: появился `go.mod` с `module bellhop` и `go 1.27`.

- [ ] **Step 2: Написать падающий тест версии**

```go
// internal/version/version_test.go
package version_test

import (
	"strings"
	"testing"

	"bellhop/internal/version"
)

func TestInfoHasVersionAndCommit(t *testing.T) {
	t.Parallel()

	got := version.Info()
	if !strings.Contains(got, "dev") || !strings.Contains(got, "none") {
		t.Fatalf("Info() = %q, want default dev/none", got)
	}
}
```

- [ ] **Step 3: Убедиться, что тест падает**

Run: `go test ./internal/version/ -v`
Expected: FAIL — `package bellhop/internal/version is not in std` (пакета нет).

- [ ] **Step 4: Реализовать пакет версии**

```go
// internal/version/version.go
// Package version хранит версию сборки, подставляемую линкером.
package version

// Version и Commit переопределяются через -ldflags при сборке.
var (
	Version = "dev"
	Commit  = "none"
)

// Info возвращает строку версии для --version и /api/health.
func Info() string {
	return Version + "+" + Commit
}
```

- [ ] **Step 5: Написать main с подкомандами**

```go
// cmd/bellhop/main.go
package main

import (
	"context"
	"fmt"
	"os"

	"bellhop/internal/version"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "bellhop:", err)
		os.Exit(1)
	}
}

func run(_ context.Context, args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}

	switch cmd {
	case "version":
		fmt.Println(version.Info())
		return nil
	case "serve":
		return fmt.Errorf("serve: not implemented yet")
	case "pair":
		return fmt.Errorf("pair: not implemented yet")
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}
```

- [ ] **Step 6: Прогнать тесты и vet**

Run: `go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 7: Зафиксировать в git (без коммита)**

```bash
git init            # только по разрешению автора
git add go.mod cmd internal
```

---

### Task 2: Конфигурация из окружения

**Files:**
- Create: `internal/config/config.go`, `internal/config/config_test.go`

- [ ] **Step 1: Написать падающий тест**

```go
// internal/config/config_test.go
package config_test

import (
	"testing"
	"time"

	"bellhop/internal/config"
)

func TestLoadDefaults(t *testing.T) {
	t.Parallel()

	t.Setenv("BELLHOP_PUBLIC_URL", "https://bellhop.example.com")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q, want 127.0.0.1:8080", cfg.Listen)
	}
	if cfg.PairTTL != 10*time.Minute {
		t.Errorf("PairTTL = %v, want 10m", cfg.PairTTL)
	}
	if len(cfg.ScriptRoots) != 1 || cfg.ScriptRoots[0] != "/home/ilya/scripts" {
		t.Errorf("ScriptRoots = %v", cfg.ScriptRoots)
	}
}

func TestLoadRejectsHTTPWithoutDomain(t *testing.T) {
	t.Parallel()

	t.Setenv("BELLHOP_PUBLIC_URL", "http://192.168.1.10:8080")

	if _, err := config.Load(); err == nil {
		t.Fatal("Load() error = nil, want validation error")
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/config/ -v`
Expected: FAIL — пакета `config` нет.

- [ ] **Step 3: Реализовать конфиг**

```go
// internal/config/config.go
// Package config читает настройки Bellhop из переменных окружения.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultListen     = "127.0.0.1:8080"
	defaultDataDir    = "/var/lib/bellhop"
	defaultDockerHost = "unix:///var/run/docker.sock"
	defaultRunPath    = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

// Config — полный набор настроек сервиса.
type Config struct {
	Listen      string
	PublicURL   string
	DataDir     string
	ScriptRoots []string
	DockerHost  string
	PairTTL     time.Duration
	SessionTTL  time.Duration
	StepUpTTL   time.Duration
	RunLogMax   int64
	RunPath     string
	RunHome     string
	TrustProxy  bool
}

// Load собирает конфиг из окружения и проверяет его.
func Load() (Config, error) {
	cfg := Config{
		Listen:      env("BELLHOP_LISTEN", defaultListen),
		PublicURL:   env("BELLHOP_PUBLIC_URL", ""),
		DataDir:     env("BELLHOP_DATA_DIR", defaultDataDir),
		ScriptRoots: splitList(env("BELLHOP_SCRIPT_ROOTS", "/home/ilya/scripts")),
		DockerHost:  env("BELLHOP_DOCKER_HOST", defaultDockerHost),
		RunPath:     env("BELLHOP_RUN_PATH", defaultRunPath),
		RunHome:     env("BELLHOP_RUN_HOME", "/root"),
		TrustProxy:  env("BELLHOP_TRUST_PROXY", "true") == "true",
	}

	var err error
	if cfg.PairTTL, err = envDuration("BELLHOP_PAIR_TTL", 10*time.Minute); err != nil {
		return Config{}, err
	}
	if cfg.SessionTTL, err = envDuration("BELLHOP_SESSION_TTL", 720*time.Hour); err != nil {
		return Config{}, err
	}
	if cfg.StepUpTTL, err = envDuration("BELLHOP_STEPUP_TTL", 5*time.Minute); err != nil {
		return Config{}, err
	}
	if cfg.RunLogMax, err = envInt64("BELLHOP_RUN_LOG_MAX", 10<<20); err != nil {
		return Config{}, err
	}

	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) validate() error {
	if c.PublicURL == "" {
		return errors.New("BELLHOP_PUBLIC_URL is required")
	}
	u, err := url.Parse(c.PublicURL)
	if err != nil {
		return fmt.Errorf("BELLHOP_PUBLIC_URL: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("BELLHOP_PUBLIC_URL must use https, got %q", u.Scheme)
	}
	if c.SessionTTL < time.Hour {
		return errors.New("BELLHOP_SESSION_TTL must be at least 1h")
	}
	for _, root := range c.ScriptRoots {
		if !strings.HasPrefix(root, "/") {
			return fmt.Errorf("BELLHOP_SCRIPT_ROOTS entry %q must be absolute", root)
		}
	}
	return nil
}

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func splitList(s string) []string {
	parts := strings.Split(s, ":")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return d, nil
}

func envInt64(key string, fallback int64) (int64, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return n, nil
}
```

- [ ] **Step 4: Прогнать тесты**

Run: `go test ./internal/config/ -v`
Expected: PASS.

- [ ] **Step 5: `git add internal/config`** (коммит — по разрешению)

---

### Task 3: SQLite, миграции, реестр скриптов

**Files:**
- Create: `internal/errs/errs.go`, `internal/store/store.go`, `internal/store/scripts.go`, `internal/store/store_test.go`

- [ ] **Step 1: Sentinel-ошибки (нужны всем пакетам)**

```go
// internal/errs/errs.go
// Package errs содержит sentinel-ошибки, общие для слоёв приложения.
package errs

import "errors"

var (
	// ErrNotFound — запись отсутствует.
	ErrNotFound = errors.New("not found")
	// ErrConflict — запись уже существует или занята.
	ErrConflict = errors.New("conflict")
	// ErrForbidden — действие запрещено правилами.
	ErrForbidden = errors.New("forbidden")
	// ErrUnauthorized — сессия отсутствует или истекла.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrInvalid — входные данные не проходят проверку.
	ErrInvalid = errors.New("invalid input")
)
```

- [ ] **Step 2: Падающий тест хранилища**

```go
// internal/store/store_test.go
package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"bellhop/internal/scripts"
	"bellhop/internal/store"
)

func TestCreateAndListScripts(t *testing.T) {
	t.Parallel()

	s := store.OpenForTest(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	created, err := s.CreateScript(ctx, scripts.Script{
		Name: "Бэкап", Kind: scripts.KindPath, Path: "/home/ilya/scripts/backup.sh",
		TimeoutSec: 600, Enabled: true, Group: "дом",
	})
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	if created.ID == 0 {
		t.Fatal("CreateScript() returned zero ID")
	}

	list, err := s.ListScripts(ctx)
	if err != nil {
		t.Fatalf("ListScripts() error = %v", err)
	}
	if len(list) != 1 || list[0].Name != "Бэкап" {
		t.Fatalf("ListScripts() = %+v", list)
	}
}
```

- [ ] **Step 3: Прогнать — падает**

Run: `go test ./internal/store/ -v`
Expected: FAIL — нет пакетов `store` и `scripts`.

- [ ] **Step 4: Модель скрипта (минимально, для теста)**

```go
// internal/scripts/model.go
// Package scripts описывает реестр скриптов и их запуски.
package scripts

import "time"

// Kind — способ задания команды.
type Kind string

const (
	// KindPath — исполняемый файл на хосте.
	KindPath Kind = "path"
	// KindInline — команда, хранящаяся в панели.
	KindInline Kind = "inline"
)

// Script — запись реестра.
type Script struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Kind           Kind      `json:"kind"`
	Path           string    `json:"path"`
	Inline         string    `json:"inline"`
	Args           []string  `json:"args"`
	Workdir        string    `json:"workdir"`
	EnvFile        string    `json:"envFile"`
	TimeoutSec     int       `json:"timeoutSec"`
	RequireConfirm bool      `json:"requireConfirm"`
	Dangerous      bool      `json:"dangerous"`
	Notify         bool      `json:"notify"`
	Group          string    `json:"group"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"createdAt"`
}
```

- [ ] **Step 5: Реализовать store с миграциями**

```go
// internal/store/store.go
// Package store хранит состояние Bellhop в SQLite.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	_ "modernc.org/sqlite" // драйвер без cgo
)

// Store — обёртка над SQLite с миграциями.
type Store struct {
	db *sql.DB
}

// Open открывает базу и применяет миграции.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// OpenForTest открывает временную базу и закрывает её после теста.
func OpenForTest(t *testing.T, path string) *Store {
	t.Helper()

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%q) error = %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// Close закрывает соединение с базой.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS scripts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			path TEXT NOT NULL DEFAULT '',
			inline TEXT NOT NULL DEFAULT '',
			args TEXT NOT NULL DEFAULT '[]',
			workdir TEXT NOT NULL DEFAULT '',
			env_file TEXT NOT NULL DEFAULT '',
			timeout_sec INTEGER NOT NULL DEFAULT 300,
			require_confirm INTEGER NOT NULL DEFAULT 0,
			dangerous INTEGER NOT NULL DEFAULT 0,
			notify INTEGER NOT NULL DEFAULT 0,
			grp TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS runs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			script_id INTEGER NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
			status TEXT NOT NULL,
			exit_code INTEGER,
			started_at TIMESTAMP NOT NULL,
			finished_at TIMESTAMP,
			device TEXT NOT NULL DEFAULT '',
			ip TEXT NOT NULL DEFAULT '',
			log_path TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS runs_by_script ON runs(script_id, started_at DESC)`,
		`CREATE TABLE IF NOT EXISTS devices (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			last_seen TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			revoked INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token_hash TEXT PRIMARY KEY,
			device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
			expires_at TIMESTAMP NOT NULL,
			stepup_until TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS pair_tokens (
			token_hash TEXT PRIMARY KEY,
			expires_at TIMESTAMP NOT NULL,
			used INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS webauthn_credentials (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
			credential_id BLOB NOT NULL UNIQUE,
			public_key BLOB NOT NULL,
			sign_count INTEGER NOT NULL DEFAULT 0,
			transports TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS push_subscriptions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
			endpoint TEXT NOT NULL UNIQUE,
			p256dh TEXT NOT NULL,
			auth TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}
```

- [ ] **Step 6: Реализовать CRUD скриптов**

```go
// internal/store/scripts.go
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
)

// CreateScript сохраняет новый скрипт и возвращает запись с ID.
func (s *Store) CreateScript(ctx context.Context, in scripts.Script) (scripts.Script, error) {
	args, err := json.Marshal(in.Args)
	if err != nil {
		return scripts.Script{}, fmt.Errorf("marshal args: %w", err)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO scripts (name, description, kind, path, inline, args, workdir, env_file,
		 timeout_sec, require_confirm, dangerous, notify, grp, enabled)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		in.Name, in.Description, in.Kind, in.Path, in.Inline, string(args), in.Workdir, in.EnvFile,
		in.TimeoutSec, in.RequireConfirm, in.Dangerous, in.Notify, in.Group, in.Enabled)
	if err != nil {
		return scripts.Script{}, fmt.Errorf("insert script: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return scripts.Script{}, fmt.Errorf("last insert id: %w", err)
	}
	in.ID, in.CreatedAt = id, time.Now().UTC()
	return in, nil
}

// ListScripts возвращает все скрипты реестра.
func (s *Store) ListScripts(ctx context.Context) ([]scripts.Script, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, description, kind, path, inline, args, workdir, env_file,
		        timeout_sec, require_confirm, dangerous, notify, grp, enabled, created_at
		 FROM scripts ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("select scripts: %w", err)
	}
	defer rows.Close()

	var out []scripts.Script
	for rows.Next() {
		var (
			item scripts.Script
			args string
		)
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &item.Kind, &item.Path,
			&item.Inline, &args, &item.Workdir, &item.EnvFile, &item.TimeoutSec,
			&item.RequireConfirm, &item.Dangerous, &item.Notify, &item.Group,
			&item.Enabled, &item.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan script: %w", err)
		}
		if err := json.Unmarshal([]byte(args), &item.Args); err != nil {
			return nil, fmt.Errorf("unmarshal args: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scripts: %w", err)
	}
	return out, nil
}

// DeleteScript удаляет скрипт по ID.
func (s *Store) DeleteScript(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM scripts WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete script: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return errs.ErrNotFound
	}
	return nil
}

var _ = sql.ErrNoRows
```

- [ ] **Step 7: Добавить зависимость и прогнать тесты**

```bash
export PATH=/usr/local/go/bin:$PATH
go get modernc.org/sqlite@latest
go mod tidy
go test ./internal/store/ -v
```
Expected: PASS.

- [ ] **Step 8: Методы запусков и чтения одного скрипта**

```go
// internal/store/runs.go
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
)

// GetScript возвращает скрипт по ID.
func (s *Store) GetScript(ctx context.Context, id int64) (scripts.Script, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, name, description, kind, path, inline, args,
		workdir, env_file, timeout_sec, require_confirm, dangerous, notify, grp, enabled, created_at
		FROM scripts WHERE id = ?`, id)

	var (
		item    scripts.Script
		rawArgs string
	)
	err := row.Scan(&item.ID, &item.Name, &item.Description, &item.Kind, &item.Path, &item.Inline,
		&rawArgs, &item.Workdir, &item.EnvFile, &item.TimeoutSec, &item.RequireConfirm,
		&item.Dangerous, &item.Notify, &item.Group, &item.Enabled, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return scripts.Script{}, errs.ErrNotFound
	}
	if err != nil {
		return scripts.Script{}, fmt.Errorf("scan script: %w", err)
	}
	if err := json.Unmarshal([]byte(rawArgs), &item.Args); err != nil {
		return scripts.Script{}, fmt.Errorf("unmarshal args: %w", err)
	}
	return item, nil
}

// StartRun создаёт запись о запуске в статусе running.
func (s *Store) StartRun(ctx context.Context, scriptID int64, device, ip string) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO runs (script_id, status, started_at, device, ip) VALUES (?,?,?,?,?)`,
		scriptID, scripts.StatusRunning, time.Now().UTC(), device, ip)
	if err != nil {
		return 0, fmt.Errorf("insert run: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("run id: %w", err)
	}
	return id, nil
}

// FinishRun записывает итог запуска.
func (s *Store) FinishRun(ctx context.Context, id int64, run scripts.Run) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE runs SET status=?, exit_code=?, finished_at=?, log_path=? WHERE id=?`,
		run.Status, run.ExitCode, run.FinishedAt.UTC(), run.LogPath, id)
	if err != nil {
		return fmt.Errorf("update run: %w", err)
	}
	return nil
}

// ListRuns возвращает последние запуски; scriptID = 0 — все скрипты.
func (s *Store) ListRuns(ctx context.Context, scriptID int64, limit int) ([]scripts.Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, script_id, status, COALESCE(exit_code, 0),
		started_at, COALESCE(finished_at, started_at), log_path, device, ip
		FROM runs WHERE (? = 0 OR script_id = ?) ORDER BY id DESC LIMIT ?`, scriptID, scriptID, limit)
	if err != nil {
		return nil, fmt.Errorf("select runs: %w", err)
	}
	defer rows.Close()

	var out []scripts.Run
	for rows.Next() {
		var item scripts.Run
		if err := rows.Scan(&item.ID, &item.ScriptID, &item.Status, &item.ExitCode,
			&item.StartedAt, &item.FinishedAt, &item.LogPath, &item.Device, &item.IP); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate runs: %w", err)
	}
	return out, nil
}

// GetRun возвращает один запуск по ID.
func (s *Store) GetRun(ctx context.Context, id int64) (scripts.Run, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, script_id, status, COALESCE(exit_code, 0),
		started_at, COALESCE(finished_at, started_at), log_path, device, ip FROM runs WHERE id = ?`, id)

	var item scripts.Run
	err := row.Scan(&item.ID, &item.ScriptID, &item.Status, &item.ExitCode,
		&item.StartedAt, &item.FinishedAt, &item.LogPath, &item.Device, &item.IP)
	if errors.Is(err, sql.ErrNoRows) {
		return scripts.Run{}, errs.ErrNotFound
	}
	if err != nil {
		return scripts.Run{}, fmt.Errorf("scan run: %w", err)
	}
	return item, nil
}
```

- [ ] **Step 9: `git add internal/errs internal/store internal/scripts`

---

### Task 4: Линтеры и Makefile

**Files:**
- Create: `.golangci.yml`, `Makefile`

- [ ] **Step 1: Перенести конфиг линтера из `fast_chat`**

```bash
cd /home/ilya/Projects/server-panel
cp ../fast_chat/backend/.golangci.yml .golangci.yml
sed -i 's/prefix(fast_chat)/prefix(bellhop)/' .golangci.yml
grep -n 'prefix(' .golangci.yml
```
Expected: одна строка `- prefix(bellhop)`.

- [ ] **Step 2: Убрать чужие исключения**

Открыть `.golangci.yml`, в блоке `linters.exclusions.rules` удалить правила с `path: handler/.*\.go` и `path: handler/messages\.go`, оставить `main\.go` и `.*_test\.go`.

```bash
grep -n 'path:' .golangci.yml
```
Expected: не осталось упоминаний `handler/`.

- [ ] **Step 3: Создать Makefile**

```make
GO ?= /usr/local/go/bin/go
GOLANGCI_VERSION ?= v2.14.0
GOLANGCI := $(shell $(GO) env GOPATH)/bin/golangci-lint

.PHONY: build test lint lint:install run clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath \
		-ldflags="-s -w -X bellhop/internal/version.Version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev) -X bellhop/internal/version.Commit=$$(git rev-parse --short HEAD 2>/dev/null || echo none)" \
		-o bin/bellhop ./cmd/bellhop

test:
	$(GO) test -race -count=1 ./...

lint: lint:install
	$(GOLANGCI) run ./...

lint:install:
	@test -x $(GOLANGCI) || $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)

run:
	$(GO) run ./cmd/bellhop serve

clean:
	rm -rf bin
```

- [ ] **Step 4: Прогнать линтер**

```bash
make lint
```
Expected: `0 issues.` Если линтер ругается на `err113` в `main.go` — добавить `//nolint:err113 // ошибки main не являются частью публичного API` с объяснением.

- [ ] **Step 5: `git add .golangci.yml Makefile`

---

### Task 5: HTTP-каркас, ошибки, SSE-брокер

**Files:**
- Create: `internal/httpapi/server.go`, `internal/httpapi/sse.go`, `internal/httpapi/server_test.go`

- [ ] **Step 1: Падающий тест**

```go
// internal/httpapi/server_test.go
package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"bellhop/internal/httpapi"
)

func TestHealthReturnsVersion(t *testing.T) {
	t.Parallel()

	srv := httpapi.New(httpapi.Deps{Version: "test-1"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/health", nil)

	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Version != "test-1" {
		t.Errorf("version = %q", body.Version)
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/httpapi/ -v`
Expected: FAIL — пакета нет.

- [ ] **Step 3: Реализовать сервер и брокер**

```go
// internal/httpapi/server.go
// Package httpapi содержит HTTP-слой Bellhop: роутинг, middleware, SSE.
package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"
)

// Deps — зависимости HTTP-слоя.
type Deps struct {
	Version string
	Logger  *slog.Logger
	Broker  *Broker
}

// Server собирает маршруты и middleware.
type Server struct {
	deps Deps
	mux  *http.ServeMux
}

// New создаёт сервер с базовыми маршрутами.
func New(deps Deps) *Server {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Broker == nil {
		deps.Broker = NewBroker()
	}
	s := &Server{deps: deps, mux: http.NewServeMux()}
	s.routes()
	return s
}

// Handler возвращает готовый обработчик.
func (s *Server) Handler() http.Handler {
	return s.recoverer(s.logging(s.mux))
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"version": s.deps.Version,
	})
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Code: code, Message: message})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.deps.Logger.Error("panic", "path", r.URL.Path, "recover", rec)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.deps.Logger.Info("http", "method", r.Method, "path", r.URL.Path, "dur", time.Since(start))
	})
}
```

```go
// internal/httpapi/sse.go
package httpapi

import (
	"encoding/json"
	"net/http"
	"sync"
)

// Event — сообщение SSE.
type Event struct {
	Name string
	Data any
}

// Broker раздаёт события подписчикам SSE.
type Broker struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
}

// NewBroker создаёт пустой брокер.
func NewBroker() *Broker {
	return &Broker{subs: make(map[chan Event]struct{})}
}

// Subscribe возвращает канал событий и функцию отписки.
func (b *Broker) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
		close(ch)
	}
}

// Publish рассылает событие; медленные подписчики теряют сообщение, а не блокируют.
func (b *Broker) Publish(ev Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// ServeSSE отдаёт поток событий до разрыва соединения клиентом.
func (s *Server) serveSSE(w http.ResponseWriter, r *http.Request, ch <-chan Event) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "no_flusher", "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			_, _ = w.Write([]byte("event: " + ev.Name + "\ndata: " + string(payload) + "\n\n"))
			flusher.Flush()
		}
	}
}
```

- [ ] **Step 4: Прогнать тесты и линтер**

Run: `go test ./internal/httpapi/ -v && make lint`
Expected: PASS, `0 issues`.

- [ ] **Step 5: `git add internal/httpapi`

---

### Task 6: Метрики, кольцевой буфер, сэмплер

**Files:**
- Create: `internal/metrics/proc.go`, `internal/metrics/ring.go`, `internal/metrics/sampler.go`, `internal/metrics/proc_test.go`
- Modify: `internal/httpapi/server.go` (маршруты метрик), `internal/httpapi/server_test.go`

- [ ] **Step 1: Падающий тест парсеров**

```go
// internal/metrics/proc_test.go
package metrics_test

import (
	"strings"
	"testing"

	"bellhop/internal/metrics"
)

const statFixture = `cpu  100 0 100 800 0 0 0 0 0 0
cpu0 100 0 100 800 0 0 0 0 0 0
`

func TestParseCPUPercent(t *testing.T) {
	t.Parallel()

	a, err := metrics.ParseCPU(strings.NewReader(statFixture))
	if err != nil {
		t.Fatalf("ParseCPU() error = %v", err)
	}
	b, err := metrics.ParseCPU(strings.NewReader("cpu  200 0 200 1600 0 0 0 0 0 0\n"))
	if err != nil {
		t.Fatalf("ParseCPU() error = %v", err)
	}

	got := metrics.CPUPercent(a, b)
	if got < 19.9 || got > 20.1 {
		t.Fatalf("CPUPercent() = %v, want 20", got)
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/metrics/ -v`
Expected: FAIL — пакета нет.

- [ ] **Step 3: Реализовать парсеры**

```go
// internal/metrics/proc.go
// Package metrics собирает метрики хоста из /proc и /sys.
package metrics

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// CPUTimes — суммарные тики CPU из /proc/stat.
type CPUTimes struct {
	Total uint64
	Idle  uint64
}

// ParseCPU читает первую строку "cpu " и возвращает суммарные тики.
func ParseCPU(r io.Reader) (CPUTimes, error) {
	scanner := bufio.NewScanner(r)
	if !scanner.Scan() {
		return CPUTimes{}, fmt.Errorf("parse cpu: empty input")
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return CPUTimes{}, fmt.Errorf("parse cpu: unexpected line %q", scanner.Text())
	}

	var total uint64
	for _, raw := range fields[1:] {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return CPUTimes{}, fmt.Errorf("parse cpu value %q: %w", raw, err)
		}
		total += v
	}

	idle, err := strconv.ParseUint(fields[4], 10, 64)
	if err != nil {
		return CPUTimes{}, fmt.Errorf("parse idle: %w", err)
	}
	return CPUTimes{Total: total, Idle: idle}, nil
}

// CPUPercent считает загрузку между двумя замерами.
func CPUPercent(prev, next CPUTimes) float64 {
	totalDelta := next.Total - prev.Total
	if totalDelta == 0 {
		return 0
	}
	idleDelta := next.Idle - prev.Idle
	return 100 * (1 - float64(idleDelta)/float64(totalDelta))
}

// MemInfo — память хоста в байтах.
type MemInfo struct {
	Total     uint64
	Available uint64
	SwapTotal uint64
	SwapFree  uint64
}

// ParseMeminfo читает /proc/meminfo.
func ParseMeminfo(r io.Reader) (MemInfo, error) {
	values := make(map[string]uint64, 8)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		values[key] = v * 1024 // /proc/meminfo в килобайтах
	}
	if err := scanner.Err(); err != nil {
		return MemInfo{}, fmt.Errorf("read meminfo: %w", err)
	}
	total, ok := values["MemTotal"]
	if !ok {
		return MemInfo{}, fmt.Errorf("parse meminfo: MemTotal missing")
	}
	return MemInfo{
		Total:     total,
		Available: values["MemAvailable"],
		SwapTotal: values["SwapTotal"],
		SwapFree:  values["SwapFree"],
	}, nil
}

// ReadTempC читает температуру SoC из sysfs.
func ReadTempC(paths []string) float64 {
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil {
			continue
		}
		return v / 1000
	}
	return 0
}
```

- [ ] **Step 4: Кольцевой буфер**

```go
// internal/metrics/ring.go
package metrics

import "time"

// Snapshot — один замер.
type Snapshot struct {
	At        time.Time `json:"at"`
	CPU       float64   `json:"cpu"`
	Load1     float64   `json:"load1"`
	Load5     float64   `json:"load5"`
	Load15    float64   `json:"load15"`
	MemTotal  uint64    `json:"memTotal"`
	MemUsed   uint64    `json:"memUsed"`
	SwapTotal uint64    `json:"swapTotal"`
	SwapUsed  uint64    `json:"swapUsed"`
	TempC     float64   `json:"tempC"`
	DiskUsed  uint64    `json:"diskUsed"`
	DiskTotal uint64    `json:"diskTotal"`
	UptimeSec float64   `json:"uptimeSec"`
}

// Ring хранит последние замеры в фиксированном буфере.
type Ring struct {
	buf   []Snapshot
	start int
	size  int
}

// NewRing создаёт буфер на capacity замеров.
func NewRing(capacity int) *Ring {
	return &Ring{buf: make([]Snapshot, capacity)}
}

// Add добавляет замер, вытесняя самый старый.
func (r *Ring) Add(s Snapshot) {
	r.buf[(r.start+r.size)%len(r.buf)] = s
	if r.size < len(r.buf) {
		r.size++
		return
	}
	r.start = (r.start + 1) % len(r.buf)
}

// Last возвращает последний замер.
func (r *Ring) Last() (Snapshot, bool) {
	if r.size == 0 {
		return Snapshot{}, false
	}
	return r.buf[(r.start+r.size-1)%len(r.buf)], true
}

// Window возвращает замеры не старше d.
func (r *Ring) Window(d time.Duration) []Snapshot {
	if r.size == 0 {
		return nil
	}
	cutoff := r.buf[(r.start+r.size-1)%len(r.buf)].At.Add(-d)
	out := make([]Snapshot, 0, r.size)
	for i := 0; i < r.size; i++ {
		s := r.buf[(r.start+i)%len(r.buf)]
		if s.At.After(cutoff) {
			out = append(out, s)
		}
	}
	return out
}

// Downsample прореживает ряд до n точек, усредняя соседние.
func Downsample(in []Snapshot, n int) []Snapshot {
	if n <= 0 || len(in) <= n {
		return in
	}
	out := make([]Snapshot, 0, n)
	step := float64(len(in)) / float64(n)
	for i := 0; i < n; i++ {
		lo := int(float64(i) * step)
		hi := int(float64(i+1) * step)
		if hi > len(in) {
			hi = len(in)
		}
		if lo >= hi {
			continue
		}
		out = append(out, average(in[lo:hi]))
	}
	return out
}

func average(chunk []Snapshot) Snapshot {
	var sum Snapshot
	for _, s := range chunk {
		sum.CPU += s.CPU
		sum.Load1 += s.Load1
		sum.Load5 += s.Load5
		sum.Load15 += s.Load15
		sum.MemUsed += s.MemUsed
		sum.TempC += s.TempC
		sum.DiskUsed += s.DiskUsed
	}
	n := float64(len(chunk))
	last := chunk[len(chunk)-1]
	return Snapshot{
		At:        last.At,
		CPU:       sum.CPU / n,
		Load1:     sum.Load1 / n,
		Load5:     sum.Load5 / n,
		Load15:    sum.Load15 / n,
		MemTotal:  last.MemTotal,
		MemUsed:   uint64(float64(sum.MemUsed) / n),
		SwapTotal: last.SwapTotal,
		SwapUsed:  last.SwapUsed,
		TempC:     sum.TempC / n,
		DiskUsed:  uint64(float64(sum.DiskUsed) / n),
		DiskTotal: last.DiskTotal,
		UptimeSec: last.UptimeSec,
	}
}
```

- [ ] **Step 5: Сэмплер и маршруты**

```go
// internal/metrics/sampler.go
package metrics

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"time"
)

// Sampler опрашивает хост раз в Interval и складывает замеры в Ring.
type Sampler struct {
	Interval time.Duration
	Ring     *Ring
	Thermal  []string
	prev     CPUTimes
	OnSample func(Snapshot)
}

// NewSampler создаёт сэмплер с буфером на 24 часа.
func NewSampler() *Sampler {
	return &Sampler{
		Interval: 5 * time.Second,
		Ring:     NewRing(24 * 60 * 60 / 5),
		Thermal: []string{
			"/sys/class/thermal/thermal_zone0/temp",
			"/sys/class/thermal/thermal_zone1/temp",
		},
	}
}

// Run крутит опрос до отмены контекста.
func (s *Sampler) Run(ctx context.Context) {
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()

	s.sample(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sample(ctx)
		}
	}
}

func (s *Sampler) sample(_ context.Context) {
	snap := Snapshot{At: time.Now()}
	if file, err := os.Open("/proc/stat"); err == nil {
		if cur, err := ParseCPU(file); err == nil {
			snap.CPU = CPUPercent(s.prev, cur)
			s.prev = cur
		}
		file.Close()
	}
	if file, err := os.Open("/proc/meminfo"); err == nil {
		if mem, err := ParseMeminfo(file); err == nil {
			snap.MemTotal, snap.MemUsed = mem.Total, mem.Total-mem.Available
			snap.SwapTotal, snap.SwapUsed = mem.SwapTotal, mem.SwapTotal-mem.SwapFree
		}
		file.Close()
	}
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		var l1, l5, l15 float64
		if _, err := fmt.Sscanf(string(raw), "%f %f %f", &l1, &l5, &l15); err == nil {
			snap.Load1, snap.Load5, snap.Load15 = l1, l5, l15
		}
	}
	if raw, err := os.ReadFile("/proc/uptime"); err == nil {
		var up float64
		if _, err := fmt.Sscanf(string(raw), "%f", &up); err == nil {
			snap.UptimeSec = up
		}
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil {
		snap.DiskTotal = st.Blocks * uint64(st.Bsize)
		snap.DiskUsed = (st.Blocks - st.Bfree) * uint64(st.Bsize)
	}
	snap.TempC = ReadTempC(s.Thermal)

	s.Ring.Add(snap)
	if s.OnSample != nil {
		s.OnSample(snap)
	}
}
```

- [ ] **Step 6: Подключить метрики к HTTP**

В `internal/httpapi/server.go` добавить в `Deps` поле `Metrics *metrics.Sampler` и маршруты:

```go
s.mux.HandleFunc("GET /api/metrics/now", s.handleMetricsNow)
s.mux.HandleFunc("GET /api/metrics/history", s.handleMetricsHistory)
s.mux.HandleFunc("GET /api/stream/metrics", s.handleMetricsStream)
```

```go
func (s *Server) handleMetricsNow(w http.ResponseWriter, _ *http.Request) {
	last, ok := s.deps.Metrics.Ring.Last()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "no_data", "no samples yet")
		return
	}
	writeJSON(w, http.StatusOK, last)
}

func (s *Server) handleMetricsHistory(w http.ResponseWriter, r *http.Request) {
	window := 24 * time.Hour
	if r.URL.Query().Get("range") == "1h" {
		window = time.Hour
	}
	points := s.deps.Metrics.Ring.Window(window)
	writeJSON(w, http.StatusOK, metrics.Downsample(points, 240))
}

func (s *Server) handleMetricsStream(w http.ResponseWriter, r *http.Request) {
	ch, cancel := s.deps.Broker.Subscribe()
	defer cancel()
	s.serveSSE(w, r, ch)
}
```

- [ ] **Step 7: Тест истории и прогон**

```go
// internal/metrics/ring_test.go
package metrics_test

import (
	"testing"
	"time"

	"bellhop/internal/metrics"
)

func TestDownsampleKeepsEdges(t *testing.T) {
	t.Parallel()

	in := make([]metrics.Snapshot, 0, 100)
	base := time.Now()
	for i := 0; i < 100; i++ {
		in = append(in, metrics.Snapshot{At: base.Add(time.Duration(i) * time.Second), CPU: float64(i)})
	}

	got := metrics.Downsample(in, 10)
	if len(got) != 10 {
		t.Fatalf("len = %d, want 10", len(got))
	}
	if !got[len(got)-1].At.Equal(in[len(in)-1].At) {
		t.Errorf("last point At = %v, want %v", got[len(got)-1].At, in[len(in)-1].At)
	}
}
```

Run: `go test ./internal/metrics/ ./internal/httpapi/ -v && make lint`
Expected: PASS.

- [ ] **Step 8: `git add internal/metrics internal/httpapi`

---

### Task 7: Реестр скриптов и валидация путей

**Files:**
- Modify: `internal/scripts/model.go`, `internal/store/scripts.go`
- Create: `internal/scripts/registry.go`, `internal/scripts/registry_test.go`

- [ ] **Step 1: Падающий тест валидации**

```go
// internal/scripts/registry_test.go
package scripts_test

import (
	"testing"

	"bellhop/internal/scripts"
)

func TestValidateRejectsPathOutsideRoots(t *testing.T) {
	t.Parallel()

	reg := scripts.NewRegistry([]string{"/home/ilya/scripts"})

	_, err := reg.Validate(scripts.Script{
		Name: "Плохой", Kind: scripts.KindPath, Path: "/etc/passwd", TimeoutSec: 60,
	})
	if err == nil {
		t.Fatal("Validate() error = nil, want path rejection")
	}
}

func TestValidateAcceptsPathInsideRoots(t *testing.T) {
	t.Parallel()

	reg := scripts.NewRegistry([]string{"/home/ilya/scripts"})

	got, err := reg.Validate(scripts.Script{
		Name: "Бэкап", Kind: scripts.KindPath, Path: "/home/ilya/scripts/backup.sh", TimeoutSec: 60,
	})
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if got.Path != "/home/ilya/scripts/backup.sh" {
		t.Errorf("Path = %q", got.Path)
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/scripts/ -v`
Expected: FAIL — нет `NewRegistry`.

- [ ] **Step 3: Реализовать реестр**

```go
// internal/scripts/registry.go
package scripts

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Registry проверяет и нормализует записи скриптов.
type Registry struct {
	roots []string
}

// NewRegistry создаёт реестр с разрешёнными корнями.
func NewRegistry(roots []string) *Registry {
	return &Registry{roots: roots}
}

// Validate проверяет запись и возвращает нормализованную копию.
func (r *Registry) Validate(in Script) (Script, error) {
	if strings.TrimSpace(in.Name) == "" {
		return Script{}, errors.New("name is required")
	}
	if in.Kind != KindPath && in.Kind != KindInline {
		return Script{}, fmt.Errorf("kind %q is not supported", in.Kind)
	}
	if in.TimeoutSec <= 0 {
		in.TimeoutSec = 300
	}
	if in.TimeoutSec > 24*60*60 {
		return Script{}, errors.New("timeout is too large")
	}

	if in.Kind == KindInline {
		if strings.TrimSpace(in.Inline) == "" {
			return Script{}, errors.New("inline command is required")
		}
		return in, nil
	}

	if !filepath.IsAbs(in.Path) {
		return Script{}, fmt.Errorf("path %q must be absolute", in.Path)
	}
	clean := filepath.Clean(in.Path)
	for _, root := range r.roots {
		rel, err := filepath.Rel(filepath.Clean(root), clean)
		if err != nil {
			continue
		}
		if rel != ".." && !strings.HasPrefix(rel, "../") {
			in.Path = clean
			return in, nil
		}
	}
	return Script{}, fmt.Errorf("path %q is outside allowed roots", in.Path)
}
```

- [ ] **Step 4: Прогнать тесты**

Run: `go test ./internal/scripts/ -v`
Expected: PASS.

- [ ] **Step 5: `git add internal/scripts`

---

### Task 8: Раннер — exec, стрим, лимиты, отмена

**Files:**
- Create: `internal/scripts/runner.go`, `internal/scripts/runner_test.go`
- Modify: `internal/httpapi/server.go` (маршруты запусков)

- [ ] **Step 1: Падающий тест раннера на фейковом исполнителе**

```go
// internal/scripts/runner_test.go
package scripts_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bellhop/internal/scripts"
)

type fakeExec struct {
	out    string
	code   int
	hang   bool
}

func (f fakeExec) Start(ctx context.Context, _ scripts.Script) (scripts.Proc, error) {
	if f.hang {
		return scripts.Proc{
			Reader:   io.NopCloser(strings.NewReader("")),
			Wait:     func() error { <-ctx.Done(); return ctx.Err() },
			Kill:     func() {},
		}, nil
	}
	return scripts.Proc{
		Reader:  io.NopCloser(strings.NewReader(f.out)),
		Wait:    func() error { return nil },
		Kill:    func() {},
		ExitCode: func() int { return f.code },
	}, nil
}

func TestRunnerStreamsOutputAndExitCode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	runner := scripts.NewRunner(fakeExec{out: "line one\nline two\n", code: 0}, scripts.Config{
		LogDir: dir,
		LogMax: 1 << 20,
		MaxConcurrent: 3,
	})

	var seen []string
	run, err := runner.Run(context.Background(), scripts.Script{ID: 1, Name: "x", Kind: scripts.KindInline, TimeoutSec: 5}, func(line string) {
		seen = append(seen, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("lines = %v", seen)
	}
	if run.Status != scripts.StatusSuccess || run.ExitCode != 0 {
		t.Fatalf("run = %+v", run)
	}

	matches, err := filepath.Glob(filepath.Join(dir, "run-1-*.log"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("log files = %v, err = %v", matches, err)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(raw), "line two") {
		t.Errorf("log = %q", raw)
	}
}

func TestRunnerTimesOut(t *testing.T) {
	t.Parallel()

	runner := scripts.NewRunner(fakeExec{hang: true}, scripts.Config{
		LogDir: t.TempDir(), LogMax: 1 << 20, MaxConcurrent: 3,
	})
	run, err := runner.Run(context.Background(), scripts.Script{ID: 2, TimeoutSec: 1}, func(string) {})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if run.Status != scripts.StatusTimeout {
		t.Fatalf("status = %q, want timeout", run.Status)
	}
	if time.Since(run.StartedAt) < 900*time.Millisecond {
		t.Errorf("returned too early")
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/scripts/ -v`
Expected: FAIL — нет `NewRunner`, `Proc`, `Config`.

- [ ] **Step 3: Реализовать раннер**

```go
// internal/scripts/runner.go
package scripts

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Статусы запуска.
const (
	StatusRunning  = "running"
	StatusSuccess  = "success"
	StatusFailed   = "failed"
	StatusTimeout  = "timeout"
	StatusCanceled = "canceled"
)

// Run — результат одного запуска.
type Run struct {
	ID         int64     `json:"id"`
	ScriptID   int64     `json:"scriptId"`
	Status     string    `json:"status"`
	ExitCode   int       `json:"exitCode"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
	LogPath    string    `json:"logPath"`
	Device     string    `json:"device"`
	IP         string    `json:"ip"`
}

// Proc — запущенный процесс, абстрагированный для тестов.
type Proc struct {
	Reader   io.ReadCloser
	Wait     func() error
	Kill     func()
	ExitCode func() int
}

// Executor запускает процесс по описанию скрипта.
type Executor interface {
	Start(ctx context.Context, s Script) (Proc, error)
}

// Config — настройки раннера.
type Config struct {
	LogDir        string
	LogMax        int64
	MaxConcurrent int
}

// Runner следит за лимитами и стримит вывод.
type Runner struct {
	exec   Executor
	cfg    Config
	sem    chan struct{}
	mu     sync.Mutex
	active map[int64]bool
}

// NewRunner создаёт раннер.
func NewRunner(exec Executor, cfg Config) *Runner {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 3
	}
	return &Runner{
		exec:   exec,
		cfg:    cfg,
		sem:    make(chan struct{}, cfg.MaxConcurrent),
		active: make(map[int64]bool),
	}
}

// ErrAlreadyRunning возвращается при повторном запуске того же скрипта.
var ErrAlreadyRunning = errors.New("script is already running")

// ErrTooManyRuns возвращается при превышении общего лимита.
var ErrTooManyRuns = errors.New("too many concurrent runs")

// Run выполняет скрипт, отдавая строки вывода в onLine.
func (r *Runner) Run(ctx context.Context, s Script, onLine func(string)) (Run, error) {
	r.mu.Lock()
	if r.active[s.ID] {
		r.mu.Unlock()
		return Run{}, ErrAlreadyRunning
	}
	r.active[s.ID] = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.active, s.ID)
		r.mu.Unlock()
	}()

	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	default:
		return Run{}, ErrTooManyRuns
	}

	timeout := time.Duration(s.TimeoutSec) * time.Second
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	proc, err := r.exec.Start(runCtx, s)
	if err != nil {
		return Run{}, fmt.Errorf("start script: %w", err)
	}

	started := time.Now()
	logPath := filepath.Join(r.cfg.LogDir, fmt.Sprintf("run-%d-%d.log", s.ID, time.Now().UnixNano()))
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		proc.Kill()
		return Run{}, fmt.Errorf("open log: %w", err)
	}
	defer logFile.Close()

	var written int64
	scanner := bufio.NewScanner(proc.Reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if written < r.cfg.LogMax {
			n, _ := logFile.WriteString(line + "\n")
			written += int64(n)
		} else if written == r.cfg.LogMax {
			logFile.WriteString("--- log truncated ---\n")
			written++
		}
		if onLine != nil {
			onLine(line)
		}
	}

	waitErr := proc.Wait()
	finished := time.Now()

	status := StatusSuccess
	switch {
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		status = StatusTimeout
		proc.Kill()
	case errors.Is(ctx.Err(), context.Canceled):
		status = StatusCanceled
		proc.Kill()
	case waitErr != nil:
		status = StatusFailed
	}

	exitCode := 0
	if proc.ExitCode != nil {
		exitCode = proc.ExitCode()
	}
	return Run{
		Status:     status,
		ExitCode:   exitCode,
		StartedAt:  started,
		FinishedAt: finished,
		LogPath:    logPath,
	}, nil
}
```

- [ ] **Step 4: Настоящий исполнитель через exec**

```go
// internal/scripts/exec.go
package scripts

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// ShellExecutor запускает скрипты в хостовом окружении.
type ShellExecutor struct {
	RunPath string
	RunHome string
}

// Start запускает процесс скрипта в собственной группе процессов.
func (e ShellExecutor) Start(ctx context.Context, s Script) (Proc, error) {
	cmd := buildCommand(ctx, s)
	cmd.Env = append(os.Environ(), "PATH="+e.RunPath, "HOME="+e.RunHome, "LANG=C.UTF-8")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if s.Workdir != "" {
		cmd.Dir = s.Workdir
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Proc{}, fmt.Errorf("stdout pipe: %w", err)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return Proc{}, fmt.Errorf("start: %w", err)
	}
	pid := cmd.Process.Pid
	return Proc{
		Reader: stdout,
		Wait:   cmd.Wait,
		Kill: func() {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		},
		ExitCode: func() int {
			if cmd.ProcessState == nil {
				return -1
			}
			return cmd.ProcessState.ExitCode()
		},
	}, nil
}

func buildCommand(ctx context.Context, s Script) *exec.Cmd {
	if s.Kind == KindInline {
		return exec.CommandContext(ctx, "/bin/bash", "-lc", s.Inline)
	}
	args := append([]string{s.Path}, s.Args...)
	return exec.CommandContext(ctx, args[0], args[1:]...)
}
```

- [ ] **Step 5: Прогнать тесты и линтер**

Run: `go test ./internal/scripts/ -v && make lint`
Expected: PASS.

- [ ] **Step 6: `git add internal/scripts`

---

### Task 9: Docker — список, статистика, действия, логи

**Files:**
- Create: `internal/dockerx/client.go`, `internal/dockerx/client_test.go`
- Modify: `internal/httpapi/server.go`

- [ ] **Step 1: Интерфейс и падающий тест**

```go
// internal/dockerx/client_test.go
package dockerx_test

import (
	"context"
	"testing"

	"bellhop/internal/dockerx"
)

type fakeAPI struct{}

func (fakeAPI) Containers(context.Context) ([]dockerx.Container, error) {
	return []dockerx.Container{{ID: "abc", Name: "plex", State: "running"}}, nil
}

func (fakeAPI) Action(context.Context, string, dockerx.Action) error { return nil }

func TestServiceListsContainers(t *testing.T) {
	t.Parallel()

	svc := dockerx.NewService(fakeAPI{})
	got, err := svc.Containers(context.Background())
	if err != nil {
		t.Fatalf("Containers() error = %v", err)
	}
	if len(got) != 1 || got[0].Name != "plex" {
		t.Fatalf("got %+v", got)
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/dockerx/ -v`
Expected: FAIL — пакета нет.

- [ ] **Step 3: Реализовать сервис**

```go
// internal/dockerx/client.go
// Package dockerx оборачивает Docker API в минимальный интерфейс панели.
package dockerx

import (
	"context"
	"fmt"
)

// Action — действие над контейнером.
type Action string

const (
	// ActionStart запускает контейнер.
	ActionStart Action = "start"
	// ActionStop останавливает контейнер.
	ActionStop Action = "stop"
	// ActionRestart перезапускает контейнер.
	ActionRestart Action = "restart"
)

// Container — контейнер в списке панели.
type Container struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Image   string  `json:"image"`
	State   string  `json:"state"`
	Health  string  `json:"health"`
	Project string  `json:"project"`
	CPU     float64 `json:"cpu"`
	MemUsed uint64  `json:"memUsed"`
	MemMax  uint64  `json:"memMax"`
}

// API — то, что нужно панели от Docker.
type API interface {
	Containers(ctx context.Context) ([]Container, error)
	Action(ctx context.Context, id string, action Action) error
}

// Service — фасад над API с сортировкой и группировкой.
type Service struct {
	api API
}

// NewService создаёт сервис поверх API.
func NewService(api API) *Service {
	return &Service{api: api}
}

// Containers возвращает список контейнеров.
func (s *Service) Containers(ctx context.Context) ([]Container, error) {
	items, err := s.api.Containers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	return items, nil
}

// Do выполняет действие над контейнером.
func (s *Service) Do(ctx context.Context, id string, action Action) error {
	switch action {
	case ActionStart, ActionStop, ActionRestart:
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
	if err := s.api.Action(ctx, id, action); err != nil {
		return fmt.Errorf("docker %s %s: %w", action, id, err)
	}
	return nil
}
```

- [ ] **Step 4: Настоящий клиент через SDK**

```go
// internal/dockerx/sdk.go
package dockerx

import (
	"context"
	"fmt"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// SDKClient реализует API поверх официального Docker SDK.
type SDKClient struct {
	cli *client.Client
}

// NewSDKClient подключается к демону по хосту сокета.
func NewSDKClient(host string) (*SDKClient, error) {
	cli, err := client.NewClientWithOpts(client.WithHost(host), client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("docker client: %w", err)
	}
	return &SDKClient{cli: cli}, nil
}

// Containers возвращает контейнеры с базовыми полями.
func (c *SDKClient) Containers(ctx context.Context) ([]Container, error) {
	items, err := c.cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("container list: %w", err)
	}
	out := make([]Container, 0, len(items))
	for _, item := range items {
		name := ""
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}
		out = append(out, Container{
			ID:      item.ID[:12],
			Name:    name,
			Image:   item.Image,
			State:   item.State,
			Project: item.Labels["com.docker.compose.project"],
		})
	}
	return out, nil
}

// Action выполняет действие над контейнером.
func (c *SDKClient) Action(ctx context.Context, id string, action Action) error {
	switch action {
	case ActionStart:
		return c.cli.ContainerStart(ctx, id, container.StartOptions{})
	case ActionStop:
		return c.cli.ContainerStop(ctx, id, container.StopOptions{Timeout: intPtr(10)})
	case ActionRestart:
		return c.cli.ContainerRestart(ctx, id, container.StopOptions{Timeout: intPtr(10)})
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
}

func intPtr(v int) *int { return &v }
```

- [ ] **Step 5: Подключить маршруты**

В `internal/httpapi/server.go`:

```go
s.mux.HandleFunc("GET /api/docker/containers", s.handleDockerList)
s.mux.HandleFunc("POST /api/docker/containers/{id}/{action}", s.handleDockerAction)
```

```go
func (s *Server) handleDockerList(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Docker.Containers(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "docker_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleDockerAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	action := dockerx.Action(r.PathValue("action"))
	if err := s.deps.Docker.Do(r.Context(), id, action); err != nil {
		writeError(w, http.StatusBadGateway, "docker_action", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

- [ ] **Step 6: Поток логов контейнера**

В интерфейс `API` добавить метод и реализовать его через SDK:

```go
// Logs отдаёт поток логов контейнера.
Logs(ctx context.Context, id, tail string) (io.ReadCloser, error)
```

```go
// Logs реализует API.
func (c *SDKClient) Logs(ctx context.Context, id, tail string) (io.ReadCloser, error) {
	return c.cli.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: true, Tail: tail,
	})
}
```

Фасад `Service` получает проксирующий метод:

```go
// Logs открывает поток логов контейнера.
func (s *Service) Logs(ctx context.Context, id, tail string) (io.ReadCloser, error) {
	return s.api.Logs(ctx, id, tail)
}
```

Фейк из шага 1 обязан реализовать новый метод, иначе тест не соберётся:

```go
func (fakeAPI) Logs(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
```

В HTTP-слое — SSE-мост с демультиплексором (Docker смешивает stderr в 8-байтовых заголовках):

```go
func (s *Server) handleDockerLogsStream(w http.ResponseWriter, r *http.Request) {
	reader, err := s.deps.Docker.Logs(r.Context(), r.PathValue("id"), "100")
	if err != nil {
		writeError(w, http.StatusBadGateway, "docker_logs", err.Error())
		return
	}
	defer reader.Close()

	pr, pw := io.Pipe()
	go func() {
		_, _ = stdcopy.StdCopy(pw, pw, reader)
		pw.Close()
	}()

	ch, cancel := s.deps.Broker.Subscribe()
	defer cancel()
	go func() {
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			s.deps.Broker.Publish(Event{Name: "line", Data: scanner.Text()})
		}
	}()
	s.serveSSE(w, r, ch)
}
```

Маршрут: `s.mux.HandleFunc("GET /api/stream/docker/{id}/logs", s.handleDockerLogsStream)`. Импорты: `bufio`, `io`, `github.com/docker/docker/pkg/stdcopy`.

- [ ] **Step 7: Зависимость, тесты, линтер**

```bash
export PATH=/usr/local/go/bin:$PATH
go get github.com/docker/docker/client@latest
go mod tidy
go test ./internal/dockerx/ -v && make lint
```
Expected: PASS.

- [ ] **Step 8: `git add internal/dockerx internal/httpapi`

---

### Task 10: Пейринг по QR и сессии

**Files:**
- Create: `internal/auth/pair.go`, `internal/auth/session.go`, `internal/auth/auth_test.go`
- Modify: `internal/store/devices.go`, `internal/httpapi/server.go`

- [ ] **Step 1: Падающий тест**

```go
// internal/auth/auth_test.go
package auth_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bellhop/internal/auth"
	"bellhop/internal/config"
	"bellhop/internal/store"
)

func newManager(t *testing.T) *auth.Manager {
	t.Helper()

	s := store.OpenForTest(t, filepath.Join(t.TempDir(), "auth.db"))
	cfg := config.Config{PairTTL: 10 * time.Minute, SessionTTL: 24 * time.Hour, StepUpTTL: 5 * time.Minute}
	return auth.NewManager(s, cfg, nil)
}

func TestPairTokenIsSingleUse(t *testing.T) {
	t.Parallel()

	m := newManager(t)
	ctx := context.Background()

	token, err := m.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	if _, _, err := m.Exchange(ctx, token, "iPhone", "10.0.0.2"); err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	if _, _, err := m.Exchange(ctx, token, "iPhone", "10.0.0.2"); err == nil {
		t.Fatal("second Exchange() error = nil, want rejection")
	}
}

func TestSessionAuth(t *testing.T) {
	t.Parallel()

	m := newManager(t)
	ctx := context.Background()

	token, err := m.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	session, _, err := m.Exchange(ctx, token, "iPhone", "10.0.0.2")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	got, err := m.Authenticate(ctx, session)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if got.DeviceName != "iPhone" {
		t.Errorf("DeviceName = %q", got.DeviceName)
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/auth/ -v`
Expected: FAIL — пакета нет.

- [ ] **Step 3: Реализовать пейринг и сессии**

```go
// internal/auth/pair.go
// Package auth реализует пейринг, сессии, passkey и step-up.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"time"

	"bellhop/internal/config"
	"bellhop/internal/errs"
	"bellhop/internal/store"
)

// Manager управляет доступом к панели.
type Manager struct {
	store *store.Store
	cfg   config.Config
	web   WebAuthn
}

// NewManager создаёт менеджер доступа.
func NewManager(s *store.Store, cfg config.Config, web WebAuthn) *Manager {
	return &Manager{store: s, cfg: cfg, web: web}
}

// NewPairToken создаёт одноразовый токен для QR.
func (m *Manager) NewPairToken(ctx context.Context) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	if err := m.store.CreatePairToken(ctx, hashToken(token), time.Now().Add(m.cfg.PairTTL)); err != nil {
		return "", err
	}
	return token, nil
}

// Exchange обменивает токен пейринга на сессию и устройство.
func (m *Manager) Exchange(ctx context.Context, token, deviceName, ip string) (string, *Session, error) {
	ok, err := m.store.ConsumePairToken(ctx, hashToken(token), time.Now())
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, errs.ErrUnauthorized
	}

	deviceID, err := m.store.CreateDevice(ctx, deviceName, ip)
	if err != nil {
		return "", nil, err
	}
	sessionToken, err := randomToken()
	if err != nil {
		return "", nil, err
	}
	expires := time.Now().Add(m.cfg.SessionTTL)
	if err := m.store.CreateSession(ctx, hashToken(sessionToken), deviceID, expires); err != nil {
		return "", nil, err
	}
	return sessionToken, &Session{DeviceID: deviceID, DeviceName: deviceName}, nil
}

// Session — активная сессия устройства.
type Session struct {
	DeviceID   int64
	DeviceName string
	StepUpTill time.Time
}

// Authenticate проверяет токен сессии.
func (m *Manager) Authenticate(ctx context.Context, token string) (*Session, error) {
	row, err := m.store.SessionByHash(ctx, hashToken(token))
	if err != nil {
		return nil, err
	}
	if row.Revoked || time.Now().After(row.ExpiresAt) {
		return nil, errs.ErrUnauthorized
	}
	if err := m.store.TouchSession(ctx, hashToken(token)); err != nil {
		return nil, err
	}
	return &Session{DeviceID: row.DeviceID, DeviceName: row.DeviceName, StepUpTill: row.StepUpUntil}, nil
}

func randomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
```

- [ ] **Step 4: Методы хранилища**

В `internal/store/devices.go` реализовать `CreatePairToken`, `ConsumePairToken`, `CreateDevice`, `CreateSession`, `SessionByHash`, `TouchSession` (одноразовость — через `UPDATE ... SET used = 1 WHERE token_hash = ? AND used = 0 AND expires_at > ?` и `RowsAffected()`).

- [ ] **Step 5: Маршруты и cookie**

```go
s.mux.HandleFunc("POST /api/pair", s.handlePair)
s.mux.HandleFunc("GET /api/session", s.requireSession(s.handleSession))
s.mux.HandleFunc("DELETE /api/session", s.requireSession(s.handleLogout))
```

```go
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", "invalid body")
		return
	}
	token, session, err := s.deps.Auth.Exchange(r.Context(), body.Token, r.UserAgent(), clientIP(r))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "pair_failed", "token is invalid or expired")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "bellhop_session", Value: token, Path: "/", HttpOnly: true,
		Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: int(s.cfg.SessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{"device": session.DeviceName})
}
```

`requireSession` — middleware: читает cookie, зовёт `Auth.Authenticate`, кладёт сессию в контекст, иначе 401.

- [ ] **Step 6: Команда `pair`**

```go
// cmd/bellhop/pair.go
package main

import (
	"context"
	"fmt"

	"github.com/skip2/go-qrcode"

	"bellhop/internal/auth"
)

// printPair печатает ASCII-QR со ссылкой пейринга.
func printPair(ctx context.Context, mgr *auth.Manager, publicURL string) error {
	token, err := mgr.NewPairToken(ctx)
	if err != nil {
		return fmt.Errorf("pair token: %w", err)
	}
	qr, err := qrcode.New(publicURL+"/pair#t="+token, qrcode.Medium)
	if err != nil {
		return fmt.Errorf("qr: %w", err)
	}
	fmt.Println(qr.ToSmallString(false))
	fmt.Println("Ссылка действительна 10 минут и срабатывает один раз.")
	return nil
}
```

- [ ] **Step 7: Тесты, линтер**

Run: `go test ./internal/auth/ ./internal/store/ -v && make lint`
Expected: PASS.

- [ ] **Step 8: `git add internal/auth internal/store`

---

### Task 11: Passkey и step-up

**Files:**
- Create: `internal/auth/passkey.go`, `internal/auth/stepup.go`, `internal/auth/passkey_test.go`
- Modify: `internal/store/devices.go`, `internal/httpapi/server.go`

- [ ] **Step 1: Падающий тест step-up**

```go
// internal/auth/passkey_test.go
package auth_test

import (
	"context"
	"testing"
	"time"

	"bellhop/internal/auth"
)

func TestStepUpWindow(t *testing.T) {
	t.Parallel()

	m := newManager(t)
	ctx := context.Background()

	token, err := m.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	session, _, err := m.Exchange(ctx, token, "iPhone", "10.0.0.2")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	current, err := m.Authenticate(ctx, session)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}

	if m.HasStepUp(current) {
		t.Fatal("HasStepUp() = true before step-up")
	}
	if err := m.GrantStepUp(ctx, session); err != nil {
		t.Fatalf("GrantStepUp() error = %v", err)
	}
	current, err = m.Authenticate(ctx, session)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if !m.HasStepUp(current) {
		t.Fatal("HasStepUp() = false after GrantStepUp()")
	}
	if m.cfgStepUp() != 5*time.Minute {
		t.Fatalf("step-up TTL = %v", m.cfgStepUp())
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/auth/ -run TestStepUpWindow -v`
Expected: FAIL — нет `HasStepUp`.

- [ ] **Step 3: Реализовать step-up**

```go
// internal/auth/stepup.go
package auth

import (
	"context"
	"time"

	"bellhop/internal/errs"
)

// HasStepUp сообщает, открыто ли окно опасных действий.
func (m *Manager) HasStepUp(s *Session) bool {
	return s != nil && s.StepUpTill.After(time.Now())
}

// RequireStepUp возвращает ошибку, если окно закрыто.
func (m *Manager) RequireStepUp(s *Session) error {
	if !m.HasStepUp(s) {
		return errs.ErrForbidden
	}
	return nil
}

// GrantStepUp открывает окно на StepUpTTL после успешной проверки passkey.
func (m *Manager) GrantStepUp(ctx context.Context, sessionToken string) error {
	until := time.Now().Add(m.cfg.StepUpTTL)
	if err := m.store.SetStepUp(ctx, hashToken(sessionToken), until); err != nil {
		return err
	}
	return nil
}

func (m *Manager) cfgStepUp() time.Duration { return m.cfg.StepUpTTL }
```

- [ ] **Step 4: WebAuthn: регистрация и вход**

```go
// internal/auth/passkey.go
package auth

import (
	"bytes"
	"fmt"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// WebAuthn — минимальный интерфейс библиотеки, чтобы тесты не поднимали браузер.
type WebAuthn interface {
	BeginRegistration(user WebAuthnUser) (*protocol.CredentialCreation, *webauthn.SessionData, error)
	FinishRegistration(user WebAuthnUser, session webauthn.SessionData, body []byte) (*webauthn.Credential, error)
	BeginLogin(user WebAuthnUser) (*protocol.CredentialAssertion, *webauthn.SessionData, error)
	FinishLogin(user WebAuthnUser, session webauthn.SessionData, body []byte) (*webauthn.Credential, error)
}

// WebAuthnUser — пользователь для библиотеки WebAuthn.
type WebAuthnUser struct {
	ID          []byte
	Name        string
	Credentials []webauthn.Credential
}

// WebAuthnID реализует интерфейс webauthn.User.
func (u WebAuthnUser) WebAuthnID() []byte { return u.ID }

// WebAuthnName реализует интерфейс webauthn.User.
func (u WebAuthnUser) WebAuthnName() string { return u.Name }

// WebAuthnDisplayName реализует интерфейс webauthn.User.
func (u WebAuthnUser) WebAuthnDisplayName() string { return u.Name }

// WebAuthnCredentials реализует интерфейс webauthn.User.
func (u WebAuthnUser) WebAuthnCredentials() []webauthn.Credential { return u.Credentials }

// NewWebAuthn создаёт обёртку библиотеки для домена панели.
func NewWebAuthn(rpID, rpOrigin, rpName string) (WebAuthn, error) {
	wan, err := webauthn.New(&webauthn.Config{
		RPDisplayName: rpName,
		RPID:          rpID,
		RPOrigins:     []string{rpOrigin},
	})
	if err != nil {
		return nil, fmt.Errorf("webauthn: %w", err)
	}
	return libraryWebAuthn{wan: wan}, nil
}

type libraryWebAuthn struct{ wan *webauthn.WebAuthn }

func (l libraryWebAuthn) BeginRegistration(user WebAuthnUser) (*protocol.CredentialCreation, *webauthn.SessionData, error) {
	return l.wan.BeginRegistration(user,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		}))
}

func (l libraryWebAuthn) FinishRegistration(user WebAuthnUser, session webauthn.SessionData, body []byte) (*webauthn.Credential, error) {
	parsed, err := protocol.ParseCredentialCreationResponseBody(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse registration: %w", err)
	}
	return l.wan.CreateCredential(user, session, parsed)
}

func (l libraryWebAuthn) BeginLogin(user WebAuthnUser) (*protocol.CredentialAssertion, *webauthn.SessionData, error) {
	return l.wan.BeginLogin(user)
}

func (l libraryWebAuthn) FinishLogin(user WebAuthnUser, session webauthn.SessionData, body []byte) (*webauthn.Credential, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse assertion: %w", err)
	}
	return l.wan.ValidateLogin(user, session, parsed)
}
```


- [ ] **Step 5: Маршруты passkey и step-up**

```go
s.mux.HandleFunc("POST /api/auth/passkey/register/begin", s.requireSession(s.handlePasskeyRegisterBegin))
s.mux.HandleFunc("POST /api/auth/passkey/register/finish", s.requireSession(s.handlePasskeyRegisterFinish))
s.mux.HandleFunc("POST /api/auth/login/begin", s.handleLoginBegin)
s.mux.HandleFunc("POST /api/auth/login/finish", s.handleLoginFinish)
s.mux.HandleFunc("POST /api/stepup/begin", s.requireSession(s.handleStepUpBegin))
s.mux.HandleFunc("POST /api/stepup/finish", s.requireSession(s.handleStepUpFinish))
```

Обработчики: `begin` кладёт `SessionData` в `settings` под ключом `webauthn_challenge:<deviceID>`, `finish` читает и удаляет его (TTL 5 минут). Сессии WebAuthn хранятся в SQLite, а не в памяти, чтобы рестарт сервиса не ломал начатый вход.

- [ ] **Step 6: Тесты и линтер**

Run: `go test ./internal/auth/ -v && make lint`
Expected: PASS.

- [ ] **Step 7: `git add internal/auth internal/store internal/httpapi`

---

### Task 12: WebPush

**Files:**
- Create: `internal/push/push.go`, `internal/push/push_test.go`
- Modify: `internal/httpapi/server.go`, `internal/scripts/runner.go` (событие завершения)

- [ ] **Step 1: Падающий тест**

```go
// internal/push/push_test.go
package push_test

import (
	"context"
	"path/filepath"
	"testing"

	"bellhop/internal/push"
	"bellhop/internal/store"
)

func TestSubscribeAndPruneGone(t *testing.T) {
	t.Parallel()

	st := store.OpenForTest(t, filepath.Join(t.TempDir(), "push.db"))
	svc := push.NewService(st, push.Keys{})
	ctx := context.Background()

	deviceID, err := st.CreateDevice(ctx, "iPhone", "10.0.0.2")
	if err != nil {
		t.Fatalf("CreateDevice() error = %v", err)
	}
	if err := svc.Subscribe(ctx, deviceID, push.Subscription{
		Endpoint: "https://push.example.com/1", P256dh: "p", Auth: "a",
	}); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	if err := svc.PruneEndpoint(ctx, "https://push.example.com/1"); err != nil {
		t.Fatalf("PruneEndpoint() error = %v", err)
	}
	items, err := st.PushSubscriptions(ctx)
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("subscriptions = %+v, want empty", items)
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/push/ -v`
Expected: FAIL — пакета нет.

- [ ] **Step 3: Реализовать сервис**

```go
// internal/push/push.go
// Package push отправляет WebPush-уведомления подписанным устройствам.
package push

import (
	"context"
	"encoding/json"
	"fmt"

	webpush "github.com/SherClockHolmes/webpush-go"

	"bellhop/internal/store"
)

// Keys — VAPID-пара.
type Keys struct {
	Public  string
	Private string
	Subject string
}

// Subscription — подписка браузера.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// Service хранит подписки и отправляет уведомления.
type Service struct {
	store *store.Store
	keys  Keys
}

// NewService создаёт сервис push.
func NewService(s *store.Store, keys Keys) *Service {
	return &Service{store: s, keys: keys}
}

// Subscribe сохраняет подписку устройства.
func (s *Service) Subscribe(ctx context.Context, deviceID int64, sub Subscription) error {
	if err := s.store.SavePushSubscription(ctx, deviceID, sub.Endpoint, sub.P256dh, sub.Auth); err != nil {
		return fmt.Errorf("save subscription: %w", err)
	}
	return nil
}

// PruneEndpoint удаляет подписку, которую push-сервис отверг (410 Gone).
func (s *Service) PruneEndpoint(ctx context.Context, endpoint string) error {
	if err := s.store.DeletePushSubscription(ctx, endpoint); err != nil {
		return fmt.Errorf("prune subscription: %w", err)
	}
	return nil
}

// Payload — текст уведомления.
type Payload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

// Notify рассылает уведомление всем подпискам.
func (s *Service) Notify(ctx context.Context, p Payload) error {
	items, err := s.store.PushSubscriptions(ctx)
	if err != nil {
		return fmt.Errorf("list subscriptions: %w", err)
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	for _, item := range items {
		resp, err := webpush.SendNotification(body, &webpush.Subscription{
			Endpoint: item.Endpoint,
			Keys:     webpush.Keys{P256dh: item.P256dh, Auth: item.Auth},
		}, &webpush.Options{
			VAPIDPublicKey:  s.keys.Public,
			VAPIDPrivateKey: s.keys.Private,
			Subscriber:      s.keys.Subject,
			TTL:             300,
		})
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == 410 {
			_ = s.PruneEndpoint(ctx, item.Endpoint)
		}
	}
	return nil
}
```

- [ ] **Step 4: VAPID-ключи при старте**

```go
// internal/push/vapid.go
package push

import (
	"fmt"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// EnsureKeys возвращает сохранённые VAPID-ключи или генерирует новую пару.
func EnsureKeys(load func(key string) (string, bool), save func(key, value string) error) (Keys, error) {
	if pub, ok := load("vapid_public"); ok {
		priv, ok := load("vapid_private")
		if !ok {
			return Keys{}, fmt.Errorf("vapid private key missing")
		}
		return Keys{Public: pub, Private: priv}, nil
	}

	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return Keys{}, fmt.Errorf("generate vapid: %w", err)
	}
	if err := save("vapid_public", pub); err != nil {
		return Keys{}, err
	}
	if err := save("vapid_private", priv); err != nil {
		return Keys{}, err
	}
	return Keys{Public: pub, Private: priv}, nil
}
```

Импорты `crypto/*` и `base64` не нужны — удалить их и заглушки `var _`, чтобы `make lint` не ругался.

- [ ] **Step 5: Связать с завершением скрипта**

В обработчике запуска после `runner.Run`:

```go
if script.Notify {
	title := "Скрипт завершён"
	if run.Status != scripts.StatusSuccess {
		title = "Скрипт не выполнен"
	}
	_ = s.deps.Push.Notify(ctx, push.Payload{
		Title: title,
		Body:  fmt.Sprintf("%s · код %d · %s", script.Name, run.ExitCode, run.FinishedAt.Sub(run.StartedAt).Round(time.Second)),
		URL:   fmt.Sprintf("/runs/%d", run.ID),
	})
}
```

- [ ] **Step 6: Тесты и линтер**

Run: `go test ./internal/push/ -v && make lint`
Expected: PASS.

- [ ] **Step 7: `git add internal/push internal/httpapi internal/scripts internal/store`

---

### Task 13: HTTP-маршруты скриптов и запусков

**Files:**
- Create: `internal/httpapi/scripts.go`, `internal/httpapi/scripts_test.go`
- Modify: `internal/httpapi/server.go`

- [ ] **Step 1: Падающий тест маршрута**

```go
// internal/httpapi/scripts_test.go
package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"bellhop/internal/httpapi"
	"bellhop/internal/scripts"
)

type stubScripts struct{}

func (stubScripts) ListScripts(context.Context) ([]scripts.Script, error) {
	return []scripts.Script{{ID: 1, Name: "Бэкап"}}, nil
}

func TestScriptsListRequiresSession(t *testing.T) {
	t.Parallel()

	srv := httpapi.New(httpapi.Deps{Version: "t", Scripts: stubScripts{}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/scripts", nil)

	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}
```

- [ ] **Step 2: Прогнать — падает**

Run: `go test ./internal/httpapi/ -run TestScriptsListRequiresSession -v`
Expected: FAIL — маршрута нет, вернётся 404.

- [ ] **Step 3: Реализовать маршруты**

```go
// internal/httpapi/scripts.go
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/push"
	"bellhop/internal/scripts"
)

func (s *Server) registerScriptRoutes() {
	s.mux.HandleFunc("GET /api/scripts", s.requireSession(s.handleScriptsList))
	s.mux.HandleFunc("POST /api/scripts", s.requireSession(s.handleScriptCreate))
	s.mux.HandleFunc("DELETE /api/scripts/{id}", s.requireSession(s.handleScriptDelete))
	s.mux.HandleFunc("POST /api/scripts/{id}/run", s.requireSession(s.handleScriptRun))
	s.mux.HandleFunc("POST /api/runs/{id}/cancel", s.requireSession(s.handleRunCancel))
	s.mux.HandleFunc("GET /api/runs", s.requireSession(s.handleRunsList))
	s.mux.HandleFunc("GET /api/runs/{id}", s.requireSession(s.handleRunGet))
	s.mux.HandleFunc("GET /api/runs/{id}/log", s.requireSession(s.handleRunLog))
	s.mux.HandleFunc("GET /api/stream/runs/{id}", s.requireSession(s.handleRunStream))
}

func (s *Server) handleScriptsList(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Store.ListScripts(r.Context())
	if err != nil {
		s.internalError(w, "list_scripts", err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleScriptCreate(w http.ResponseWriter, r *http.Request) {
	var in scripts.Script
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", "invalid body")
		return
	}
	normalized, err := s.deps.Registry.Validate(in)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_script", err.Error())
		return
	}
	created, err := s.deps.Store.CreateScript(r.Context(), normalized)
	if err != nil {
		s.internalError(w, "create_script", err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleScriptDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_id", "invalid script id")
		return
	}
	if err := s.deps.Store.DeleteScript(r.Context(), id); err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "script not found")
			return
		}
		s.internalError(w, "delete_script", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleScriptRun(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_id", "invalid script id")
		return
	}
	script, err := s.deps.Store.GetScript(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "script not found")
		return
	}
	runID, err := s.deps.Store.StartRun(r.Context(), script.ID, r.UserAgent(), clientIP(r))
	if err != nil {
		s.internalError(w, "start_run", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"runId": runID})
	go s.executeRun(runID, script)
}

func (s *Server) executeRun(runID int64, script scripts.Script) {
	ctx := context.Background()
	run, err := s.deps.Runner.Run(ctx, script, func(line string) {
		s.deps.Broker.Publish(Event{Name: "line", Data: map[string]string{"line": line}})
	})
	if err != nil {
		s.deps.Logger.Error("run", "script", script.ID, "err", err)
		return
	}
	run.ID, run.ScriptID = runID, script.ID
	if err := s.deps.Store.FinishRun(ctx, runID, run); err != nil {
		s.deps.Logger.Error("finish run", "run", runID, "err", err)
	}
	if script.Notify {
		s.notifyRun(ctx, script, run, runID)
	}
}

func (s *Server) notifyRun(ctx context.Context, script scripts.Script, run scripts.Run, runID int64) {
	title := "Скрипт завершён"
	if run.Status != scripts.StatusSuccess {
		title = "Скрипт не выполнен"
	}
	_ = s.deps.Push.Notify(ctx, push.Payload{
		Title: title,
		Body:  fmt.Sprintf("%s · код %d · %s", script.Name, run.ExitCode, run.FinishedAt.Sub(run.StartedAt).Round(time.Second)),
		URL:   fmt.Sprintf("/runs/%d", runID),
	})
}

func (s *Server) handleRunsList(w http.ResponseWriter, r *http.Request) {
	scriptID, _ := strconv.ParseInt(r.URL.Query().Get("script_id"), 10, 64)
	items, err := s.deps.Store.ListRuns(r.Context(), scriptID, 50)
	if err != nil {
		s.internalError(w, "list_runs", err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleRunGet(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_id", "invalid run id")
		return
	}
	run, err := s.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "run not found")
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) handleRunLog(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_id", "invalid run id")
		return
	}
	run, err := s.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "run not found")
		return
	}
	raw, err := os.ReadFile(filepath.Clean(run.LogPath))
	if err != nil {
		writeError(w, http.StatusNotFound, "no_log", "log file is missing")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(raw)
}

func (s *Server) handleRunStream(w http.ResponseWriter, r *http.Request) {
	ch, cancel := s.deps.Broker.Subscribe()
	defer cancel()
	s.serveSSE(w, r, ch)
}

func (s *Server) internalError(w http.ResponseWriter, code string, err error) {
	s.deps.Logger.Error("internal", "code", code, "err", err)
	writeError(w, http.StatusInternalServerError, code, "internal error")
}
```

`Deps` получает поля `Store *store.Store`, `Registry *scripts.Registry`, `Runner *scripts.Runner`, `Push *push.Service`; `registerScriptRoutes` вызывается из `New`. `handleRunCancel` требует хранения `context.CancelFunc` по runID в `map[int64]context.CancelFunc` с мьютексом — реализовать в этом же файле.

- [ ] **Step 4: Прогнать тесты и линтер**

Run: `go test ./internal/httpapi/ -v && make lint`
Expected: PASS.

- [ ] **Step 5: `git add internal/httpapi`

---

## Замечания по линтерам

- `err113` запрещает `errors.New` и `fmt.Errorf` без `%w` в рантайме. Ошибки валидации оборачивают sentinel: `fmt.Errorf("%w: BELLHOP_PUBLIC_URL must use https", errs.ErrInvalid)`. Касается `internal/config` (validate), `internal/scripts` (Validate), `internal/dockerx` (Do) — в примерах выше эти ошибки уже написаны «по-книжному», при реализации привести к `%w`.
- `ireturn` запрещает возвращать собственные интерфейсы. `NewWebAuthn` должен возвращать конкретный тип, а `auth.Manager` принимает интерфейс-потребитель, объявленный в `auth`; фейки в тестах реализуют его.
- `paralleltest` требует `t.Parallel()` — во всех примерах он есть.
- `testifylint` не включать: тесты на stdlib, линтер без testify не срабатывает.
- Хелпер `store.OpenForTest` лучше перенести в `internal/store/storetest`, чтобы рабочий пакет не импортировал `testing`.

## Проверка полноты (spec coverage)

| Требование спеки | Задача |
|---|---|
| метрики CPU/load/RAM/swap/temp/диск/uptime | 6 |
| графики 1ч/24ч без БД | 6 (Ring + Downsample) |
| реестр скриптов, пути, inline, env_file | 3, 7 |
| запуск, живой лог, стоп, таймаут, лимит 10 МБ | 8 |
| история 50/200 | 3 (runs), 8 |
| Docker: список, stats, действия, логи | 9 (логи — SSE-стрим через `ContainerLogs`, добавить в задаче 9 при реализации) |
| пейринг QR, 10 минут, одноразовость, хеш | 10 |
| сессии 30 дней, отзыв | 10 |
| passkey, step-up | 11 |
| WebPush, 410 | 12 |
| systemd, install.sh, Caddyfile | план `2026-12-01-bellhop-frontend.md`, задача 8 |
| HTTP-маршруты API | 5, 9, 10, 11, 13 |
| линтеры и гейты | 4 |
| SPA, PWA, экраны | план `2026-12-01-bellhop-frontend.md` |
