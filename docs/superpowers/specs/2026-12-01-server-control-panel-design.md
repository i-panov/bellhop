# Bellhop — панель управления домашним сервером. Дизайн v1

Дата: 2026-12-01
Статус: согласовано с автором проекта, готово к планированию реализации

## 1. Контекст и цель

Домашний сервер (Raspberry Pi) нужно наблюдать и им нужно управлять с телефона, без SSH:
открыл страницу, увидел температуру и загрузку, нажал кнопку — заранее написанный скрипт
отработал, вывод виден сразу, а по завершении приходит push. Плюс базовое управление
Docker-контейнерами.

Готовые решения закрывают задачу по частям: OliveTin даёт кнопки для команд, Beszel —
метрики, Komodo — Docker для парка машин. Ни одно не даёт единого пульта с метриками,
кнопками-скриптами и Docker в одном интерфейсе, с пейрингом по QR и настройкой без YAML.
Поэтому пишем своё.

Имя проекта — **Bellhop** (коридорный: нажал кнопку — он побежал выполнять). Варианты
Hearth, Sundial, Wharf, Lares, Custos, Panoptes, Kauri, Sova, Volans заняты существующими
проектами, в том числе в этой же нише.

## 2. Объём v1

Входит:

- метрики: загрузка CPU, load average, RAM и swap, температура SoC, заполнение корневого
  диска, uptime; живой график за час из памяти и история за 8 ч / сутки / 7 дней / 30 дней
  из минутных агрегатов в SQLite с ротацией;
- реестр скриптов: файл на хосте или inline-команда, имя, описание, аргументы, окружение,
  рабочий каталог, таймаут, флаги подтверждения, группа, флаг уведомления;
- запуск скрипта одной кнопкой, живой вывод по SSE, отмена, код выхода, длительность,
  история последних запусков с хвостом лога;
- Docker: список контейнеров с группировкой по compose-проекту, статус, health, CPU/RAM,
  start/stop/restart, хвост логов и follow;
- доступ: пейринг по QR, вход по passkey (WebAuthn), step-up для опасных действий,
  сессии по устройствам с отзывом;
- PWA: установка на домашний экран, офлайн-оболочка, WebPush-уведомления о завершении
  скриптов;
- поставка: Go-бинарник под systemd, Caddy впереди, установка одним скриптом.

Не входит в v1: алерты по порогам (температура, диск, RAM, load) и падение контейнеров,
несколько серверов и агенты на них, пользователи и роли, compose-проекты и обновление
образов, расписание запусков (cron), веб-терминал, сетевые метрики, нативное мобильное
приложение (решение отменено в пользу PWA).

## 3. Сценарии и критерии приёмки

1. Установка: `install.sh`, затем `systemctl enable --now bellhop`. В журнале — строка
   с QR (или ссылка для `bellhop pair`).
2. Пейринг: сканирую QR с телефона, открывается `/pair`, обмениваю одноразовый токен на
   сессию, попадаю на дашборд. Токен живёт 10 минут и второй раз не срабатывает.
3. Passkey: после пейринга панель предлагает добавить отпечаток/Face ID; добавление
   по жесту пользователя. Дальше вход на этом устройстве — по биометрии.
4. Дашборд: вижу температуру, CPU, RAM, диск, uptime и график за час; переключаю на
   24 часа; цифры обновляются без перезагрузки.
5. Скрипт: добавляю `/home/ilya/scripts/backup.sh` с именем «Бэкап»; на главной появляется
   кнопка; нажимаю — вижу живой вывод, по завершении код выхода и длительность; запись
   остаётся в истории.
6. Опасный скрипт: `require_confirm` открывает модалку, `dangerous` требует ввести имя
   скрипта руками и свежую биометрию (step-up).
7. Стоп: запускаю долгий скрипт, жму «Стоп» — процесс и его дочерние убиты, статус
   `canceled`.
8. Push: у скрипта включено уведомление — закрываю вкладку, по завершении приходит
   уведомление с кодом выхода; тап открывает `/runs/<id>`.
