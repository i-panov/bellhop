package httpapi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bellhop/internal/auth"
	"bellhop/internal/config"
	"bellhop/internal/metrics"
	"bellhop/internal/scripts"
	"bellhop/internal/store/storetest"
)

// subscribeLive подписывается на тему events и снимает подписку при
// завершении теста.
func subscribeLive(t *testing.T, srv *Server) <-chan Event {
	t.Helper()

	events, unsubscribe := srv.deps.Broker.SubscribeTopic(topicEvents)
	t.Cleanup(unsubscribe)

	return events
}

// nextEvent ждёт событие с заданным именем и падает по таймауту.
func nextEvent(t *testing.T, events <-chan Event, name string) Event {
	t.Helper()

	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("event stream closed")
		}
		if ev.Name != name {
			t.Fatalf("event name = %q, want %q (data %s)", ev.Name, name, eventDataJSON(t, ev))
		}

		return ev
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for %q event", name)
	}

	return Event{}
}

// noEvent проверяет, что в канале нет лишнего события: публикация из
// обработчика синхронная, поэтому буфер уже содержит всё, что он отправил.
func noEvent(t *testing.T, events <-chan Event) {
	t.Helper()

	select {
	case ev := <-events:
		t.Fatalf("unexpected extra event %q: %s", ev.Name, eventDataJSON(t, ev))
	default:
	}
}

// eventDataJSON сериализует данные события для сравнения с эталоном.
func eventDataJSON(t *testing.T, ev Event) string {
	t.Helper()

	raw, err := json.Marshal(ev.Data)
	if err != nil {
		t.Fatalf("marshal event data: %v", err)
	}

	return string(raw)
}

// activeRunsBody разбирает ответ GET /api/runs/active.
func activeRunsBody(t *testing.T, srv *Server) ([]activeRunBody, string) {
	t.Helper()

	rec := doScriptRequest(t, srv.Handler(), http.MethodGet, "/api/runs/active", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/active status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var runs []activeRunBody
	if err := json.Unmarshal(rec.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode active runs %q: %v", rec.Body, err)
	}

	return runs, strings.TrimSpace(rec.Body.String())
}

func TestLiveEventsRequireSession(t *testing.T) {
	t.Parallel()

	srv, _, _ := newScriptServer(t, &fakeExecutor{})
	for _, path := range []string{"/api/stream/events", "/api/runs/active"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		assertErrorCode(t, rec, http.StatusUnauthorized, "unauthorized")
	}
}

func TestEventsStreamDeliversToTwoSubscribers(t *testing.T) {
	t.Parallel()

	srv, _, _, scriptsDir := newScriptServerWithDir(t, &fakeExecutor{}, scripts.Config{})
	file := writeScriptFile(t, scriptsDir, "sync.sh")
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	firstReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/stream/events", http.NoBody)
	if err != nil {
		t.Fatalf("new first request: %v", err)
	}
	firstReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	firstResp, err := ts.Client().Do(firstReq)
	if err != nil {
		t.Fatalf("open first stream: %v", err)
	}
	defer firstResp.Body.Close()
	first := bufio.NewScanner(firstResp.Body)
	if got := readBlock(t, first); !slices.Equal(got, []string{"retry: 3000", ": connected"}) {
		t.Fatalf("first prelude = %q, want retry/connected", got)
	}

	secondReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/stream/events", http.NoBody)
	if err != nil {
		t.Fatalf("new second request: %v", err)
	}
	secondReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	secondResp, err := ts.Client().Do(secondReq)
	if err != nil {
		t.Fatalf("open second stream: %v", err)
	}
	defer secondResp.Body.Close()
	second := bufio.NewScanner(secondResp.Body)
	if got := readBlock(t, second); !slices.Equal(got, []string{"retry: 3000", ": connected"}) {
		t.Fatalf("second prelude = %q, want retry/connected", got)
	}

	created := doScriptRequest(t, srv.Handler(), http.MethodPost, "/api/scripts",
		fmt.Sprintf(`{"name":"Синхронизация","kind":"path","path":%q,"enabled":true}`, file))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body)
	}
	script := decodeScriptBody[scripts.Script](t, created)
	want := []string{
		"event: " + eventScriptChanged,
		fmt.Sprintf(`data: {"id":%d,"action":"created"}`, script.ID),
	}
	for name, scanner := range map[string]*bufio.Scanner{"first": first, "second": second} {
		if got := readBlock(t, scanner); !slices.Equal(got, want) {
			t.Errorf("%s subscriber block = %q, want %q", name, got, want)
		}
	}
}

