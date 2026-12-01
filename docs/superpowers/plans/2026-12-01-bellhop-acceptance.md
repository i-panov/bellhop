# Bellhop v1 — приёмка

Дата: 2026-12-01
Спека: [`2026-12-01-server-control-panel-design.md`](../specs/2026-12-01-server-control-panel-design.md), §3 (11 критериев).

Статус: автоматические гейты зелёные, код v1 закрыт. Ручная проверка на реальном
Pi и телефоне ещё не проводилась — всё, что требует браузера, телефона или
Docker-демона, помечено ⏳ и вынесено в раздел «Ручная проверка на Pi».

Обозначения:

- ✅ **авто** — покрыто автоматическим тестом или гейтом; в скобках — команда
  или имя теста.
- ✅ **вручную** — проверено руками (на момент составления таких пунктов нет).
- ⏳ **ждёт** — требует ручной проверки; в примечании — почему (браузер,
  телефон, живой демон) или какой известный разрыв мешает.

## Гейты (прогон 2026-12-01, после финального ревью)

```
$ source scripts/dev-env.sh
$ make build && make lint && make test
Checked 75 files in 82ms. No fixes applied.
.../golangci-lint run ./...
0 issues.
ok  	bellhop/cmd/bellhop	1.346s
ok  	bellhop/internal/auth	1.543s
ok  	bellhop/internal/config	1.027s
ok  	bellhop/internal/dockerx	1.040s
?   	bellhop/internal/errs	[no test files]
ok  	bellhop/internal/httpapi	2.253s
ok  	bellhop/internal/metrics	1.075s
ok  	bellhop/internal/push	1.321s
ok  	bellhop/internal/scripts	2.040s
ok  	bellhop/internal/store	1.995s
ok  	bellhop/internal/version	1.020s
ok  	bellhop/internal/webui	1.053s

 Test Files  24 passed (24)
      Tests  123 passed (123)
```

Итоговый код выхода цепочки — 0; `make lint` — `0 issues.`

```
$ cd web && npm run deadcode && npm run size
# knip: пусто, exit 0
  ../internal/webui/dist/assets/*.js    Size limit: 170 kB   Size: 149.27 kB brotlied
  ../internal/webui/dist/assets/*.css   Size limit:  30 kB   Size:   5.27 kB brotlied
```

Смоук настоящего бинарника (временный `BELLHOP_DATA_DIR`, `BELLHOP_PUBLIC_URL=https://x.test`,
`BELLHOP_LISTEN=127.0.0.1:18101`):

```
INFO bellhop dev+none listening on 127.0.0.1:18101; pair with: bellhop pair

$ curl -fsS .../api/health
{"status":"ok","version":"dev+none","subsystems":{"docker":"unavailable","push":"ok","passkey":"ok"}}

$ curl .../api/metrics/now                          # без cookie
401

$ curl -X POST .../api/pair -d '{"token":"x"}'      # без X-Requested-With
403 {"code":"forbidden","message":"request rejected"}

$ ./bin/bellhop serve                               # второй процесс, тот же DATA_DIR
bellhop: another bellhop instance is running

$ ./bin/bellhop pair
https://x.test/pair#t=r3zl…tUI

$ curl -X POST .../api/pair -H 'X-Requested-With: bellhop' -d '{"token":"…"}'
200 {"deviceName":"curl/8.5.0"}

$ kill <pid>
INFO bellhop stopped version=dev+none
```

`version` = `dev+none`: в каталоге нет git-репозитория, `-ldflags` нечего
подставить. Docker в песочнице недоступен, поэтому `docker: "unavailable"` —
это корректная деградация, а не ошибка. Второй `serve` завершается по
блокировке; повторный обмен уже использованного токена даёт `401`.

## Критерии §3

### 1. Установка

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 1.1 | `install.sh` ставит бинарник, `/etc/bellhop`, `/var/lib/bellhop`, unit; `systemctl enable --now bellhop` поднимает сервис | ⏳ | Автотестов на `install.sh` нет (скрипт меняет систему). Шаги — «Ручная проверка», п. 1–3. |
| 1.2 | `/api/health` отдаёт версию и `subsystems`; `bellhop version` работает | ✅ авто | `TestHealthReturnsVersion`, `TestHealthReportsSubsystems`, `TestHealthSubsystemStatuses` (httpapi); `TestNewAppServesHealth` (cmd/bellhop); `TestRunVersion`; смоук — `{"status":"ok","version":"dev+none","subsystems":{...}}`. |
| 1.3 | В журнале есть строка для пейринга | ✅ авто | `runServe` логирует «bellhop … listening on …; pair with: bellhop pair» (см. смоук). QR в журнал **не** пишется осознанно (§9 спеки), его печатает `bellhop pair`. |
| 1.4 | Второй `serve` на том же `BELLHOP_DATA_DIR` не стартует | ✅ авто | `TestNewAppRejectsSecondInstance` (cmd/bellhop); смоук — `bellhop: another bellhop instance is running`. |