9. Docker: вижу контейнеры, рестартую один, смотрю логи; при недоступном демоне секция
   Docker показывает ошибку, остальное работает.
10. Отзыв: в настройках отзываю устройство — его cookie и подписка на push перестают
    работать.
11. Офлайн: открываю PWA без сети — вижу оболочку и плашку «нет связи», кнопки неактивны.

## 4. Архитектура

Один Go-процесс и React-SPA, встроенная в бинарник через `go:embed`.

```
телефон ──HTTPS──▶ Caddy (TLS, HSTS) ──HTTP──▶ 127.0.0.1:8080  bellhop
                                                             ├─ /proc, /sys (метрики)
                                                             ├─ docker.sock (Docker API)
                                                             ├─ exec напрямую (скрипты)
                                                             └─ SQLite + runs/*.log
```

Репозиторий:

```
cmd/bellhop/          main, подкоманды serve, pair, version
internal/config/      env-конфиг
internal/httpapi/     роутинг, middleware, SSE, обработчики
internal/metrics/     чтение /proc и /sys, кольцевой буфер, сэмплер
internal/dockerx/     обёртка над Docker SDK
internal/scripts/     реестр, валидация, раннер, стрим вывода
internal/store/       SQLite: миграции, репозитории
internal/auth/        пейринг, passkey, сессии, step-up, rate limit
internal/push/        VAPID, подписки, отправка
web/                  React + TS + Vite, сборка в dist, эмбедится
deploy/               bellhop.service, bellhop.env.example, Caddyfile, install.sh
docs/superpowers/     спеки и планы
```

Решения:

- **Один процесс.** Бэкенд, API и статика — один бинарник, без контейнеров и без `nsenter`:
  сервис живёт в хостовых namespace и запускает скрипты напрямую.
- **SSE вместо WebSocket.** Метрики, вывод скриптов и логи контейнеров — односторонний
  поток; действия — обычные POST. Работает через Caddy, переподключается само.
- **Стек бэкенда.** Go 1.27, стандартный роутер `net/http` (1.22+), без фреймворков.
  Зависимости: `modernc.org/sqlite` (чистый Go, без cgo), официальный Docker SDK,
  `github.com/go-webauthn/webauthn`, `github.com/SherClockHolmes/webpush-go`,
  `github.com/skip2/go-qrcode`.
- **Границы пакетов.** `scripts` не знает про HTTP: на вход структура запуска, на выход
  канал строк; исполнитель за интерфейсом, поэтому раннер тестируется без реального exec.
- **Метрики в памяти.** Кольцевой буфер 24 часа, шаг 5 секунд, 6 серий — меньше мегабайта,
  записей на SD-карту нет.
- **SQLite только для долгого:** реестр скриптов, метаданные запусков, устройства, токены,
  passkey, подписки на push, настройки. Полные логи запусков — файлами в томе.
- **SPA-fallback.** Go отдаёт `index.html` на любой не-`/api` путь, иначе перезагрузка на
  `/scripts/42` или открытие `/runs/<id>` из push даёт 404.
- **Права.** Сервис работает от root. Это осознанно: доступ к `docker.sock` уже равен root,
  а скрипты должны видеть хост так же, как терминал. Отдельный пользователь в группе
  `docker` даёт лишь иллюзию изоляции, но ломает скрипты, которым нужны root-права.
  В README — честное предупреждение и совет не выставлять панель в интернет без TLS
  и passkey.

## 5. Деплой

`deploy/bellhop.service`:

```ini
[Unit]
Description=Bellhop server panel
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
User=root
EnvironmentFile=-/etc/bellhop/bellhop.env
ExecStart=/usr/local/bin/bellhop serve
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
```

`deploy/install.sh`: копирует бинарник в `/usr/local/bin`, создаёт `/etc/bellhop` (0755,
`bellhop.env` 0600) и `/var/lib/bellhop` (0700), ставит unit, делает `daemon-reload`,
печатает следующие шаги. Обновление — замена бинарника и `systemctl restart bellhop`;
версия видна в `/api/health` и в `bellhop version`.