func TestActiveRunsReflectsRunningRun(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	srv, st, _ := newScriptServer(t, &fakeExecutor{gate: gate})
	script := seedScript(t, srv, st, "Бэкап")
	events := subscribeLive(t, srv)

	runID := runScript(t, srv, script.ID)
	started := nextEvent(t, events, eventRun)
	wantStarted := fmt.Sprintf(`{"action":"started","runId":%d,"scriptId":%d,"scriptName":"Бэкап"}`, runID, script.ID)
	if got := eventDataJSON(t, started); got != wantStarted {
		t.Errorf("started payload = %s, want %s", got, wantStarted)
	}
	noEvent(t, events)

	runs, raw := activeRunsBody(t, srv)
	if len(runs) != 1 {
		t.Fatalf("active runs = %d (%s), want exactly one", len(runs), raw)
	}
	active := runs[0]
	if active.ScriptID != script.ID || active.RunID != runID || active.ScriptName != "Бэкап" {
		t.Errorf("active run = %+v, want script %d run %d Бэкап", active, script.ID, runID)
	}
	if active.StartedAt.IsZero() {
		t.Error("active run has zero startedAt")
	}

	close(gate)
	waitRunTerminal(t, st, runID)
	waitRunFree(t, srv, script.ID)

	finished := nextEvent(t, events, eventRun)
	wantFinished := fmt.Sprintf(
		`{"action":"finished","runId":%d,"scriptId":%d,"scriptName":"Бэкап","status":"success","exitCode":0}`,
		runID, script.ID)
	if got := eventDataJSON(t, finished); got != wantFinished {
		t.Errorf("finished payload = %s, want %s", got, wantFinished)
	}

	if _, raw := activeRunsBody(t, srv); raw != "[]" {
		t.Errorf("active runs after finish = %s, want []", raw)
	}
}

func TestActiveRunsEmptyAfterCancel(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	srv, st, _ := newScriptServer(t, &fakeExecutor{gate: gate})
	script := seedScript(t, srv, st, "Бэкап")
	events := subscribeLive(t, srv)

	runID := runScript(t, srv, script.ID)
	nextEvent(t, events, eventRun)

	cancelPath := fmt.Sprintf("/api/runs/%d/cancel", runID)
	rec := doScriptRequest(t, srv.Handler(), http.MethodPost, cancelPath, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("cancel status = %d, want 204: %s", rec.Code, rec.Body)
	}

	finished := nextEvent(t, events, eventRun)
	wantFinished := fmt.Sprintf(
		`{"action":"finished","runId":%d,"scriptId":%d,"scriptName":"Бэкап","status":"canceled","exitCode":0}`,
		runID, script.ID)
	if got := eventDataJSON(t, finished); got != wantFinished {
		t.Errorf("canceled payload = %s, want %s", got, wantFinished)
	}

	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusCanceled {
		t.Errorf("stored status = %q, want canceled", run.Status)
	}
	if _, raw := activeRunsBody(t, srv); raw != "[]" {
		t.Errorf("active runs after cancel = %s, want []", raw)
	}
}

func TestRunPanicPublishesFinishedEvent(t *testing.T) {
	t.Parallel()

	srv, st, _ := newScriptServer(t, &fakeExecutor{panics: true})
	script := seedScript(t, srv, st, "Паника")
	events := subscribeLive(t, srv)

	runID := runScript(t, srv, script.ID)
	nextEvent(t, events, eventRun)
	finished := nextEvent(t, events, eventRun)
	wantFinished := fmt.Sprintf(
		`{"action":"finished","runId":%d,"scriptId":%d,"scriptName":"Паника","status":"failed","exitCode":-1}`,
		runID, script.ID)
	if got := eventDataJSON(t, finished); got != wantFinished {
		t.Errorf("panic payload = %s, want %s", got, wantFinished)
	}
	waitRunFree(t, srv, script.ID)

	if _, raw := activeRunsBody(t, srv); raw != "[]" {
		t.Errorf("active runs after panic = %s, want []", raw)
	}
}

