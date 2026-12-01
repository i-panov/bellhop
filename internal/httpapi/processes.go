package httpapi

import (
	"context"
	"net/http"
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
	srv.writeJSON(w, http.StatusOK, list)
}
