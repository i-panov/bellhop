package httpapi

import (
	"context"
	"sync"
	"time"
)

// activeRunEntry — запись активного запуска: ID запуска, имя скрипта и момент
// старта. Хранятся в реестре, чтобы снимок /api/runs/active не ходил в базу.
type activeRunEntry struct {
	runID      int64
	scriptName string
	startedAt  time.Time
}

// runRegistry — активные запуски: скрипт → запуск, отмена и канал завершения.
// Мьютекс закрывает проверку занятости и регистрацию: два запроса к одному
// скрипту не могут одновременно пройти проверку и стартовать процесс.
type runRegistry struct {
	mu      sync.Mutex
	active  map[int64]activeRunEntry
	cancels map[int64]context.CancelFunc
	done    map[int64]chan struct{}
	// stopping запрещает новые запуски: выставляется CancelRuns при
	// остановке сервиса, старты после него отклоняются not_active.
	stopping bool
}

// newRunRegistry создаёт пустой реестр активных запусков.
func newRunRegistry() *runRegistry {
	return &runRegistry{
		active:  make(map[int64]activeRunEntry),
		cancels: make(map[int64]context.CancelFunc),
		done:    make(map[int64]chan struct{}),
	}
}

// finish снимает регистрацию запуска и будит ожидающих его завершения.
func (reg *runRegistry) finish(scriptID, runID int64) {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	if entry, found := reg.active[scriptID]; found && entry.runID == runID {
		delete(reg.active, scriptID)
	}
	delete(reg.cancels, runID)
	if done, found := reg.done[runID]; found {
		close(done)
		delete(reg.done, runID)
	}
}

// finished возвращает канал завершения запуска, если сервер его отслеживает.
func (reg *runRegistry) finished(runID int64) (<-chan struct{}, bool) {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	done, found := reg.done[runID]

	return done, found
}

// snapshot копирует отмены и каналы завершения под мьютексом, чтобы ожидание
// не держало блокировку.
func (reg *runRegistry) snapshot() ([]context.CancelFunc, []<-chan struct{}) {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	cancels := make([]context.CancelFunc, 0, len(reg.cancels))
	for _, cancel := range reg.cancels {
		cancels = append(cancels, cancel)
	}
	waiters := make([]<-chan struct{}, 0, len(reg.done))
	for _, done := range reg.done {
		waiters = append(waiters, done)
	}

	return cancels, waiters
}

// CancelRuns отменяет все активные запуски. Вызывается при остановке сервиса,
// чтобы процессы получили Kill, а их итог успел попасть в базу.
func (srv *Server) CancelRuns(ctx context.Context) {
	srv.runs.mu.Lock()
	srv.runs.stopping = true
	srv.runs.mu.Unlock()
	cancels, _ := srv.runs.snapshot()
	for _, cancel := range cancels {
		cancel()
	}
	if len(cancels) > 0 {
		srv.deps.Logger.InfoContext(ctx, "cancelling active runs", "runs", len(cancels))
	}
}

// WaitRuns ждёт завершения запусков, активных на момент вызова, до отмены ctx.
// Таймаут означает, что их записи останутся в running до стартовой сверки.
func (srv *Server) WaitRuns(ctx context.Context) error {
	_, waiters := srv.runs.snapshot()
	for _, done := range waiters {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return nil
}