`deploy/Caddyfile`:

```
bellhop.example.com {
    encode zstd gzip
    header {
        Strict-Transport-Security "max-age=31536000; includeSubDomains"
        X-Content-Type-Options "nosniff"
        Referrer-Policy "no-referrer"
        X-Frame-Options "DENY"
    }
    reverse_proxy 127.0.0.1:8080 {
        flush_interval -1
    }
}
```

`flush_interval -1` обязателен: без него Caddy буферизует SSE и логи «залипают».

## 6. Скрипты

Модель:

```
Script: id, name, description, kind(path|inline), path, args[], workdir,
        env{}, env_file, timeout_sec, require_confirm, dangerous, notify,
        group, enabled, created_at
Run:    id, script_id, status(running|success|failed|timeout|canceled),
        exit_code, started_at, finished_at, trigger_device, log_path
```

Валидация: путь абсолютный и лежит внутри `BELLHOP_SCRIPT_ROOTS`, иначе сохранение
отклоняется. Аргументы — массив строк, в shell-строку не склеиваются: инъекции через
аргументы невозможны. Inline-команда — осознанное исключение, в UI помечена как «команда,
а не файл». Секреты — в `env_file` (0600), не в БД; значения маскируются в UI и в логах.

Запуск: `exec.CommandContext` напрямую, с `Setpgid`, чтобы «Стоп» и таймаут убивали всю
группу процессов. Окружение: `PATH`, `HOME`, `LANG` из конфига плюс `env` скрипта;
хост-окружение слепо не наследуется.

Вывод: stdout и stderr сливаются, читаются построчно без ограничения длины строки,
одновременно пишутся в `runs/<id>.log` и раздаются подписчикам SSE. Медленный клиент не
тормозит скрипт: держим кольцо последних 500 строк и догоняем по `Last-Event-ID`. Лимит
лога 10 МБ на запуск, дальше — маркер усечения, процесс продолжается.

Конкурентность: один активный запуск на скрипт (второй клик получает «уже выполняется»),
не больше трёх запусков на панель. Таймаут ставит статус `timeout`, ручная отмена —
`canceled`. `require_confirm` — модалка с именем скрипта; `dangerous` — ввод имени руками
плюс step-up.

История: последние 50 запусков на скрипт и не более 200 всего; лог-файлы сверх лимита
удаляются. В списке: время, длительность, код выхода, устройство и IP инициатора,
раскрываемый хвост лога.

## 7. Мониторинг

| Плитка | Источник | Расчёт |
|---|---|---|
| CPU | `/proc/stat` | дельты jiffies между сэмплами, проценты |
| Load average | `/proc/loadavg` | 1/5/15 как есть |
| RAM | `/proc/meminfo` | used = MemTotal − MemAvailable; swap, если есть |
| Температура | `/sys/class/thermal/thermal_zone*/temp` | зона `cpu-thermal`/`soc-thermal`, деление на 1000; нет зоны — плитка скрыта |
| Диск | `statfs("/")` | заполнение корня |
| Uptime | `/proc/uptime` | как есть |

Сэмплер раз в 5 секунд пишет в кольцевой буфер (живой час) и в таблицу `metric_samples` —
многоуровневые агрегаты по образцу RRD, каждая ступень со своим сроком хранения:

| Ступень | Хранение | Строк | Для чего |
|---|---|---|---|
| 10 с | 6 часов | ~2 160 | живой экран и график за час |
| 1 мин | 7 дней | ~10 080 | 8 часов и сутки |
| 10 мин | 60 дней | ~4 320 | неделя и месяц |
| 1 час | 2 года | ~17 500 | долгая картина |

Итого ~34 тыс. строк на все ступени: единицы мегабайт и ~7 записей в минуту, запись на SD-карту
незаметна. Пустые бакеты не пишутся — пауза в данных остаётся паузой.