### 2. Пейринг

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 2.1 | Токен живёт `BELLHOP_PAIR_TTL` (10 мин) и одноразовый | ✅ авто | `TestPairTokenIsSingleUse`, `TestExpiredPairTokenRejected`, `TestNewPairTokenFormat` (auth); `TestPairRejectsInvalidToken` (httpapi). |
| 2.2 | Обмен токена на сессию ставит cookie и ведёт на дашборд | ✅ авто | `TestPairSetsSessionCookie` (httpapi); `TestExchangeNamesDevice` (auth); `pair.test.tsx` — «exchanges the hash token, confirms the session and navigates home», «does not post twice on a double submit». |
| 2.3 | `/pair` ограничен по попыткам | ✅ авто | `TestPairRateLimited`, `TestPairUsesForwardedForWhenTrusted`. |
| 2.4 | Сканирование QR телефоном и переход на дашборд в живом браузере | ⏳ | Нужен телефон + домен с TLS. «Ручная проверка», п. 5. |
| 2.5 | Изменяющие запросы защищены CSRF-контрактом | ✅ авто | `TestMutationCSRFContract`, `TestReadRequestsIgnoreCSRFContract` (httpapi); заголовок ставится централизованно в `web/src/api/client.ts`; смоук — POST без `X-Requested-With` даёт `403 forbidden`. |

### 3. Passkey

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 3.1 | Регистрация passkey на устройстве (begin → authenticator → finish) | ✅ авто (сервер + UI) | `TestPasskeyRegistrationStoresCredential`, `TestPasskeyRegistrationIsSingleUse` (auth); `TestPasskeyRegisterRoutes` (httpapi); `settings.test.tsx` — «registers a passkey with begin and finish envelopes». Сама церемония с отпечатком — ⏳, п. 7. |
| 3.2 | Вход по passkey выдаёт сессию | ✅ авто (API) | `TestPasskeyLoginIssuesSession` (auth), `TestPasskeyLoginSetsSessionCookie`, `TestPasskeyLoginRateLimited` (httpapi). |
| 3.3 | Панель **предлагает** добавить passkey сразу после пейринга | ✅ авто | `pair-passkey.test.tsx` — «registers a passkey and then continues to the app», «skips registration when the user chooses Позже». Живая церемония с отпечатком — ⏳, п. 7. |
| 3.4 | Повторный вход на устройстве — по биометрии на `/login` | ✅ авто | `login.test.tsx` — «authenticates and navigates to the redirect target», «shows «Не удалось войти» for login_failed», «offers QR pairing when passkeys are unavailable»; `TestPasskeyLoginSetsSessionCookie`, `TestPasskeyLoginRateLimited` (httpapi); `TestPasskeyLoginIssuesSession` (auth). Истёкшая сессия ведёт на `/login`. |

### 4. Дашборд

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 4.1 | Плитки температуры, CPU, RAM, диска, uptime и график за час | ✅ авто | `index.test.tsx` — «renders tiles from the latest snapshot and formats their values»; `TestMetricsNowReturnsLastSnapshot`, `TestMetricsHistoryRangesFromStore`, `TestMetricsHistoryShortFallsBackToRing` (httpapi). |
| 4.2 | Переключение диапазона (1ч → 24ч и т. д.) перерисовывает график | ✅ авто | `index.test.tsx` — «refetches history when the range changes and updates both charts»; `useMetrics.test.tsx` — «loads history and the latest snapshot and refetches on range change». |
| 4.3 | Цифры обновляются без перезагрузки (SSE) | ✅ авто | `TestMetricsStreamSendsCurrentAndBrokerEvents`, `TestSamplePublishesMetricsEvent`; `useMetrics.test.tsx` — «updates latest over SSE and appends live points only for the 1h range». |
| 4.4 | Реальные значения на Pi (температура SoC, диск, swap) | ⏳ | Зависит от железа; «Ручная проверка», п. 6. |
| 4.5 | API метрик и SSE-поток требуют сессии | ✅ авто | `TestMetricsRoutesRequireSession` — `401 unauthorized` на `/api/metrics/now`, `/api/metrics/history`, `/api/stream/metrics`; смоук — метрики без cookie дают 401. |

