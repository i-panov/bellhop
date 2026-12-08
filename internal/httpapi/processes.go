package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"syscall"
	"time"

	"bellhop/internal/procs"
)

// procTimeout — предел работы обработчика списка процессов: два среза procfs
// с выдержкой 200 мс укладываются в 400 мс.
const procTimeout = 400 * time.Millisecond

// ProcLister — источник списка процессов для /api/processes. Реализуется
// *procs.Reader; интерфейс позволяет тестам подменить чтение procfs.
type ProcLister interface {
	// Read отдаёт срез процессов; ошибка означает недоступность procfs.
	Read(ctx context.Context) (procs.List, error)
}

// ProcSignaler — отправка сигналов процессам; реализуется *procs.Reader.
type ProcSignaler interface {
	Signal(ctx context.Context, pid int, sig syscall.Signal, startTicks uint64,
		policy procs.SignalPolicy) error
}

// processSignalBody — тело POST /api/processes/{pid}/terminate и .../kill.
type processSignalBody struct {
	StartTicks uint64 `json:"startTicks"`
}

// handleProcesses отдаёт процессы, отсортированные по CPU и по памяти.
// Список считается на каждый запрос: фонового опроса нет, а параллельные
// запросы склеиваются внутри читателя.
func (srv *Server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Procs == nil {
		srv.writeError(w, http.StatusServiceUnavailable, "proc_unavailable", "process list unavailable")

		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), procTimeout)
	defer cancel()
	list, err := srv.deps.Procs.Read(ctx)
	if err != nil {
		srv.deps.Logger.Warn("process list", "error", err)
		srv.writeError(w, http.StatusServiceUnavailable, "proc_unavailable", "process list unavailable")

		return
	}
	srv.markProcesses(list.TopCPU)
	srv.markProcesses(list.TopRAM)
	srv.writeJSON(w, http.StatusOK, list)
}

// markProcesses заполняет флаги killable/self для ответа.
func (srv *Server) markProcesses(entries []procs.Entry) {
	selfPID := os.Getpid()
	for index := range entries {
		entry := &entries[index]
		entry.Self = entry.PID == selfPID
		entry.Killable = entry.PID > 1 && entry.Exe != "" &&
			srv.deps.KillPolicy.Allows(entry.Exe, entry.Name)
	}
}

// handleProcessTerminate посылает SIGTERM.
func (srv *Server) handleProcessTerminate(w http.ResponseWriter, r *http.Request) {
	srv.handleProcessSignal(w, r, syscall.SIGTERM)
}

// handleProcessKill посылает SIGKILL.
func (srv *Server) handleProcessKill(w http.ResponseWriter, r *http.Request) {
	srv.handleProcessSignal(w, r, syscall.SIGKILL)
}

// handleProcessSignal проверяет passkey, allowlist и startTicks, затем шлёт
// сигнал. Для самой панели ответ отдаётся до сигнала, иначе браузер увидит
// только обрыв соединения.
func (srv *Server) handleProcessSignal(w http.ResponseWriter, r *http.Request, sig syscall.Signal) {
	if srv.deps.Procs == nil || srv.deps.ProcSignals == nil {
		srv.writeError(w, http.StatusServiceUnavailable, "proc_unavailable", "process control unavailable")

		return
	}
	pid64, ok := parsePathID(r.PathValue("pid"))
	if !ok {
		srv.writeError(w, http.StatusBadRequest, "bad_pid", "pid must be a positive number")

		return
	}
	pid := int(pid64)
	if !srv.requireStepUp(w, r) {
		return
	}
	var body processSignalBody
	if !srv.decodeJSON(w, r, &body, 1<<10) {
		return
	}
	if body.StartTicks == 0 {
		srv.writeError(w, http.StatusBadRequest, "bad_start_ticks", "startTicks is required")

		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), procTimeout)
	defer cancel()

	// Сигнал самой панели — осознанный authenticated self-DoS: ручка требует
	// сессию и passkey (requireStepUp выше), а сигнал уходит с задержкой
	// 300 мс, чтобы ответ 202 успел дойти до браузера до обрыва соединения.
	if pid == os.Getpid() {
		srv.writeJSON(w, http.StatusAccepted, map[string]string{"status": "signal scheduled"})
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := srv.deps.ProcSignals.Signal(context.WithoutCancel(ctx), pid, sig,
				body.StartTicks, srv.deps.KillPolicy); err != nil {
				srv.deps.Logger.Warn("signal self", "pid", pid, "signal", sig.String(), "error", err)
			}
		}()

		return
	}

	err := srv.deps.ProcSignals.Signal(ctx, pid, sig, body.StartTicks, srv.deps.KillPolicy)
	if err != nil {
		srv.writeProcessSignalError(w, pid, sig, err)

		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// writeProcessSignalError переводит ошибки procs.Signal в коды API.
func (srv *Server) writeProcessSignalError(w http.ResponseWriter, pid int, sig syscall.Signal, err error) {
	switch {
	case errors.Is(err, procs.ErrSignalProtected):
		srv.writeError(w, http.StatusForbidden, "process_protected", "process is protected")
	case errors.Is(err, procs.ErrSignalNotFound):
		srv.writeError(w, http.StatusNotFound, "process_not_found", "process not found")
	case errors.Is(err, procs.ErrSignalChanged):
		srv.writeError(w, http.StatusConflict, "process_changed", "process has changed")
	case errors.Is(err, procs.ErrSignalNotAllowed):
		srv.writeError(w, http.StatusForbidden, "process_not_allowed", "process is not allowed")
	case errors.Is(err, procs.ErrSignalPermission):
		srv.writeError(w, http.StatusForbidden, "process_permission", "permission denied")
	case errors.Is(err, procs.ErrSignalUnsupported):
		srv.writeError(w, http.StatusBadRequest, "signal_unsupported", "signal is not supported")
	default:
		srv.deps.Logger.Error("signal process", "pid", pid, "signal", sig.String(), "error", err)
		srv.writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}