API: `GET /api/metrics/now` — снимок; `GET /api/metrics/history?range=1h|8h|24h|7d|30d`.
Диапазон выбирает ступень и бакет, ответ прореживается до 300–500 точек. `1h` при пустой
ступени 10 с досыпается из кольцевого буфера. Ротация: сроки по умолчанию 6 ч / 7 дн / 60 дн / 2 г
(`BELLHOP_METRICS_RETENTION_10S|_1M|_10M|_1H`), чистка при старте и раз в сутки.

## 8. Docker

Через официальный Docker SDK по `unix:///var/run/docker.sock`:

- список всех контейнеров, группировка по метке compose-проекта; статус, health, образ,
  порты, время работы;
- CPU% и память — одним запросом статистики раз в 5 секунд, только для запущенных;
- действия start / stop / restart; stop и restart с подтверждением, таймаут остановки 10 с;
- логи: хвост 200 строк и follow через SSE.

Деградация: недоступный демон не ломает панель — метрики и скрипты работают, секция Docker
показывает «демон недоступен». Разработка ведётся на машине с podman-шимом, поэтому
интеграционные тесты используют фейковый клиент, а не реальный демон.

## 9. Доступ и безопасность

**Пейринг.** Команда `bellhop pair` печатает в терминал ASCII-QR со ссылкой
`<BELLHOP_PUBLIC_URL>/pair#t=<токен>`. При старте сервиса QR в журнал не пишется: журнал
может уезжать в сборщик логов. Токен — 256 бит, TTL 10 минут, одноразовый, в базе только
SHA-256. Фрагмент URL не уходит на сервер и не попадает в access-log Caddy. Обмен токена
на сессию: cookie httpOnly + Secure + SameSite=Lax на 30 дней со скользящим продлением;
в базе — хеш сессии и запись устройства (имя из User-Agent, дата, последний визит).
Маршрут `/pair` открыт без сессии: он её и создаёт.

**Passkey.** `go-webauthn/webauthn`, RP ID — домен из `BELLHOP_PUBLIC_URL`, origin — он же.
После пейринга панель по жесту предлагает зарегистрировать passkey; хранятся credential ID,
публичный ключ, счётчик, transports. Вход — discoverable credentials, без ввода логина.
Каждое устройство регистрирует свой passkey. Там, где WebAuthn недоступен (локальный режим
без домена), остаётся cookie-сессия, и UI об этом предупреждает.

**Step-up.** Опасные действия (`dangerous`-скрипты, отзыв устройств, смена настроек push)
требуют свежей проверки passkey: `POST /api/stepup/begin` → `finish` → окно 5 минут,
привязанное к сессии. Без зарегистрированного passkey step-up невозможен — предлагается
заново спарить устройство.

**Сессии и защита.** 30 дней, отзыв по устройству, отзыв всех. POST требует совпадения
Origin и Host и заголовка `X-Requested-With`; CORS выключен; `/pair` — 5 попыток в минуту
на IP; заголовки `X-Content-Type-Options`, `Referrer-Policy`, `X-Frame-Options` (и CSP в
Caddy). Секреты не пишутся в логи; в логах запусков значения из `env` маскируются.

**Канал.** Только TLS 1.2+ (лучше 1.3) через Caddy, редирект 80→443, HSTS. Своего
шифрования поверх TLS нет: терминатор — своя машина, лишний слой дал бы риск без выгоды.
Шифрование at rest в v1 не делается: ключ лежал бы рядом с данными; вместо этого права
0700/0600, секреты в отдельных файлах и шифрованные бэкапы (age) как следующий шаг.

## 10. Уведомления (WebPush)

VAPID-пара генерируется при первом старте, лежит в `/var/lib/bellhop` (0600). Подписки —
в SQLite, привязаны к устройству и отзываются вместе с ним. Payload шифруется по RFC 8291
(`webpush-go`), push-сервис видит только время и факт доставки.