### 5. Скрипт

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 5.1 | Создание скрипта (файл или inline) с валидацией пути | ✅ авто | `TestScriptCRUD`, `TestScriptCreateValidates` (httpapi); `TestRegistryValidatePath`, `TestRegistryValidateInline` (scripts); `scripts/new.test.tsx` — «validates the name, the absolute path and the inline command». |
| 5.2 | Запуск, живой вывод, код выхода и длительность | ✅ авто | `TestScriptRunPublishesDone`, `TestRunStreamReplaysFinishedLog`, `TestRunnerRunStreamsOutput`, `TestRunnerRunFailedExit`; `run.test.tsx` — «appends streamed lines, offers Стоп, and shows the done status». |
| 5.3 | Запись остаётся в истории (хвост лога, лимиты 50/200) | ✅ авто | `TestRunsListFiltersAndClampsLimit`, `TestRunLogDownload` (httpapi); `TestPruneRunsPerScript`, `TestPruneRunsTotal` (store); `scripts/detail.test.tsx` — «prefills the form, loads runs and renders statuses». |
| 5.4 | Настоящий `/home/ilya/scripts/backup.sh` отрабатывает с телефона | ⏳ | Нужен живой сервер; «Ручная проверка», п. 8–9. |
| 5.5 | Дочерний процесс не наследует окружение панели | ✅ авто | `TestShellExecutorInlineCleanEnvironment`, `TestShellExecutorEnvFile` (scripts); белый список `PATH`/`HOME`/`LANG`/`TZ` + `env_file` в `exec.go`. |
| 5.6 | Секреты из `env_file` маскируются в логе и SSE | ✅ авто | `TestRunnerRedactsEnvFileValues` (scripts); `redact_test.go` — `TestRedactorMasksLongValues`, `TestRedactorSkipsShortValues`, `TestRedactorPrefersLongestValue`, `TestNewEnvFileRedactor`. |
| 5.7 | Строка вывода длиннее 8 MiB обрезается, а не роняет запуск | ✅ авто | `TestRunnerTruncatesOversizedLine`, `TestRunnerAcceptsTwoMiBLine`, `TestRunnerTruncatesLineAboveDefaultLimit`; маркер `… (truncated)`, запуск продолжается. |

### 6. Опасный скрипт

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 6.1 | `require_confirm` открывает модалку | ✅ авто | `scripts/list.test.tsx` — «does not POST until requireConfirm is confirmed» (диалог есть, POST только после подтверждения). |
| 6.2 | `dangerous` требует ввести имя скрипта руками | ✅ авто | `scripts/list.test.tsx` — «requires the exact name before a dangerous run». |
| 6.3 | `dangerous` требует свежий passkey-ассерт (step-up) на сервере | ✅ авто | `TestDangerousRunRequiresStepUp` (403 `step_up_required`, затем 202), `TestStepUpRoutes`, `TestStepUpNeedsPasskey` (httpapi); `TestStepUpRequiresFreshAssertion` (auth). |
| 6.4 | UI проходит step-up для запуска `dangerous` и повторяет ровно один раз | ✅ авто | `scripts/dangerous.test.tsx` — «performs step-up on 403 and retries the run exactly once», «shows the passkey hint when no passkey is available», «never calls step-up for a normal script»; бэкенд — `TestDangerousRunRequiresStepUp`. |
| 6.5 | Сохранение скрипта с `dangerous: true` требует step-up (бэкенд) | ✅ авто | `TestDangerousScriptCreateRequiresStepUp`, `TestDangerousScriptPatchRequiresStepUp` (httpapi) — 403 без ассерта, 201/200 после; правка уже опасного скрипта требует step-up даже при выключении флага. |
| 6.6 | Форма сохранения в UI проходит step-up | ✅ авто | `scripts/detail.test.tsx` — «retries the save after a successful step-up», «shows the passkey hint when saving needs step-up without a passkey»; создание идёт через тот же `withStepUp` в `scripts/new.tsx`. |

