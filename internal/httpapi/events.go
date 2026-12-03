package httpapi

import (
	"cmp"
	"net/http"
	"slices"
	"time"
)

const (
	// topicEvents — тема глобального потока синхронизации устройств. Метрики
	// публикуются в общий поток брокера, поэтому живут отдельно и не попадают
	// в этот поток.
	topicEvents = "events"
	// Имена событий глобального потока.
	eventRun             = "run"
	eventScriptChanged   = "script_changed"
	eventSettingsChanged = "settings_changed"
	eventDevicesChanged  = "devices_changed"
	// Действия событий run.
	runActionStarted  = "started"
	runActionFinished = "finished"
	// Действия событий script_changed.
	scriptActionCreated = "created"
	scriptActionUpdated = "updated"
	scriptActionDeleted = "deleted"
	// Действия событий devices_changed.
	deviceActionPaired        = "paired"
	deviceActionRenamed       = "renamed"
	deviceActionRevoked       = "revoked"
	deviceActionRevokedOthers = "revoked_others"
)

// activeRunBody — элемент ответа GET /api/runs/active. Секретов нет: только
// ID запуска и скрипта, имя и момент старта.
type activeRunBody struct {
	ScriptID   int64     `json:"scriptId"`
	RunID      int64     `json:"runId"`
	ScriptName string    `json:"scriptName"`
	StartedAt  time.Time `json:"startedAt"`
}

// runEventBody — данные события run. status и exitCode заполняются только у
// finished: у started итога ещё нет.
type runEventBody struct {
	Action     string `json:"action"`
	RunID      int64  `json:"runId"`
	ScriptID   int64  `json:"scriptId"`
	ScriptName string `json:"scriptName"`
	Status     string `json:"status,omitempty"`
	ExitCode   *int   `json:"exitCode,omitempty"`
}

// scriptChangedBody — данные события script_changed.
type scriptChangedBody struct {
	ID     int64  `json:"id"`
	Action string `json:"action"`
}

// settingsChangedBody — данные события settings_changed.
type settingsChangedBody struct {
	MetricsIntervalSec int `json:"metricsIntervalSec"`
}

// devicesChangedBody — данные события devices_changed. Поля заполняются по
// действию: id — у paired/renamed/revoked, revoked — у revoked_others.
type devicesChangedBody struct {
	Action  string `json:"action"`
	ID      int64  `json:"id,omitempty"`
	Revoked *int64 `json:"revoked,omitempty"`
}

// activeSnapshot копирует реестр активных запусков под мьютексом. Список
// сортируется по ID запуска, чтобы ответ был детерминированным.
func (reg *runRegistry) activeSnapshot() []activeRunBody {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	runs := make([]activeRunBody, 0, len(reg.active))
	for scriptID, entry := range reg.active {
		runs = append(runs, activeRunBody{
			ScriptID:   scriptID,
			RunID:      entry.runID,
			ScriptName: entry.scriptName,
			StartedAt:  entry.startedAt,
		})
	}
	slices.SortFunc(runs, func(a, b activeRunBody) int { return cmp.Compare(a.RunID, b.RunID) })

	return runs
}

// handleActiveRuns отдаёт снимок активных запусков; в простое — пустой массив.
func (srv *Server) handleActiveRuns(w http.ResponseWriter, _ *http.Request) {
	srv.writeJSON(w, http.StatusOK, srv.runs.activeSnapshot())
}

// handleEventsStream отдаёт глобальный поток событий. Публикация в брокер
// неблокирующая, поэтому медленный подписчик не задерживает обработчики.
func (srv *Server) handleEventsStream(w http.ResponseWriter, r *http.Request) {
	events, unsubscribe := srv.deps.Broker.SubscribeTopic(topicEvents)
	defer unsubscribe()
	srv.serveSSE(w, r, events)
}

// publishLiveEvent публикует событие синхронизации в тему events.
func (srv *Server) publishLiveEvent(name string, data any) {
	srv.deps.Broker.PublishTopic(topicEvents, Event{Name: name, Data: data})
}

// publishRunStarted сообщает о принятом запуске (ответ 202).
func (srv *Server) publishRunStarted(scriptID int64, scriptName string, runID int64) {
	srv.publishLiveEvent(eventRun, runEventBody{
		Action:     runActionStarted,
		RunID:      runID,
		ScriptID:   scriptID,
		ScriptName: scriptName,
	})
}

// publishRunFinished сообщает об итоге запуска: обычное завершение, отмену,
// таймаут и панику исполнителя.
func (srv *Server) publishRunFinished(scriptID int64, scriptName string, runID int64, status string, exitCode int) {
	srv.publishLiveEvent(eventRun, runEventBody{
		Action:     runActionFinished,
		RunID:      runID,
		ScriptID:   scriptID,
		ScriptName: scriptName,
		Status:     status,
		ExitCode:   &exitCode,
	})
}

// publishScriptChanged сообщает об изменении реестра скриптов.
func (srv *Server) publishScriptChanged(id int64, action string) {
	srv.publishLiveEvent(eventScriptChanged, scriptChangedBody{ID: id, Action: action})
}

// publishSettingsChanged сообщает о новом периоде опроса метрик.
func (srv *Server) publishSettingsChanged(intervalSec int) {
	srv.publishLiveEvent(eventSettingsChanged, settingsChangedBody{MetricsIntervalSec: intervalSec})
}

// publishDevicePaired сообщает о подключении нового устройства.
func (srv *Server) publishDevicePaired(id int64) {
	srv.publishLiveEvent(eventDevicesChanged, devicesChangedBody{Action: deviceActionPaired, ID: id})
}

// publishDeviceRenamed сообщает о переименовании устройства.
func (srv *Server) publishDeviceRenamed(id int64) {
	srv.publishLiveEvent(eventDevicesChanged, devicesChangedBody{Action: deviceActionRenamed, ID: id})
}

// publishDeviceRevoked сообщает об отзыве одного устройства.
func (srv *Server) publishDeviceRevoked(id int64) {
	srv.publishLiveEvent(eventDevicesChanged, devicesChangedBody{Action: deviceActionRevoked, ID: id})
}

// publishDevicesRevokedOthers сообщает о массовом отзыве и его результате.
func (srv *Server) publishDevicesRevokedOthers(revoked int64) {
	srv.publishLiveEvent(eventDevicesChanged, devicesChangedBody{
		Action:  deviceActionRevokedOthers,
		Revoked: &revoked,
	})
}