func TestScriptChangedEvents(t *testing.T) {
	t.Parallel()

	srv, _, _, scriptsDir := newScriptServerWithDir(t, &fakeExecutor{}, scripts.Config{})
	file := writeScriptFile(t, scriptsDir, "backup-event.sh")
	events := subscribeLive(t, srv)

	created := doScriptRequest(t, srv.Handler(), http.MethodPost, "/api/scripts",
		fmt.Sprintf(`{"name":"Бэкап","kind":"path","path":%q,"enabled":true}`, file))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body)
	}
	script := decodeScriptBody[scripts.Script](t, created)
	wantCreated := fmt.Sprintf(`{"id":%d,"action":"created"}`, script.ID)
	if got := eventDataJSON(t, nextEvent(t, events, eventScriptChanged)); got != wantCreated {
		t.Errorf("created payload = %s, want %s", got, wantCreated)
	}
	noEvent(t, events)

	path := fmt.Sprintf("/api/scripts/%d", script.ID)
	patched := doScriptRequest(t, srv.Handler(), http.MethodPatch, path, `{"name":"Новое имя"}`)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200: %s", patched.Code, patched.Body)
	}
	wantUpdated := fmt.Sprintf(`{"id":%d,"action":"updated"}`, script.ID)
	if got := eventDataJSON(t, nextEvent(t, events, eventScriptChanged)); got != wantUpdated {
		t.Errorf("updated payload = %s, want %s", got, wantUpdated)
	}
	noEvent(t, events)

	// Неуспешная правка не публикует событие: реестр не изменился.
	invalid := doScriptRequest(t, srv.Handler(), http.MethodPatch, path, `{"kind":"bogus"}`)
	assertErrorCode(t, invalid, http.StatusUnprocessableEntity, "invalid_script")
	noEvent(t, events)

	deleted := doScriptRequest(t, srv.Handler(), http.MethodDelete, path, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204: %s", deleted.Code, deleted.Body)
	}
	wantDeleted := fmt.Sprintf(`{"id":%d,"action":"deleted"}`, script.ID)
	if got := eventDataJSON(t, nextEvent(t, events, eventScriptChanged)); got != wantDeleted {
		t.Errorf("deleted payload = %s, want %s", got, wantDeleted)
	}
	noEvent(t, events)
}

func TestSettingsChangedEvent(t *testing.T) {
	t.Parallel()

	srv, _ := newSettingsServer(t)
	events := subscribeLive(t, srv)

	rec := settingsDo(t, srv, http.MethodPut, "/api/settings/metrics", `{"intervalSec":10}`, true, true)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("PUT settings status = %d, want 204: %s", rec.Code, rec.Body)
	}
	if got, want := eventDataJSON(t, nextEvent(t, events, eventSettingsChanged)), `{"metricsIntervalSec":10}`; got != want {
		t.Errorf("settings payload = %s, want %s", got, want)
	}
	noEvent(t, events)

	invalid := settingsDo(t, srv, http.MethodPut, "/api/settings/metrics", `{"intervalSec":7}`, true, true)
	assertErrorCode(t, invalid, http.StatusUnprocessableEntity, "invalid_interval")
	noEvent(t, events)
}

func TestDevicesChangedEvents(t *testing.T) {
	t.Parallel()

	srv, mgr, _ := newDevicesServer(t)
	ctx := t.Context()
	currentToken, current := pairTestDevice(t, mgr, "Pixel")
	_, other := pairTestDevice(t, mgr, "iPhone")
	events := subscribeLive(t, srv)

	pairToken, err := mgr.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	paired := deviceRequest(t, srv, http.MethodPost, "/api/pair",
		fmt.Sprintf(`{"token":%q}`, pairToken), "")
	if paired.Code != http.StatusOK {
		t.Fatalf("pair status = %d, want 200: %s", paired.Code, paired.Body)
	}
	var pairedBody devicesChangedBody
	if err := json.Unmarshal([]byte(eventDataJSON(t, nextEvent(t, events, eventDevicesChanged))), &pairedBody); err != nil {
		t.Fatalf("decode paired payload: %v", err)
	}
	if pairedBody.Action != deviceActionPaired || pairedBody.ID <= 0 || pairedBody.Revoked != nil {
		t.Errorf("paired payload = %+v, want action paired and a positive id", pairedBody)
	}
	noEvent(t, events)

	renamePath := fmt.Sprintf("/api/devices/%d", other.DeviceID)
	if rec := deviceRequest(t, srv, http.MethodPatch, renamePath, `{"name":"Кухня"}`, currentToken); rec.Code != http.StatusNoContent {
		t.Fatalf("rename status = %d, want 204: %s", rec.Code, rec.Body)
	}
	wantRenamed := fmt.Sprintf(`{"action":"renamed","id":%d}`, other.DeviceID)
	if got := eventDataJSON(t, nextEvent(t, events, eventDevicesChanged)); got != wantRenamed {
		t.Errorf("renamed payload = %s, want %s", got, wantRenamed)
	}
	noEvent(t, events)

	// Неуспешное переименование не публикует событие.
	assertErrorCode(t, deviceRequest(t, srv, http.MethodPatch, "/api/devices/424242",
		`{"name":"Нет такого"}`, currentToken), http.StatusNotFound, "not_found")
	noEvent(t, events)

	if err := mgr.GrantStepUp(ctx, currentToken); err != nil {
		t.Fatalf("GrantStepUp() error = %v", err)
	}
	revokeOthers := deviceRequest(t, srv, http.MethodPost, "/api/devices/revoke-others", "", currentToken)
	if revokeOthers.Code != http.StatusOK {
		t.Fatalf("revoke-others status = %d, want 200: %s", revokeOthers.Code, revokeOthers.Body)
	}
	wantRevokedOthers := `{"action":"revoked_others","revoked":2}`
	if got := eventDataJSON(t, nextEvent(t, events, eventDevicesChanged)); got != wantRevokedOthers {
		t.Errorf("revoke-others payload = %s, want %s", got, wantRevokedOthers)
	}
	noEvent(t, events)

	revokePath := fmt.Sprintf("/api/devices/%d", current.DeviceID)
	if rec := deviceRequest(t, srv, http.MethodDelete, revokePath, "", currentToken); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d, want 204: %s", rec.Code, rec.Body)
	}
	wantRevoked := fmt.Sprintf(`{"action":"revoked","id":%d}`, current.DeviceID)
	if got := eventDataJSON(t, nextEvent(t, events, eventDevicesChanged)); got != wantRevoked {
		t.Errorf("revoked payload = %s, want %s", got, wantRevoked)
	}
	noEvent(t, events)
}

