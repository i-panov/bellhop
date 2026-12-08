package httpapi

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"bellhop/internal/dockerx"
	"bellhop/internal/errs"
)

const (
	// dockerUnavailableCode — код ответа, когда Docker выключен или недоступен.
	dockerUnavailableCode = "docker_unavailable"
	// dockerActionCode — код ошибки действия демона.
	dockerActionCode = "docker_action"
	// dockerLogsCode — код ошибки чтения логов.
	dockerLogsCode = "docker_logs"
	// dockerContainerCode — код отсутствующего контейнера.
	dockerContainerCode = "docker_container"
	// badActionCode — код неизвестного действия.
	badActionCode = "bad_action"
	// defaultDockerLogTail — сколько последних строк отдаётся без параметра tail.
	defaultDockerLogTail = 200
	// minDockerLogTail и maxDockerLogTail ограничивают параметр tail.
	minDockerLogTail = 1
	maxDockerLogTail = 2000
	// dockerReplayLines — сколько строк повторяется при подключении к потоку.
	dockerReplayLines = 100
	// dockerLogLineMax — предел длины одной строки лога.
	dockerLogLineMax = 1 << 20
)

// registerDockerRoutes добавляет маршруты панели Docker. Все они требуют
// сессию, а при nil или недоступном клиенте отвечают 503.
func (srv *Server) registerDockerRoutes() {
	srv.mux.HandleFunc("GET /api/docker/containers", srv.requireSession(srv.handleDockerContainers))
	srv.mux.HandleFunc("POST /api/docker/containers/{id}/{action}", srv.requireSession(srv.handleDockerAction))
	srv.mux.HandleFunc("GET /api/docker/containers/{id}/logs", srv.requireSession(srv.handleDockerLogs))
	srv.mux.HandleFunc("GET /api/stream/docker/{id}/logs", srv.requireSession(srv.handleDockerLogsStream))
}

// dockerReady проверяет наличие и доступность клиента Docker. Недоступность
// не ломает остальную панель: раздел просто отвечает 503.
func (srv *Server) dockerReady(w http.ResponseWriter, r *http.Request) bool {
	if srv.deps.Docker == nil || !srv.deps.Docker.Available(r.Context()) {
		srv.writeError(w, http.StatusServiceUnavailable, dockerUnavailableCode, "docker is unavailable")

		return false
	}

	return true
}

// handleDockerContainers отдаёт список контейнеров со статистикой на момент
// запроса.
func (srv *Server) handleDockerContainers(w http.ResponseWriter, r *http.Request) {
	if !srv.dockerReady(w, r) {
		return
	}
	items, err := srv.deps.Docker.Containers(r.Context())
	if err != nil {
		srv.deps.Logger.Warn("list docker containers", "error", err)
		srv.writeError(w, http.StatusServiceUnavailable, dockerUnavailableCode, "docker is unavailable")

		return
	}
	if items == nil {
		items = []dockerx.Container{}
	}
	srv.writeJSON(w, http.StatusOK, items)
}

// handleDockerAction выполняет start, stop или restart. Неизвестное действие
// отвергается до обращения к демону.
func (srv *Server) handleDockerAction(w http.ResponseWriter, r *http.Request) {
	if !srv.dockerReady(w, r) {
		return
	}
	action := dockerx.Action(r.PathValue("action"))
	switch action {
	case dockerx.ActionStart, dockerx.ActionStop, dockerx.ActionRestart:
	default:
		srv.writeError(w, http.StatusUnprocessableEntity, badActionCode, "action must be start, stop or restart")

		return
	}
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "container id must not be empty")

		return
	}
	if err := srv.deps.Docker.Action(r.Context(), id, action); err != nil {
		srv.deps.Logger.Warn("docker action", "container", id, "action", action, "error", err)
		srv.writeError(w, http.StatusBadGateway, dockerActionCode, "docker action failed")

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDockerLogs отдаёт конечный хвост логов как text/plain.
func (srv *Server) handleDockerLogs(w http.ResponseWriter, r *http.Request) {
	if !srv.dockerReady(w, r) {
		return
	}
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "container id must not be empty")

		return
	}
	tail, ok := parseDockerTail(r.URL.Query().Get("tail"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_limit", "tail must be a number")

		return
	}
	reader, err := srv.dockerLogSnapshot(r.Context(), id, tail)
	if err != nil {
		srv.writeDockerLogError(w, id, err)

		return
	}
	defer func() {
		if closeErr := reader.Close(); closeErr != nil {
			srv.deps.Logger.Debug("close docker logs", "container", id, "error", closeErr)
		}
	}()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if _, err := io.Copy(w, reader); err != nil {
		srv.deps.Logger.Warn("write docker logs", "container", id, "error", err)
	}
}

// handleDockerLogsStream отдаёт живой поток логов: сначала последние сто
// строк, затем docker logs -f до выхода контейнера или отключения клиента.
func (srv *Server) handleDockerLogsStream(w http.ResponseWriter, r *http.Request) {
	if !srv.dockerReady(w, r) {
		return
	}
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "container id must not be empty")

		return
	}
	reader, err := srv.deps.Docker.Logs(r.Context(), id, dockerReplayLines)
	if err != nil {
		srv.writeDockerLogError(w, id, err)

		return
	}
	defer func() {
		if closeErr := reader.Close(); closeErr != nil {
			srv.deps.Logger.Debug("close docker log stream", "container", id, "error", closeErr)
		}
	}()
	srv.serveSSE(w, r, srv.dockerLogEvents(r.Context(), id, reader))
}

// dockerLogSnapshot читает снимок логов, если клиент его умеет, иначе
// довольствуется потоковым чтением.
func (srv *Server) dockerLogSnapshot(ctx context.Context, id string, tail int) (io.ReadCloser, error) {
	if snapshot, ok := srv.deps.Docker.(dockerx.SnapshotLogger); ok {
		return snapshot.LogsSnapshot(ctx, id, tail)
	}

	return srv.deps.Docker.Logs(ctx, id, tail)
}

// dockerLogEvents превращает поток логов в события line. Канал закрывается на
// конце потока, то есть на выходе контейнера.
func (srv *Server) dockerLogEvents(ctx context.Context, id string, reader io.ReadCloser) <-chan Event {
	events := make(chan Event, brokerBuffer)
	go func() {
		defer close(events)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 64<<10), dockerLogLineMax)
		for scanner.Scan() {
			event := Event{Name: eventLine, Data: lineBody{Line: truncateSSELine(scanner.Text())}}
			select {
			case events <- event:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil && ctx.Err() == nil {
			srv.deps.Logger.Debug("docker log stream", "container", id, "error", err)
		}
	}()

	return events
}

// writeDockerLogError переводит отсутствие контейнера в 404, потерю клиента
// оставляет без ответа, остальное считает сбоем демона.
func (srv *Server) writeDockerLogError(w http.ResponseWriter, id string, err error) {
	if errors.Is(err, errs.ErrNotFound) {
		srv.writeError(w, http.StatusNotFound, dockerContainerCode, "container not found")

		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	srv.deps.Logger.Warn("docker logs", "container", id, "error", err)
	srv.writeError(w, http.StatusBadGateway, dockerLogsCode, "docker logs failed")
}

// parseDockerTail разбирает tail: пустой даёт значение по умолчанию, мусор —
// ошибку (400 bad_limit по контракту), число зажимается в 1..2000.
func parseDockerTail(raw string) (int, bool) {
	if raw == "" {
		return defaultDockerLogTail, true
	}
	tail, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}

	return min(max(tail, minDockerLogTail), maxDockerLogTail), true
}
