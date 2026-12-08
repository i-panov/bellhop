package procs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var (
	// ErrSignalProtected — PID 1 и потоки ядра нельзя трогать из панели.
	ErrSignalProtected = errors.New("process is protected")
	// ErrSignalNotFound — процесса уже нет.
	ErrSignalNotFound = errors.New("process not found")
	// ErrSignalChanged — PID занят другим процессом (starttime не совпал).
	ErrSignalChanged = errors.New("process has changed")
	// ErrSignalNotAllowed — процесса нет в allowlist.
	ErrSignalNotAllowed = errors.New("process is not allowed")
	// ErrSignalPermission — ядро запретило сигнал.
	ErrSignalPermission = errors.New("process permission denied")
	// ErrSignalUnsupported — разрешены только SIGTERM и SIGKILL.
	ErrSignalUnsupported = errors.New("unsupported signal")
)

// SignalPolicy — белый список процессов, которым разрешены сигналы. Запись с
// «/» совпадает с точным путём executable, без «/» — с comm или basename exe.
type SignalPolicy struct {
	names map[string]struct{}
	paths map[string]struct{}
}

// NewSignalPolicy собирает политику из конфига.
func NewSignalPolicy(entries []string) SignalPolicy {
	policy := SignalPolicy{
		names: make(map[string]struct{}, len(entries)),
		paths: make(map[string]struct{}, len(entries)),
	}
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.HasPrefix(entry, "/") {
			policy.paths[filepath.Clean(entry)] = struct{}{}
			continue
		}
		policy.names[entry] = struct{}{}
	}

	return policy
}

// Allows сообщает, разрешён ли процесс. Путь exe может оканчиваться на
// « (deleted)» — сравниваем без этого суффикса.
func (p SignalPolicy) Allows(exe, comm string) bool {
	if len(p.names) == 0 && len(p.paths) == 0 {
		return false
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	if exe != "" {
		if _, ok := p.paths[exe]; ok {
			return true
		}
		if _, ok := p.names[filepath.Base(exe)]; ok {
			return true
		}
	}
	_, ok := p.names[comm]

	return ok
}

// Signal посылает SIGTERM/SIGKILL процессу, если он есть в allowlist, не
// является PID 1 и starttime совпадает с моментом, когда его видел клиент.
func (rd *Reader) Signal(
	ctx context.Context,
	pid int,
	sig syscall.Signal,
	startTicks uint64,
	policy SignalPolicy,
) error {

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("signal process: %w", err)
	}
	if pid <= 1 {
		return ErrSignalProtected
	}
	if sig != syscall.SIGTERM && sig != syscall.SIGKILL {
		return ErrSignalUnsupported
	}

	dir := filepath.Join(rd.procRoot, strconv.Itoa(pid))
	stat, err := readStat(filepath.Join(dir, "stat"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrSignalNotFound
		}
		return fmt.Errorf("read process %d: %w", pid, err)
	}
	if startTicks != 0 && stat.startTicks != startTicks {
		return ErrSignalChanged
	}
	comm, err := readComm(filepath.Join(dir, "comm"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrSignalNotFound
		}
		return fmt.Errorf("read process %d name: %w", pid, err)
	}
	exe, err := os.Readlink(filepath.Join(dir, "exe"))
	if err != nil {
		// Ссылка exe может отсутствовать (короткоживущий процесс): тогда
		// решение принимает Allows по comm.
		exe = ""
	}
	if !policy.Allows(exe, comm) {
		return ErrSignalNotAllowed
	}

	kill := rd.kill
	if kill == nil {
		kill = syscall.Kill
	}
	if err := kill(pid, sig); err != nil {
		switch {
		case errors.Is(err, syscall.ESRCH):
			return ErrSignalNotFound
		case errors.Is(err, syscall.EPERM):
			return ErrSignalPermission
		default:
			return fmt.Errorf("signal process %d: %w", pid, err)
		}
	}

	return nil
}
