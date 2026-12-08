# P0-доработки бэкенда по итогам ревью — дизайн

Дата: 2026-12-08. Объём: только P0 (вариант A). Полоса: backend (`cmd/`, `internal/**` кроме `internal/webui/`).

## Контекст

Ревью выявило 5 критических багов бэкенда и 1 высокую уязвимость.
Чиним в первую очередь, остальное (P1/P2, фронт, тесты вне P0, распил `scripts.go`) — отдельными спеками.

## Решения (зафиксированы с владельцем)

- Объём: только P0.
- `TrustProxy`: совместимый вариант — дефолт `true` не меняем, деплой не трогаем, верим `X-Forwarded-For` только от loopback + bound карты.
- Тесты: регрессионный тест на каждую из 6 правок.
- Упаковка: три мини-партии по файлам (подход 1).
- Гейты после каждой партии: `make lint && make test && make build` (через `source scripts/dev-env.sh`).
- Коммит только по команде «коммить» (правило AGENTS.md сильнее шага «commit» из скилла).

## Партия 1 «гонки»

### 1а. Race кэша процессов

- Где: `internal/procs/procs.go:149-154` (`Reader.Read` отдаёт тот же слайс `cached`), `internal/httpapi/processes.go:54-55` (`markProcesses` мутирует in-place).
- Дизайн: `Read` возвращает копию (`append([]T(nil), cached...)`); `generation` двигаем только при успехе — заодно не кэшируем `context.Canceled`.
- Почему в источнике, а не в `markProcesses`: защищает всех будущих потребителей `Read`.
- Тест: параллельные `GET /api/processes` под `-race`.

### 1б. Лимитер: bound + spoofing

- Где: `internal/httpapi/auth.go:131-151` (карта растёт мимо `1024`), `383-391` (`clientIP`), `internal/config/config.go:167` (дефолт `TrustProxy: true` — не меняем).
- Дизайн: (1) после `prune()` при переполнении удаляем самые старые записи до ~512; (2) `X-Forwarded-For` учитываем только если `RemoteAddr` — loopback (`127.0.0.0/8`, `::1`), иначе ключ по `RemoteAddr`.
- Тесты: 1100 свежих IP → размер карты ≤1024; спуф `XFF` с не-loopback → лимит по `RemoteAddr`.

### 1в. TOCTOU delete vs start

- Где: `internal/httpapi/scripts.go:299-333` (проверка `activeRun`, потом `DeleteScript` без `runs.mu`), `370-406` (`startRun` под мьютексом).
- Дизайн: последовательность `activeRun → RunLogPaths → DeleteScript` под `runs.mu` (метод реестра `DeleteIfIdle` либо вынос `mu`; выбор на этапе плана, публичный API без нужды не менять).
- Тест: конкурентные delete/start — призраков нет, проигравший получает честную ошибку.

## Партия 2 «жизненный цикл»

### 2а. Висящий stop()

- Где: `cmd/bellhop/serve.go:294-303` (`<-background` без таймаута).
- Дизайн: ожидание через `select` с существующим `shutdownTimeout`; по истечении — лог и дальше к `WaitRuns(drainCtx)`. Поведение фоновых циклов не меняем.
- Тест: `stop()` с зависшим фоном возвращается за `shutdownTimeout`.

### 2б. Флаг «приём остановлен»

- Где: `internal/httpapi/scripts.go:173-181` (`CancelRuns`), `370-406` (`startRun`).
- Дизайн: поле `stopping bool` в реестре под `runs.mu`; `CancelRuns` выставляет первым действием; `startRun` при флаге отвечает существующим `not_active` (новый код не вводим). `MarkStaleRuns` без изменений.
- Тест: после `CancelRuns` новый `startRun` → `not_active`, записей `running` не остаётся.

## Партия 3 «passkey step-up»

- Где: `internal/httpapi/passkey.go:80-114`, `internal/auth/passkey.go:199-260`.
- Дизайн: в `Begin` и `Finish` проверяем `CredentialsByDevice`: `len>0` → требуем `RequireStepUp(sess)`, иначе `403 step_up_required` через `writeError`. Первая регистрация без изменений. Перезатирание challenge не меняем.
- Новый код ошибки не вводим; перевод `step_up_required` и `withStepUp` в UI уже есть.
- Тесты: повторный `register/begin` без step-up → `403`; с `GrantStepUp` → `200`; первая регистрация → как раньше.

## Что не меняем

- Контракты AGENTS.md: имена SSE, коды ошибок, `Deps`, CSRF, cookie, пейринг, health — без изменений.
- Новые коды ошибок, новые ключи конфига, шаги деплоя — не вводим.
- Фронт (`web/`, `internal/webui/`), доки, `env_file`/redact, `Last-Event-ID`, распил `scripts.go` — вне скоупа.

## Тесты и гейты

Шесть регрессионных тестов (см. выше). После каждой партии: `source scripts/dev-env.sh && make lint && make test && make build`.