### 7. Стоп

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 7.1 | «Стоп» переводит запуск в `canceled` | ✅ авто | `TestRunnerRunCanceled`, `TestRunnerCancelClosesPipe` (scripts); `TestScriptRunAlreadyRunningAndCancel`, `TestRunCancelPending`, `TestRunCancelNotActive` (httpapi); `run.test.tsx` — «cancels a running script». |
| 7.2 | Таймаут даёт `timeout`, а не зависание | ✅ авто | `TestRunnerRunTimeout`. |
| 7.3 | Убивается вся группа процессов, а не только родитель | ✅ авто (вызов) | `exec.go`: `SysProcAttr{Setpgid: true}` + `syscall.Kill(-pid, SIGKILL)`; `TestRunnerRunCanceled` проверяет вызов `Kill`. |
| 7.4 | После «Стоп» на хосте не остаётся дочерних процессов | ⏳ | Проверяется глазами в `ps`; «Ручная проверка», п. 10. |

### 8. Push

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 8.1 | Подписка сохраняется, payload имеет нужную форму | ✅ авто | `TestPushSubscribeStoresSubscription`, `TestPushUnsubscribeIsIdempotent` (httpapi); `TestSubscribeUpsertsByEndpoint`, `TestPayloadJSONShape` (`{"title","body","url"}`), `TestNotifyDeliversEncryptedPayload`, `TestNotifyPrunesGoneSubscription` (push). |
| 8.2 | Уведомление о завершении скрипта с `notify` (код выхода, длительность) | ✅ авто | `TestRunNotificationQueued`, `TestRunNotificationFailureTitle`, `TestRunNotificationSkippedWithoutPush`, `TestFormatRunDuration` (httpapi). |
| 8.3 | Service worker показывает уведомление, тап ведёт на `/runs/<id>` | ✅ авто | `sw-helpers.test.ts` — «fills push payload defaults for missing fields», «reads the notification target and clamps foreign origins», «keeps the run tag…»; `usePush.test.ts`. |
| 8.4 | Реальная доставка на телефон (в т. ч. iOS 16.4+, PWA на домашнем экране) | ⏳ | Нужен телефон и разрешение на уведомления; «Ручная проверка», п. 12. |

### 9. Docker

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 9.1 | Список контейнеров с группировкой, статусом, health, CPU/RAM | ✅ авто | `TestDockerContainersList`, `TestDockerContainersEmptyIsArray` (httpapi); `TestContainersFormatsSortsAndCollectsStats`, `TestCPUPercentGuards`, `TestMemoryUsageFallbacks` (dockerx); `docker/list.test.tsx` — «groups containers by project and shows state, resources and ports». |
| 9.2 | Действия start/stop/restart, stop после подтверждения | ✅ авто | `TestDockerActions`, `TestDockerActionUnknown`, `TestDockerActionFailure` (httpapi); `TestActionRunsSDK`, `TestActionDaemonError` (dockerx); `docker/list.test.tsx` — «POSTs the stop action only after confirmation». |
| 9.3 | Логи: хвост и follow по SSE | ✅ авто | `TestDockerLogsText`, `TestDockerLogsTailClamped`, `TestDockerLogsSnapshot`, `TestDockerLogsStream` (httpapi); `TestLogsDemuxesNonTTY`, `TestLogsPassesTTYThrough` (dockerx); `docker/detail.test.tsx` — «renders the initial tail and appends SSE lines». |
| 9.4 | Недоступный демон → 503 в секции Docker, остальное работает | ✅ авто | `TestDockerUnavailable`, `TestDockerListFailureIsUnavailable`, `TestDockerRoutesRequireSession` (httpapi); `docker/list.test.tsx` — «shows the docker-unavailable card on 503 and retries». |
| 9.5 | Работа с настоящим демоном на Pi | ⏳ | `TestLiveDaemon` под тегом `docker` + `BELLHOP_TEST_DOCKER=1`; «Ручная проверка», п. 14–15. |

### 10. Устройства и отзыв

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 10.1 | Список устройств, отметка текущего | ✅ авто | `TestDevicesList` (httpapi); `settings.test.tsx` — «renders devices, marks the current one and revokes with DELETE», «uses the backend self flag to skip step-up, not the device name». |
| 10.2 | Отзыв устройства: сессии и push-подписки умирают | ✅ авто | `TestRevokeDevice`, `TestDeviceRevokeRequiresStepUp` (httpapi); `TestAuthenticateRejectsRevokedDevice` (auth); `store.RevokeDevice` в одной транзакции удаляет `sessions`, `webauthn_credentials`, `push_subscriptions`. UI: «performs step-up on 403 and retries the revoke exactly once». |
| 10.3 | Два устройства видят один и тот же запуск | ⏳ | Запуски не привязаны к устройству (`/api/runs` без фильтра по device), отдельного теста на две сессии нет. «Ручная проверка», п. 16. |

