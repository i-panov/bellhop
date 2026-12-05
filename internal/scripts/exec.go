package scripts

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"bellhop/internal/errs"
)

const (
	// inlineShell — оболочка для inline-скриптов.
	inlineShell = "/bin/bash"
	// inlineNoprofileFlag — не читать /etc/profile и файлы профиля пользователя:
	// окружение задаётся через cmd.Env, а логин-шелл добавлял бы только побочные
	// эффекты вроде предупреждений о недоступном ~/.bash_profile.
	inlineNoprofileFlag = "--noprofile"
	// inlineNorcFlag — не читать ~/.bashrc.
	inlineNorcFlag = "--norc"
	// inlineCommandFlag — флаг bash: выполнить команду из строки.
	inlineCommandFlag = "-c"
	// defaultPath — PATH дочернего процесса, если RunPath не задан.
	defaultPath = "/usr/local/bin:/usr/bin:/bin"
	// defaultLang — локаль дочернего процесса: окружение панели не наследуется.
	defaultLang = "C.UTF-8"
	// envLineSeparator — разделитель KEY и VALUE в окружении процесса.
	envLineSeparator = "="
)

// ShellExecutor запускает скрипты в хостовом окружении.
type ShellExecutor struct {
	// RunPath — PATH дочернего процесса; пустое значение даёт defaultPath.
	RunPath string
	// RunHome — HOME дочернего процесса; пустое значение оставляет HOME
	// незаданным.
	RunHome string
}

// Start запускает скрипт и возвращает описатель процесса. Окружение дочернего
// процесса — фиксированный белый список PATH, HOME, LANG и TZ; переменные
// панели и произвольные env-файлы не передаются. Скрипт-файл запускается с
// рабочим каталогом, равным каталогу файла (папке скриптов).
func (e ShellExecutor) Start(ctx context.Context, script Script) (Proc, error) { //nolint:gocritic // контракт: Script по значению.
	cmd, err := buildCommand(ctx, script)
	if err != nil {
		return Proc{}, err
	}

	cmd.Env = e.environ()
	if script.Kind == KindPath {
		cmd.Dir = filepath.Dir(script.Path)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Proc{}, fmt.Errorf("stdout pipe: %w", err)
	}

	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return Proc{}, fmt.Errorf("start script %d: %w", script.ID, err)
	}

	return newProc(cmd, stdout), nil
}

// buildCommand собирает команду по виду скрипта.
func buildCommand(ctx context.Context, script Script) (*exec.Cmd, error) { //nolint:gocritic // контракт: Script по значению.
	switch script.Kind {
	case KindInline:
		if strings.TrimSpace(script.Inline) == "" {
			return nil, fmt.Errorf("%w: inline command is required", errs.ErrInvalid)
		}

		args := []string{inlineNoprofileFlag, inlineNorcFlag, inlineCommandFlag, script.Inline}

		return exec.CommandContext(ctx, inlineShell, args...), nil //nolint:gosec // запуск скриптов — назначение исполнителя.

	case KindPath:
		if script.Path == "" {
			return nil, fmt.Errorf("%w: script path is required", errs.ErrInvalid)
		}

		return exec.CommandContext(ctx, script.Path, script.Args...), nil //nolint:gosec // путь проверяет реестр, запуск — назначение исполнителя.

	default:
		return nil, fmt.Errorf("%w: unknown script kind %q", errs.ErrInvalid, script.Kind)
	}
}

// newProc собирает Proc поверх запущенной команды.
func newProc(cmd *exec.Cmd, stdout io.ReadCloser) Proc {
	return Proc{
		Reader: stdout,
		Wait:   cmd.Wait,
		Kill: func() {
			killGroup(cmd)
		},
		ExitCode: func() int {
			if cmd.ProcessState == nil {
				return -1
			}

			return cmd.ProcessState.ExitCode()
		},
	}
}

// killGroup убивает всю группу процессов скрипта: порождённые им процессы не
// должны пережить отмену запуска. Ошибка ожидаема, если процессы уже вышли.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}

	// Отрицательный pid адресует всю группу процесса, а не один процесс.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return
	}
}

// environ собирает окружение дочернего процесса из белого списка: PATH, HOME,
// LANG и TZ. Окружение панели (BELLHOP_*, DSH_* и прочее) не наследуется,
// иначе секреты сервиса попали бы в каждый скрипт.
func (e ShellExecutor) environ() []string {
	values := []string{
		"PATH" + envLineSeparator + e.pathValue(),
		"LANG" + envLineSeparator + defaultLang,
	}
	if home := e.homeValue(); home != "" {
		values = append(values, "HOME"+envLineSeparator+home)
	}
	if tz := os.Getenv("TZ"); tz != "" {
		values = append(values, "TZ"+envLineSeparator+tz)
	}

	return values
}

// pathValue возвращает PATH дочернего процесса.
func (e ShellExecutor) pathValue() string {
	if e.RunPath != "" {
		return e.RunPath
	}

	return defaultPath
}

// homeValue возвращает HOME дочернего процесса; пустая строка означает, что
// переменную не нужно задавать вовсе.
func (e ShellExecutor) homeValue() string {
	return e.RunHome
}
