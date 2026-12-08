package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"bellhop/internal/scripts"
)

// handleRunLog отдаёт файл лога запуска как text/plain.
func (srv *Server) handleRunLog(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "run id must be a positive number")

		return
	}
	run, err := srv.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get run", "run", err)

		return
	}
	if !logPathInDir(srv.deps.Runner.LogDir(), run.LogPath) {
		srv.writeError(w, http.StatusNotFound, "no_log", "log file is missing")

		return
	}
	// Лексическая проверка выше не видит подмены цели: файл лога заменяют
	// симлинком на чужой файл, а os.Open идёт по ссылке. Отклоняем симлинк
	// до чтения в любой из веток ниже.
	if logFileIsSymlink(run.LogPath) {
		srv.writeLogSymlinkError(w, id, run.LogPath)

		return
	}
	tail, tailOK := parseLogTail(r.URL.Query().Get("tail"))
	if !tailOK {
		srv.writeError(w, http.StatusBadRequest, "bad_tail", "tail must be a positive number")

		return
	}
	logCap := srv.deps.Runner.LogMax()
	if tail > 0 {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		srv.writeTailCapped(w, id, run.LogPath, tail, logCap)

		return
	}
	file, err := openLogFile(run.LogPath)
	if err != nil {
		if logFileIsSymlink(run.LogPath) {
			srv.writeLogSymlinkError(w, id, run.LogPath)

			return
		}
		srv.writeError(w, http.StatusNotFound, "no_log", "log file is missing")

		return
	}
	defer file.Close() //nolint:errcheck // закрытие файла только на чтение не влияет на ответ.

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err := copyLogCapped(w, file, logCap); err != nil {
		srv.deps.Logger.Warn("write run log", "run", id, "error", err)
	}
}

// writeTailCapped отдаёт последние строки лога, ограничивая объём ответа
// капом в байтах: maxLogTail строк по 8 МиБ теоретически дают 40 ГиБ.
// Ответ, обрезанный капом, заканчивается маркером, как файл раннера при
// переполнении. Принимает только нужные поля запуска, а не весь Run.
func (srv *Server) writeTailCapped(w http.ResponseWriter, runID int64, logPath string, tail int, maxBytes int64) {
	// Файл больше капа: окно чтения с конца заведомо не покрыло весь лог,
	// ответ неполный даже если строки влезли в кап построчно.
	capped := false
	if info, err := os.Stat(filepath.Clean(logPath)); err == nil && info.Size() > maxBytes {
		capped = true
	}
	var written int64
	for _, line := range tailLines(logPath, srv.deps.Runner.LogDir(), tail, maxBytes) {
		if written+int64(len(line)+1) > maxBytes {
			capped = true

			break
		}
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			srv.deps.Logger.Warn("write run log", "run", runID, "error", err)

			return
		}
		written += int64(len(line) + 1)
	}
	if capped {
		if _, err := io.WriteString(w, logTruncatedMarker); err != nil {
			srv.deps.Logger.Warn("write run log", "run", runID, "error", err)
		}
	}
}

// copyLogCapped отдаёт файл лога, ограничивая объём капом в байтах.
// Превышение капа закрывается маркером, как обрезанный раннером файл.
func copyLogCapped(w io.Writer, file *os.File, maxBytes int64) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat log: %w", err)
	}
	if info.Size() <= maxBytes {
		_, err := io.Copy(w, file)

		return err
	}
	if _, err := io.CopyN(w, file, maxBytes); err != nil {
		return err
	}
	_, err = io.WriteString(w, logTruncatedMarker)

	return err
}

// writeLogSymlinkError отвечает 422 на симлинк вместо файла лога и
// предупреждает в журнале: подмена файла, созданного раннером, означает
// вмешательство в данные, молча отдавать чужой файл нельзя.
func (srv *Server) writeLogSymlinkError(w http.ResponseWriter, runID int64, path string) {
	srv.deps.Logger.Warn("run log is a symlink", "run", runID, "path", path)
	srv.writeError(w, http.StatusUnprocessableEntity, "invalid_script", "log file is invalid")
}

// handleRunStream отдаёт вывод запуска: хвост лога завершённого запуска или
// живую тему, пока не придёт done либо клиент не отключится.
func (srv *Server) handleRunStream(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r.PathValue("id"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_id", "run id must be a positive number")

		return
	}
	// Подписка раньше чтения статуса: done, опубликованный после завершения
	// записи в базу, не потеряется между проверкой и подпиской.
	events, unsubscribe := srv.deps.Broker.SubscribeTopic(runTopic(id))
	defer unsubscribe()

	run, err := srv.deps.Store.GetRun(r.Context(), id)
	if err != nil {
		srv.writeStoreError(w, "get run", "run", err)

		return
	}
	if run.Status != scripts.StatusRunning {
		srv.serveSSE(w, r, replayRun(run, srv.deps.Runner.LogDir(), srv.deps.Runner.LogMax()))

		return
	}
	finished, tracked := srv.runs.finished(id)
	if !tracked {
		// Запись running без активного запуска: падение прошлого процесса или
		// гонка завершения. Закрываем поток авторитетным done, а не висим.
		srv.serveSSE(w, r, srv.finalDone(r.Context(), id))

		return
	}
	srv.serveSSE(w, r, srv.streamRun(r.Context(), events, finished, id))
}