func TestEventsCarryNoSecrets(t *testing.T) {
	t.Parallel()

	const (
		secretOutput = "TOPSECRET-OUTPUT"
		secretUA     = "SecretAgent/1.0"
		secretIP     = "203.0.113.9"
	)
	registryDir := t.TempDir()
	// Путь скрипта — тоже секрет: реальный исполняемый файл в папке реестра,
	// иначе повторная проверка Validate перед запуском даст 422.
	secretPath := filepath.Join(registryDir, "TOPSECRET-PATH-backup.sh")
	if err := os.WriteFile(secretPath, []byte("#!/bin/sh\ntrue\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	st := storetest.Open(t, filepath.Join(t.TempDir(), "events.db"))
	mgr := auth.NewManager(st, config.Config{
		PairTTL:    10 * time.Minute,
		SessionTTL: time.Hour,
		StepUpTTL:  time.Minute,
	}, nil)
	srv := New(Deps{
		Version:  "test-1",
		Broker:   NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  &fakeHistory{},
		Auth:     mgr,
		Passkeys: mgr,
		Store:    st,
		Registry: scripts.NewRegistry(registryDir),
		Runner: scripts.NewRunner(
			&fakeExecutor{output: []string{secretOutput}},
			scripts.Config{LogDir: t.TempDir()},
		),
	})
	script, err := st.CreateScript(t.Context(), &scripts.Script{
		Name:    "Бэкап",
		Kind:    scripts.KindPath,
		Path:    secretPath,
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	events := subscribeLive(t, srv)

	pairToken, err := mgr.NewPairToken(t.Context())
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	pairReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/pair",
		strings.NewReader(fmt.Sprintf(`{"token":%q}`, pairToken)))
	pairReq.Header.Set("X-Requested-With", "bellhop")
	pairReq.Header.Set("User-Agent", secretUA)
	pairReq.RemoteAddr = secretIP + ":4444"
	pairRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pairRec, pairReq)
	if pairRec.Code != http.StatusOK {
		t.Fatalf("pair status = %d, want 200: %s", pairRec.Code, pairRec.Body)
	}
	var sessionToken string
	for _, cookie := range pairRec.Result().Cookies() {
		if cookie.Name == sessionCookieName {
			sessionToken = cookie.Value
		}
	}
	if sessionToken == "" {
		t.Fatal("pair response has no session cookie")
	}

	runReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		fmt.Sprintf("/api/scripts/%d/run", script.ID), http.NoBody)
	runReq.Header.Set("X-Requested-With", "bellhop")
	runReq.Header.Set("User-Agent", secretUA)
	runReq.RemoteAddr = secretIP + ":5555"
	runReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionToken})
	runRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(runRec, runReq)
	if runRec.Code != http.StatusAccepted {
		t.Fatalf("run status = %d, want 202: %s", runRec.Code, runRec.Body)
	}

	gathered := []Event{
		nextEvent(t, events, eventDevicesChanged),
		nextEvent(t, events, eventRun),
		nextEvent(t, events, eventRun),
	}
	allowed := map[string][]string{
		eventRun:            {"action", "runId", "scriptId", "scriptName", "status", "exitCode"},
		eventDevicesChanged: {"action", "id", "revoked"},
	}
	forbidden := []string{secretOutput, secretPath, "TOPSECRET", secretUA, secretIP, pairToken, sessionToken}
	for _, ev := range gathered {
		raw := eventDataJSON(t, ev)
		for _, secret := range forbidden {
			if strings.Contains(raw, secret) {
				t.Errorf("event %q leaks %q: %s", ev.Name, secret, raw)
			}
		}
		var keys map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &keys); err != nil {
			t.Fatalf("decode event %q: %v", ev.Name, err)
		}
		for key := range keys {
			if !slices.Contains(allowed[ev.Name], key) {
				t.Errorf("event %q has unexpected field %q: %s", ev.Name, key, raw)
			}
		}
	}
}