События в v1 — только скрипты с флагом `notify`: успех, ошибка, таймаут. Текст:
«Бэкап завершён · код 0 · 3м 12с», тап открывает `/runs/<id>`. Ответ `410 Gone` —
удаляем подписку. Пороговые алерты (температура, диск, RAM, падение контейнера) — во
второй итерации, вместе с гистерезисом и антидребезгом.

Ограничения, которые надо написать в README: на iOS push работает только для PWA,
добавленного на домашний экран, и только с iOS 16.4+; разрешение спрашивается по жесту,
а не при загрузке.

## 11. Ошибки и наблюдаемость

API отвечает `{code, message, detail}`; UI показывает тост и «повторить». SSE
переподключается само, для логов используется `Last-Event-ID`. На старте проверяются
доступ к `/proc`, `docker.sock`, валидность конфига и запись в каталог данных: критичное
падает сразу с внятным сообщением, Docker деградирует. Логи — `slog` в JSON в stderr →
journald, секретов в логах нет.

## 12. Тестирование

- Юнит: парсеры `/proc` и `meminfo` на фикстурах, прореживание рядов, валидация путей,
  раннер на фейковом исполнителе (таймаут, отмена, лимит лога, группа процессов),
  SSE-раздача, TTL и одноразовость токенов, окно step-up, очистка подписок по 410.
- Интеграционные: API на `httptest` с временной SQLite и фейковым Docker-клиентом.
- E2E вручную по чек-листу раздела 3; Playwright подключается после стабилизации UI.
- Линтеры — обязательный шлюз, см. раздел 15.

## 13. Конфигурация

```
BELLHOP_LISTEN=127.0.0.1:8080
BELLHOP_PUBLIC_URL=https://bellhop.example.com
BELLHOP_DATA_DIR=/var/lib/bellhop
BELLHOP_SCRIPT_ROOTS=/home/ilya/scripts
BELLHOP_DOCKER_HOST=unix:///var/run/docker.sock
BELLHOP_PAIR_TTL=10m
BELLHOP_SESSION_TTL=720h
BELLHOP_STEPUP_TTL=5m
BELLHOP_RUN_LOG_MAX=10485760
BELLHOP_METRICS_RETENTION_10S=6h
BELLHOP_METRICS_RETENTION_1M=168h
BELLHOP_METRICS_RETENTION_10M=1440h
BELLHOP_METRICS_RETENTION_1H=17520h
BELLHOP_RUN_PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
BELLHOP_RUN_HOME=/root
# доверять X-Forwarded-* можно только потому, что порт панели закрыт снаружи Caddy
BELLHOP_TRUST_PROXY=true
```

## 14. API v1

```
POST   /api/pair                          обмен токена на сессию → {deviceName}
POST   /api/auth/passkey/register/begin   регистрация passkey
POST   /api/auth/passkey/register/finish
POST   /api/auth/login/begin              вход по passkey
POST   /api/auth/login/finish
POST   /api/stepup/begin                  step-up для опасных действий
POST   /api/stepup/finish
GET    /api/session                       текущее устройство → {deviceName}
DELETE /api/session                       выход
GET    /api/health                        версия и состояние подсистем
GET    /api/metrics/now
GET    /api/metrics/history?range=1h|24h
GET    /api/stream/metrics                SSE метрик и статуса Docker
GET    /api/scripts
POST   /api/scripts
PATCH  /api/scripts/{id}
DELETE /api/scripts/{id}
POST   /api/scripts/{id}/run              → {runId}
POST   /api/runs/{id}/cancel
GET    /api/runs?script_id=&limit=
GET    /api/runs/{id}
GET    /api/runs/{id}/log
GET    /api/stream/runs/{id}              SSE вывода
GET    /api/docker/containers
POST   /api/docker/containers/{id}/start|stop|restart
GET    /api/docker/containers/{id}/logs?tail=200
GET    /api/stream/docker/{id}/logs       SSE логов контейнера
GET    /api/devices
DELETE /api/devices/{id}
GET    /api/push/vapid                    публичный VAPID-ключ
POST   /api/push/subscribe
DELETE /api/push/subscribe
```