### 11. Офлайн

| # | Проверка | Статус | Доказательство |
|---|---|---|---|
| 11.1 | Оболочка PWA открывается без сети, видна плашка «нет связи» | ✅ авто | `OfflineBanner.test.tsx`, `pwa.test.ts`, `index.test.tsx` — «shows the offline badge when connectivity flips»; `sw-helpers.test.ts` — «treats only navigate mode as an app shell request», «never caches api responses or page urls». |
| 11.2 | Кнопки в офлайне неактивны | ✅ авто | `offline-actions.test.tsx` — «disables script run/delete offline and enables them again online», «disables script form save offline», «disables the run stop button offline», «disables docker actions offline», «disables settings mutations offline». |
| 11.3 | Скрытая вкладка закрывает SSE и догоняет по возвращении | ✅ авто | `useSSE.test.tsx` — «closes after the hidden debounce and reconnects with catch-up on return», «closes immediately on pagehide and reconnects on pageshow», «does not close or refetch on a quick hide/show within the debounce». |
| 11.4 | Офлайн на реальном телефоне (авиарежим) | ⏳ | Нужен установленный PWA; «Ручная проверка», п. 13. |

## Расхождения со спекой

После финального ревью закрыты: авторизация метрик и SSE, CSRF-контракт,
step-up запуска и сохранения `dangerous` в UI, экран входа по passkey и
предложение passkey после пейринга, изоляция окружения скриптов, неактивные
кнопки в офлайне. Осталось:

| § | Что в спеке | Что в коде | Оценка |
|---|---|---|---|
| 3.5 | «На главной появляется кнопка» скрипта | Главная — метрики и последние запуски; кнопки — в разделе «Скрипты» (`/scripts`) | Мелкое UX-расхождение |
| 3.1 | В журнале строка с QR | В журнале «pair with: bellhop pair»; QR печатает `bellhop pair` | Соответствует §9 (`QR в журнал не пишется`) — спека сама себе противоречит, код следует §9 |

## Ручная проверка на Pi

Выполнять по порядку на реальном сервере с доменом и TLS. Всё, что ниже,
покрывает пункты ⏳ из таблиц.

**Подготовка (один раз)**

1. Сборка и установка:

   ```bash
   make build
   sudo deploy/install.sh
   sudo nano /etc/bellhop/bellhop.env    # BELLHOP_PUBLIC_URL=https://<домен>, BELLHOP_SCRIPT_ROOTS=/home/ilya/scripts
   sudo systemctl enable --now bellhop
   sudo systemctl status bellhop --no-pager
   journalctl -u bellhop -n 30 --no-pager
   ```

   Ожидаемо: `listening on 127.0.0.1:8080; pair with: bellhop pair`; в журнале
   нет QR и токена.

2. Caddy:

   ```bash
   sudo cp deploy/Caddyfile /etc/caddy/Caddyfile
   sudo nano /etc/caddy/Caddyfile
   sudo caddy validate --config /etc/caddy/Caddyfile
   sudo systemctl reload caddy
   curl -fsS https://<домен>/api/health
   ss -ltnp | grep 8080          # только 127.0.0.1:8080
   ```

3. Проверить, что снаружи закрыт `http://<IP>:8080` (должен быть отказ), а
   HTTPS-домен открывается.

**Пейринг и passkey**

4. Создать токен и QR:

   ```bash
   sudo sh -c 'set -a; . /etc/bellhop/bellhop.env; set +a; exec bellhop pair'
   ```

5. Отсканировать QR телефоном → `/pair` → предложение passkey → дашборд.
   **(п. 2.4)**
   Затем повторить `bellhop pair` и открыть ссылку **второй раз** (или нажать
   «назад» и обновить `/pair`): должно быть `pair_failed` — токен одноразовый.
   Если токен не успели использовать за 10 минут — тоже `pair_failed`.

6. Убедиться, что дашборд показывает плитки и график, переключить 1ч → 24ч.
   **(п. 4.4)** Температура должна быть непустой (на Pi зона `cpu-thermal`
   есть); если плитки температуры нет — зона не найдена, это ожидаемо.

