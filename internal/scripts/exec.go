package scripts

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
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
	// envLineSeparator — разделитель KEY и VALUE в env-файле.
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

// Start запускает скрипт и возвращает описатель процесса. Inline-скрипт
// выполняется через «bash -c» без профиля и rc-файлов: PATH, HOME и LANG
// задаются явно, поэтому запуск детерминирован. Скрипту, которому нужен
// профиль пользователя, следует прочитать его самостоятельно.
func (e ShellExecutor) Start(ctx context.Context, script Script) (Proc, error) { //nolint:gocritic // контракт: Script по значению.
	cmd, err := buildCommand(ctx, script)
	if err != nil {
		return Proc{}, err
	}

	env, err := e.environ(script.EnvFile)
	if err != nil {
		return Proc{}, err
	}

	cmd.Env = env
	cmd.Dir = script.Workdir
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

// envEntry — одна переменная окружения.
type envEntry struct {
	Key   string
	Value string
}

// environ собирает окружение дочернего процесса из белого списка: PATH, HOME,
// LANG и TZ. Окружение панели (BELLHOP_*, DSH_* и прочее) не наследуется,
// иначе секреты сервиса попали бы в каждый скрипт. Переменные env-файла
// накладываются поверх и могут переопределить элементы списка.
func (e ShellExecutor) environ(envFile string) ([]string, error) {
	values := []envEntry{
		{Key: "PATH", Value: e.pathValue()},
		{Key: "LANG", Value: defaultLang},
	}
	if home := e.homeValue(); home != "" {
		values = append(values, envEntry{Key: "HOME", Value: home})
	}
	if tz := os.Getenv("TZ"); tz != "" {
		values = append(values, envEntry{Key: "TZ", Value: tz})
	}

	overlay, err := parseEnvFile(envFile)
	if err != nil {
		return nil, err
	}

	return mergeEnv(values, overlay), nil
}

// mergeEnv накладывает overlay на values: одинаковый ключ заменяет значение
// на месте, новый дописывается в конец. execve не определяет, какую из
// повторяющихся переменных увидит процесс, поэтому дубликатов быть не должно.
func mergeEnv(values, overlay []envEntry) []string {
	index := make(map[string]int, len(values))
	for position, entry := range values {
		index[entry.Key] = position
	}
	for _, entry := range overlay {
		if position, found := index[entry.Key]; found {
			values[position] = entry

			continue
		}
		index[entry.Key] = len(values)
		values = append(values, entry)
	}

	env := make([]string, len(values))
	for position, entry := range values {
		env[position] = entry.Key + envLineSeparator + entry.Value
	}

	return env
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

// parseEnvFile читает переменные из файла формата KEY=VALUE: пустые строки и
// комментарии пропускаются, остальные строки возвращаются по порядку. Пустой
// путь означает отсутствие переменных.
func parseEnvFile(path string) ([]envEntry, error) {
	if path == "" {
		return nil, nil
	}

	data, err := os.ReadFile(path) //nolint:gosec // путь к env-файлу задаёт администратор в настройках скрипта.
	if err != nil {
		return nil, fmt.Errorf("read env file %q: %w", path, err)
	}

	lines := strings.Split(string(data), "\n")
	entries := make([]envEntry, 0, len(lines))

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		key, value, found := strings.Cut(line, envLineSeparator)
		key = strings.TrimSpace(key)
		if !found || !validEnvKey(key) {
			return nil, fmt.Errorf("%w: env file %q: line %q is not KEY=VALUE", errs.ErrInvalid, path, line)
		}

		entries = append(entries, envEntry{Key: key, Value: strings.TrimSpace(value)})
	}

	return entries, nil
}

// validEnvKey проверяет, что имя переменной состоит из латиницы, цифр и «_»
// и не начинается с цифры.
func validEnvKey(key string) bool {
	if key == "" {
		return false
	}

	for index, char := range key {
		switch {
		case char == '_', char >= 'A' && char <= 'Z', char >= 'a' && char <= 'z':
		case char >= '0' && char <= '9' && index > 0:
		default:
			return false
		}
	}

	return true
}