## 15. Фронтенд

Стек: React 19.2, TypeScript 6.0.2, Vite 8.3.8, TanStack Router 1.x с плагином
`autoCodeSplitting`, Tailwind 4, shadcn/ui (Radix), uPlot для графиков,
`vite-plugin-pwa` 2.0 (injectManifest, `src/sw.ts`), `@simplewebauthn/browser`,
Vitest 4.1 + Testing Library + jsdom.

Маршруты: `/`, `/scripts`, `/scripts/new`, `/scripts/$id`, `/runs/$runId`, `/docker`,
`/docker/$id`, `/settings`, `/pair`. Deep links обязательны: ссылка на запуск из push и
возврат «назад» должны работать, поэтому TanStack Router, а не ручной стейт.
TanStack Query не берём: данные живут в SSE-потоке, кэш-слой с ним спорит; после мутаций
делаем точечный refetch.

PWA: манифест (`display: standalone`, иконки 192/512/maskable, `start_url: /`), precache
оболочки, `/api/*` — только network, SSE service worker не трогает, навигация вне
precache отдаёт `index.html`. Офлайн — оболочка и плашка «нет связи», без имитации работы.

## 16. Качество и линтеры

Настройки берутся из соседнего проекта `fast_chat` (там же обкатаны) с правками под наш
модуль:

- **Biome 2.4.5** (`frontend/biome.json`): формат — табы, двойные кавычки, LF;
  `noExplicitAny`, `noNonNullAssertion`, `noArrayIndexKey`, `useExhaustiveDependencies`,
  `security: error`, `a11y: error`, `noConsole` с разрешением `error`/`warn`,
  `useMaxParams`, лимиты сложности. Игноры под `routeTree.gen.ts`, `node_modules`, `dist`.
- **ESLint 9.39** (`frontend/eslint.config.mjs`): `typescript-eslint` в
  `recommendedTypeChecked` через `projectService`, react, react-hooks, sonarjs на дубли,
  `max-lines` 500, `max-lines-per-function` 200, `max-statements` 65, `complexity` 30;
  для тестов лимиты ослаблены.
- **tsconfig**: `strict`, `noUnusedLocals`, `noUnusedParameters`,
  `noFallthroughCasesInSwitch`, `noUncheckedSideEffectImports`, `verbatimModuleSyntax`,
  `moduleResolution: bundler`, алиасы `@/*`.
- **golangci-lint v2** (`backend/.golangci.yml`): ~90 линтеров, среди них `errcheck`,
  `govet`, `staticcheck`, `gosec`, `err113`, `errorlint`, `exhaustive`, `bodyclose`,
  `noctx`, `contextcheck`, `cyclop` 25, `gocognit` 40, `funlen` 120/70, `maintidx`,
  `nestif`, `varnamelen`, `decorder`, `funcorder`, `grouper`, `godot`, `godoclint`,
  `sloglint`, `testifylint`, `paralleltest`, `nolintlint` с обязательным объяснением;
  форматтеры `gofmt`, `goimports`, `gci` с `prefix(bellhop)`. Исключения — `main.go`
  и `*_test.go`.
- **knip** — мёртвый код, **size-limit** — бюджеты бандла, **`npm audit --omit=dev`** —
  аудит прод-зависимостей.
- **Makefile-гейты**: `make lint` (golangci + biome + eslint), `make test`
  (`go test -race` + vitest), `make dead-code`, `make size`, `make build`.

Правило проекта (в `AGENTS.md`): не коммитить без явного разрешения автора; перед сдачей
`make lint` и `make test` зелёные.

## 17. Вне v1

Пороговые алерты с гистерезисом и антидребезгом, падение контейнеров, несколько серверов
с агентами, роли пользователей, compose-проекты и обновление образов, cron-расписание,
веб-терминал, сетевые метрики, шифрованные бэкапы (age), LUKS-раздел, per-script `run_as`
через sudoers.