7. Сразу после пейринга панель предлагает passkey → «Добавить» → отпечаток/
   Face ID (или «Позже» и позже в «Настройках»). Затем проверить вход:
   удалить cookie сайта, открыть `/` — редирект на `/login`, вход по
   биометрии возвращает на дашборд. Без passkey `/login` предлагает QR.
   **(п. 3.1, 3.3, 3.4)**

**Скрипты**

8. «Скрипты» → «Новый»: файл `/home/ilya/scripts/backup.sh`, имя «Бэкап»,
   группа «Обслуживание», включить `notify`. **(п. 5.4)**

9. Запустить «Бэкап»: виден живой вывод, по завершении — код выхода и
   длительность, запись в истории и в «Последних запусках» на главной.
   **(п. 5.4)**

10. Долгий скрипт (inline `sh -c 'sleep 300 & wait'`) → «Стоп»: статус
    `canceled`, в `ps` не осталось ни `sleep 300`, ни `sh`. **(п. 7.4)**

11. Опасный скрипт (`dangerous: true`): модалка просит имя, после ввода —
    церемония passkey, затем запуск стартует (ровно один повтор). Отдельно
    проверить сохранение: создать и отредактировать скрипт с `dangerous: true`
    (включить и выключить флаг) — оба сохранения спрашивают биометрию и
    проходят. **(п. 6.4, 6.5, 6.6)**

**Push и офлайн**

12. «Настройки» → включить уведомления (разрешение спросится по жесту).
    Закрыть вкладку, запустить «Бэкап» с другого устройства/экрана —
    уведомление приходит с кодом выхода; тап открывает `/runs/<id>`.
    На iOS: только PWA с домашнего экрана, iOS 16.4+. **(п. 8.4)**

13. Установить PWA на домашний экран, включить авиарежим, открыть иконку:
    оболочка и плашка «Нет сети — данные могут быть неактуальны»; кнопки
    запуска/сохранения/удаления, Docker и настройки неактивны. **(п. 11.2,
    11.4)**

**Docker и устройства**

14. Docker-демон запущен: в разделе Docker видны контейнеры, рестарт одного
    проходит, логи идут потоком. Остановить демон (`sudo systemctl stop
    docker`) — секция показывает ошибку, метрики и скрипты работают;
    вернуть демон. **(п. 9.5)**

15. При наличии живого демона прогнать интеграционный тест:

    ```bash
    sudo BELLHOP_TEST_DOCKER=1 go test -tags docker ./internal/dockerx -run TestLiveDaemon -v
    ```

16. Два устройства: спарить второй телефон/браузер, открыть один и тот же
    запуск на обоих — содержимое совпадает. В «Настройках» на первом
    устройстве отозвать второе (потребуется step-up): второй телефон
    выкидывает на `/login` (passkey отозванного устройства удалён, остаётся
    QR-пейринг), его push-уведомления больше не приходят. **(п. 10.3)**

17. Диагностика и защита:

    ```bash
    curl -fsS https://<домен>/api/health     # subsystems: docker/push/passkey
    sudo sh -c 'set -a; . /etc/bellhop/bellhop.env; set +a; exec bellhop serve'
    # ожидаемо: bellhop: another bellhop instance is running
    curl -s -o /dev/null -w '%{http_code}\n' -X POST https://<домен>/api/pair \
         -H 'Content-Type: application/json' -d '{"token":"x"}'
    # ожидаемо: 403 — без X-Requested-With
    curl -s -o /dev/null -w '%{http_code}\n' https://<домен>/api/metrics/now
    # ожидаемо: 401 — без cookie сессии
    ```

    **(п. 1.4, 2.5, 4.5)**

18. После прогона — `journalctl -u bellhop --since '-30 min' --no-pager`:
    нет паник, нет токенов/секретов в строках, только `INFO http ...`.

## Итог: что осталось вручную

| Пункт | Почему |
|---|---|
| 1.1 установка и systemd | меняет систему, автотестов нет |
| 2.4 сканирование QR | телефон + TLS-домен |
| 3.1/3.4 живая церемония passkey | WebAuthn в тестах замокан, нужен authenticator |
| 4.4 реальные метрики Pi | железо |
| 5.4 живой backup-скрипт | живой сервер |
| 7.4 смерть дочерних процессов | проверяется глазами в `ps` |
| 8.4 доставка push на телефон | телефон, разрешение, iOS-ограничения |
| 9.5 живой Docker-демон | `TestLiveDaemon` под тегом `docker` |
| 10.3 два устройства видят один запуск | нет автотеста на две сессии |
| 11.4 офлайн на устройстве | установленный PWA + авиарежим |