// replayRun отдаёт хвост лога завершённого запуска и событие done.
func replayRun(run scripts.Run, logDir string, maxBytes int64) <-chan Event { //nolint:gocritic // Run передаётся по значению из выборки базы.
	out := make(chan Event, replayLineLimit+1)
	sequence := 0
	nextID := func() string {
		sequence++
		return strconv.Itoa(sequence)
	}
	for _, line := range tailLines(run.LogPath, logDir, replayLineLimit, maxBytes) {
		out <- Event{ID: nextID(), Name: eventLine, Data: lineBody{Line: truncateSSELine(line)}}
	}
	out <- Event{ID: nextID(), Name: eventDone, Data: doneBody{Status: run.Status, ExitCode: run.ExitCode}}
	close(out)

	return out
}

// streamRun объединяет живые события темы с завершением запуска. Событие line
// может потеряться в буфере подписчика, а done обязано дойти: если брокер его
// вытеснил, итог перечитывается из базы по закрытию канала запуска.
func (srv *Server) streamRun(ctx context.Context, source <-chan Event, finished <-chan struct{}, runID int64) <-chan Event {
	out := make(chan Event, brokerBuffer)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				srv.sendFinalDone(ctx, out, runID)

				return
			case ev, ok := <-source:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
				if ev.Name == eventDone {
					return
				}
			}
		}
	}()

	return out
}

// sendFinalDone отдаёт авторитетный итог запуска из базы.
func (srv *Server) sendFinalDone(ctx context.Context, out chan<- Event, runID int64) {
	status, exitCode := srv.finalStatus(ctx, runID)
	select {
	case out <- Event{Name: eventDone, Data: doneBody{Status: status, ExitCode: exitCode}}:
	case <-ctx.Done():
	}
}

// finalDone отдаёт один кадр done по состоянию записи.
func (srv *Server) finalDone(ctx context.Context, runID int64) <-chan Event {
	out := make(chan Event, 1)
	status, exitCode := srv.finalStatus(ctx, runID)
	out <- Event{Name: eventDone, Data: doneBody{Status: status, ExitCode: exitCode}}
	close(out)

	return out
}

// finalStatus читает итог запуска; запись, всё ещё числящаяся running,
// считается failed: живого запуска за ней нет.
func (srv *Server) finalStatus(ctx context.Context, runID int64) (string, int) {
	run, err := srv.deps.Store.GetRun(context.WithoutCancel(ctx), runID)
	if err != nil || run.Status == scripts.StatusRunning {
		return scripts.StatusFailed, -1
	}

	return run.Status, run.ExitCode
}

// tailLines читает до limit последних строк файла, просматривая с конца не
// больше maxBytes (текущий run.log_max_bytes). Путь обязан лежать внутри
// каталога логов: запись в базе не должна давать чтение произвольного файла.
// Отсутствующий файл даёт пустой хвост.
func tailLines(path, dir string, limit int, maxBytes int64) []string {
	if limit <= 0 || !logPathInDir(dir, path) {
		return nil
	}
	// Нулевой кап означал бы пустое окно чтения: floor в 1 байт вместо паники.
	maxBytes = max(maxBytes, 1)
	file, err := openLogFile(path)
	if err != nil {
		return nil
	}
	defer file.Close() //nolint:errcheck // файл только читается.

	info, err := file.Stat()
	if err != nil {
		return nil
	}
	size := info.Size()
	// Читаем с конца блоками: для последних строк обычно хватает 64 КиБ,
	// окно расширяется только если строк в нём меньше нужного, но никогда
	// не вылезает за байтовый кап ответов ручки лога.
	window := min(int64(64<<10), maxBytes)
	var (
		data  []byte
		start int64
	)
	for {
		if window > size {
			window = size
		}
		start = size - window
		data = make([]byte, window)
		if _, err := file.ReadAt(data, start); err != nil && !errors.Is(err, io.EOF) {
			return nil
		}
		// Первая строка окна может быть обрезана, поэтому считаем только
		// переводы строк.
		if start == 0 || bytes.Count(data, []byte("\n")) >= limit || window >= maxBytes {
			break
		}
		window *= 2
	}
	lines := strings.Split(string(data), "\n")
	if start > 0 && len(lines) > 0 {
		// Первая строка окна обрезана: её начало осталось в файле.
		lines = lines[1:]
	}
	if last := len(lines) - 1; last >= 0 && lines[last] == "" {
		lines = lines[:last]
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}

	return lines
}

// runTopic возвращает тему SSE запуска.
func runTopic(id int64) string {
	return topicRunPrefix + strconv.FormatInt(id, 10)
}

// logPathInDir проверяет, что путь лога абсолютен и лежит внутри каталога,
// которым владеет раннер. Единая реализация — scripts.IsPathInDir.
func logPathInDir(dir, path string) bool {
	return scripts.IsPathInDir(dir, path)
}

// openLogFile открывает файл лога только для чтения, не переходя по симлинку
// в последнем компоненте пути (O_NOFOLLOW, Linux): подменённый лог даёт
// ошибку ELOOP вместо чужого содержимого. Путь уже проверен logPathInDir.
func openLogFile(path string) (*os.File, error) {
	return os.OpenFile(filepath.Clean(path), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// logFileIsSymlink сообщает, является ли путь симлинком (lstat без перехода).
// Отсутствующий файл — не симлинк: его обрабатывает обычная ветка no_log.
func logFileIsSymlink(path string) bool {
	info, err := os.Lstat(filepath.Clean(path))

	return err == nil && info.Mode()&os.ModeSymlink != 0
}
