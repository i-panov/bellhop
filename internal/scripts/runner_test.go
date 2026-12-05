package scripts_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
)

var (
	// errFakeExit — ошибка завершения поддельного процесса с кодом 42.
	errFakeExit = errors.New("exit status 42")
	// errFakeKillTimeout — поддельный процесс не был убит за отведённое время.
	errFakeKillTimeout = errors.New("fake process was not killed")
)

// fakeProc — поддельный процесс: вывод пишется в трубу, а завершение и код
// выхода задаёт тест.
type fakeProc struct {
	reader io.ReadCloser
	writer *io.PipeWriter
	wait   func() error
	code   int
	killed chan struct{}
	kills  atomic.Int32
	once   sync.Once
}

// proc превращает поддельный процесс в scripts.Proc.
func (p *fakeProc) proc() scripts.Proc {
	return scripts.Proc{
		Reader:   p.reader,
		Wait:     p.wait,
		Kill:     p.kill,
		ExitCode: func() int { return p.code },
	}
}

// kill закрывает поток вывода и отмечает факт убийства процесса.
func (p *fakeProc) kill() {
	p.kills.Add(1)
	p.once.Do(func() { close(p.killed) })

	if err := p.writer.Close(); err != nil {
		return
	}
}

// fakeExecutor — Executor для тестов: отдаёт процесс с заданным выводом,
// поведением ожидания и кодом выхода.
type fakeExecutor struct {
	output   []string
	code     int
	waitErr  error
	waitFn   func(ctx context.Context, proc *fakeProc) error
	startErr error

	mu      sync.Mutex
	procs   []*fakeProc
	started chan struct{}
	once    sync.Once
}

// newFakeExecutor создаёт исполнителя, который печатает заданные строки.
func newFakeExecutor(output ...string) *fakeExecutor {
	return &fakeExecutor{output: output, started: make(chan struct{})}
}

// Start запускает поддельный процесс и отмечает первый старт для теста.
func (f *fakeExecutor) Start(ctx context.Context, _ scripts.Script) (scripts.Proc, error) { //nolint:gocritic // контракт интерфейса Executor.
	if f.startErr != nil {
		return scripts.Proc{}, f.startErr
	}

	reader, writer := io.Pipe()

	proc := &fakeProc{reader: reader, writer: writer, code: f.code, killed: make(chan struct{})}
	proc.wait = f.waitFunc(ctx, proc)

	f.mu.Lock()
	f.procs = append(f.procs, proc)
	f.mu.Unlock()

	go writeLines(writer, f.output)
	f.once.Do(func() { close(f.started) })

	return proc.proc(), nil
}

// waitFunc выбирает поведение ожидания процесса: сценарий теста или
// немедленное завершение с заданной ошибкой.
func (f *fakeExecutor) waitFunc(ctx context.Context, proc *fakeProc) func() error {
	if f.waitFn != nil {
		return func() error { return f.waitFn(ctx, proc) }
	}

	waitErr := f.waitErr

	return func() error { return waitErr }
}

// firstProc возвращает процесс первого запуска; без запуска тест падает.
func (f *fakeExecutor) firstProc(t *testing.T) *fakeProc {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.procs) == 0 {
		t.Fatal("process was not started")
	}

	return f.procs[0]
}

// writeLines печатает строки вывода и закрывает поток, чтобы сканер увидел конец.
func writeLines(writer *io.PipeWriter, lines []string) {
	for _, line := range lines {
		if _, err := io.WriteString(writer, line+"\n"); err != nil {
			break
		}
	}

	if err := writer.Close(); err != nil {
		return
	}
}

// readLog читает файл лога запуска.
func readLog(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log %q: %v", path, err)
	}

	return string(data)
}

func TestRunnerRunStreamsOutput(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor("first", "second")
	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir()})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{ID: 1, Name: "stream"}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if run.Status != scripts.StatusSuccess {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusSuccess)
	}

	if run.ExitCode != 0 {
		t.Fatalf("Run() exit code = %d, want 0", run.ExitCode)
	}

	if !slices.Equal(lines, []string{"first", "second"}) {
		t.Fatalf("Run() lines = %q, want [first second]", lines)
	}

	if run.LogPath == "" {
		t.Fatal("Run() log path is empty")
	}

	info, err := os.Stat(run.LogPath)
	if err != nil {
		t.Fatalf("stat log %q: %v", run.LogPath, err)
	}

	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("log mode = %v, want 0600", perm)
	}

	logged := readLog(t, run.LogPath)
	if !strings.Contains(logged, "first\n") || !strings.Contains(logged, "second\n") {
		t.Fatalf("log = %q, want both lines", logged)
	}

	if run.StartedAt.IsZero() || run.FinishedAt.IsZero() {
		t.Fatalf("Run() times = %v..%v, want both set", run.StartedAt, run.FinishedAt)
	}

	if run.FinishedAt.Before(run.StartedAt) {
		t.Fatalf("Run() finished %v before started %v", run.FinishedAt, run.StartedAt)
	}
}

func TestRunnerRunFailedExit(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor("boom")
	exec.code = 42
	exec.waitErr = errFakeExit

	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir()})

	run, err := runner.Run(context.Background(), scripts.Script{ID: 2}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if run.Status != scripts.StatusFailed {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusFailed)
	}

	if run.ExitCode != 42 {
		t.Fatalf("Run() exit code = %d, want 42", run.ExitCode)
	}

	if !strings.Contains(readLog(t, run.LogPath), "boom") {
		t.Fatalf("log %q does not contain output", run.LogPath)
	}
}

func TestRunnerRunTimeout(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	exec.waitFn = func(ctx context.Context, _ *fakeProc) error {
		<-ctx.Done()

		return ctx.Err()
	}

	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir()})

	started := time.Now()

	run, err := runner.Run(context.Background(), scripts.Script{ID: 3, TimeoutSec: 1}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	elapsed := time.Since(started)
	if run.Status != scripts.StatusTimeout {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusTimeout)
	}

	if elapsed < 900*time.Millisecond {
		t.Fatalf("Run() returned after %v, want about 1s", elapsed)
	}

	if elapsed > 5*time.Second {
		t.Fatalf("Run() returned after %v, want about 1s", elapsed)
	}
}

func TestRunnerRunCanceled(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	exec.waitFn = func(ctx context.Context, proc *fakeProc) error {
		select {
		case <-proc.killed:
			return ctx.Err()
		case <-time.After(10 * time.Second):
			return errFakeKillTimeout
		}
	}

	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir()})

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	run, err := runner.Run(ctx, scripts.Script{ID: 4, TimeoutSec: 30}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if run.Status != scripts.StatusCanceled {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusCanceled)
	}

	if kills := exec.firstProc(t).kills.Load(); kills == 0 {
		t.Fatal("Kill() was not called on cancellation")
	}
}

func TestRunnerCanceledBeforeStart(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	exec.startErr = context.Canceled
	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir()})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	run, err := runner.Run(ctx, scripts.Script{ID: 5, TimeoutSec: 30}, nil)
	if err == nil {
		t.Fatal("Run() error = nil, want cancellation error")
	}
	if run.Status != scripts.StatusCanceled {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusCanceled)
	}
}

func TestRunnerRejectsConcurrentSameScript(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	exec := newFakeExecutor()
	exec.waitFn = func(context.Context, *fakeProc) error {
		<-release

		return nil
	}

	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir()})

	done := make(chan error, 1)

	go func() {
		_, runErr := runner.Run(context.Background(), scripts.Script{ID: 5}, nil)
		done <- runErr
	}()

	<-exec.started

	second, err := runner.Run(context.Background(), scripts.Script{ID: 5}, nil)
	if !errors.Is(err, scripts.ErrAlreadyRunning) {
		t.Fatalf("Run() error = %v, want ErrAlreadyRunning", err)
	}

	if !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("Run() error = %v, want errors.Is(_, errs.ErrConflict)", err)
	}

	if second.Status != scripts.StatusFailed || second.LogPath != "" {
		t.Fatalf("Run() = %+v, want failed run without log", second)
	}

	close(release)

	if err := <-done; err != nil {
		t.Fatalf("first Run() error = %v", err)
	}
}

func TestRunnerRejectsTooManyRuns(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	exec := newFakeExecutor()
	exec.waitFn = func(context.Context, *fakeProc) error {
		<-release

		return nil
	}

	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir(), MaxConcurrent: 1})

	done := make(chan error, 1)

	go func() {
		_, runErr := runner.Run(context.Background(), scripts.Script{ID: 6}, nil)
		done <- runErr
	}()

	<-exec.started

	_, err := runner.Run(context.Background(), scripts.Script{ID: 7}, nil)
	if !errors.Is(err, scripts.ErrTooManyRuns) {
		t.Fatalf("Run() error = %v, want ErrTooManyRuns", err)
	}

	if !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("Run() error = %v, want errors.Is(_, errs.ErrConflict)", err)
	}

	close(release)

	if err := <-done; err != nil {
		t.Fatalf("first Run() error = %v", err)
	}
}

func TestRunnerTruncatesLog(t *testing.T) {
	t.Parallel()

	output := []string{"line one", "line two", "line three", "line four", "line five"}
	runner := scripts.NewRunner(newFakeExecutor(output...),
		scripts.Config{LogDir: t.TempDir(), LogMax: 10})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{ID: 8}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if !slices.Equal(lines, output) {
		t.Fatalf("Run() lines = %q, want every line of %q", lines, output)
	}

	logged := readLog(t, run.LogPath)

	if !strings.HasSuffix(logged, "--- log truncated ---\n") {
		t.Fatalf("log = %q, want truncated marker at the end", logged)
	}

	if count := strings.Count(logged, "--- log truncated ---"); count != 1 {
		t.Fatalf("log contains %d truncated markers, want 1", count)
	}

	if count := strings.Count(logged, "line"); count != 1 {
		t.Fatalf("log = %q, want only the lines that fit before the limit", logged)
	}
}

func TestShellExecutorInline(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("ShellExecutor relies on process groups and SIGKILL")
	}

	runner := scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{
		ID:         9,
		Kind:       scripts.KindInline,
		Inline:     `/bin/sh -c "echo hi"`,
		TimeoutSec: 10,
	}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if run.Status != scripts.StatusSuccess || run.ExitCode != 0 {
		t.Fatalf("Run() = %q/%d, want %q/0", run.Status, run.ExitCode, scripts.StatusSuccess)
	}

	if !slices.Contains(lines, "hi") {
		t.Fatalf("Run() lines = %q, want line %q", lines, "hi")
	}

	if !strings.Contains(readLog(t, run.LogPath), "hi") {
		t.Fatalf("log %q does not contain output", run.LogPath)
	}
}

func TestShellExecutorInlineCleanEnvironment(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("ShellExecutor relies on process groups and SIGKILL")
	}

	home := t.TempDir()

	profile := "echo profile-sourced\n"
	if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(profile), 0o600); err != nil {
		t.Fatalf("write bash profile: %v", err)
	}

	runner := scripts.NewRunner(scripts.ShellExecutor{RunHome: home}, scripts.Config{LogDir: t.TempDir()})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{
		ID:         12,
		Kind:       scripts.KindInline,
		Inline:     "echo inline-ok",
		TimeoutSec: 10,
	}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if run.Status != scripts.StatusSuccess {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusSuccess)
	}

	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "inline-ok") {
		t.Fatalf("Run() lines = %q, want inline output", lines)
	}

	if strings.Contains(joined, "profile-sourced") {
		t.Fatalf("inline run sourced a login profile: %q", lines)
	}

	if strings.Contains(joined, "Permission denied") || strings.Contains(joined, ".bash_profile") {
		t.Fatalf("inline run reported a profile problem: %q", lines)
	}
}

func TestShellExecutorEnvFile(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("ShellExecutor relies on process groups and SIGKILL")
	}

	envPath := filepath.Join(t.TempDir(), "script.env")

	if err := os.WriteFile(envPath, []byte("# comment\n\nBELLHOP_TEST_VALUE=from-file\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	runner := scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{
		ID:         10,
		Kind:       scripts.KindInline,
		Inline:     `printf '%s' "$BELLHOP_TEST_VALUE"`,
		EnvFile:    envPath,
		TimeoutSec: 10,
	}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if run.Status != scripts.StatusSuccess {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusSuccess)
	}

	if !slices.Contains(lines, "***") {
		t.Fatalf("Run() lines = %q, want the env value masked", lines)
	}

	logged := readLog(t, run.LogPath)
	if strings.Contains(logged, "from-file") {
		t.Fatalf("log %q leaks the env value", logged)
	}
	if !strings.Contains(logged, "***") {
		t.Fatalf("log %q does not contain the mask", logged)
	}
}

func TestShellExecutorDoesNotInheritSecrets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ShellExecutor relies on process groups and SIGKILL")
	}

	t.Setenv("BELLHOP_TEST_SECRET", "should-not-leak")
	t.Setenv("DSH_TEST_SECRET", "should-not-leak")

	runner := scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{
		ID:         13,
		Kind:       scripts.KindInline,
		Inline:     "env",
		TimeoutSec: 10,
	}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if run.Status != scripts.StatusSuccess {
		t.Fatalf("Run() status = %q, want success", run.Status)
	}

	joined := strings.Join(lines, "\n")
	for _, leaked := range []string{"BELLHOP_TEST_SECRET", "DSH_TEST_SECRET", "should-not-leak"} {
		if strings.Contains(joined, leaked) {
			t.Errorf("child environment leaks %q: %q", leaked, joined)
		}
	}
}

func TestRunnerRedactsEnvFileValues(t *testing.T) {
	t.Parallel()

	envPath := filepath.Join(t.TempDir(), "script.env")
	if err := os.WriteFile(envPath, []byte("MY_SECRET=super-secret-value\nSHORT=abc\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	runner := scripts.NewRunner(newFakeExecutor(
		"token=super-secret-value",
		"short=abc",
	), scripts.Config{LogDir: t.TempDir()})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{ID: 14, EnvFile: envPath}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !slices.Equal(lines, []string{"token=***", "short=abc"}) {
		t.Fatalf("Run() lines = %q, want masked long value and intact short one", lines)
	}

	logged := readLog(t, run.LogPath)
	if strings.Contains(logged, "super-secret-value") {
		t.Fatalf("log %q leaks the secret", logged)
	}
	if !strings.Contains(logged, "token=***") || !strings.Contains(logged, "short=abc") {
		t.Fatalf("log = %q, want masked long value and intact short one", logged)
	}
}

func TestRunnerTruncatesOversizedLine(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 2<<20)
	runner := scripts.NewRunner(newFakeExecutor(long),
		scripts.Config{LogDir: t.TempDir(), MaxLineBytes: 1 << 20})

	var lines []string

	run, err := runner.Run(context.Background(), scripts.Script{ID: 15}, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if run.Status != scripts.StatusSuccess {
		t.Fatalf("Run() status = %q, want success for a long line", run.Status)
	}
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "… (truncated)") {
		t.Fatalf("Run() lines = %d, want one truncated line", len(lines))
	}
	if got := len(lines[0]); got != 1<<20+len("… (truncated)") {
		t.Errorf("truncated line length = %d, want %d", got, 1<<20+len("… (truncated)"))
	}

	logged := readLog(t, run.LogPath)
	if !strings.Contains(logged, "… (truncated)") {
		t.Fatalf("log does not contain the truncation marker: %d bytes", len(logged))
	}
}

func TestRunnerAcceptsTwoMiBLine(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("b", 2<<20)
	runner := scripts.NewRunner(newFakeExecutor(long), scripts.Config{LogDir: t.TempDir()})

	run, err := runner.Run(context.Background(), scripts.Script{ID: 16}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if run.Status != scripts.StatusSuccess {
		t.Fatalf("Run() status = %q, want success", run.Status)
	}
	if logged := readLog(t, run.LogPath); strings.Contains(logged, "… (truncated)") {
		t.Fatalf("2 MiB line was truncated under the 8 MiB limit")
	}
}

func TestRunnerTruncatesLineAboveDefaultLimit(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("c", 8<<20+1)
	runner := scripts.NewRunner(newFakeExecutor(long), scripts.Config{LogDir: t.TempDir()})

	run, err := runner.Run(context.Background(), scripts.Script{ID: 17}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if run.Status != scripts.StatusSuccess {
		t.Fatalf("Run() status = %q, want success", run.Status)
	}
	if logged := readLog(t, run.LogPath); !strings.Contains(logged, "… (truncated)") {
		t.Fatalf("8 MiB+1 line was not truncated")
	}
}

func TestShellExecutorEnvFileMissing(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("ShellExecutor relies on process groups and SIGKILL")
	}

	runner := scripts.NewRunner(scripts.ShellExecutor{}, scripts.Config{LogDir: t.TempDir()})

	run, err := runner.Run(context.Background(), scripts.Script{
		ID:      11,
		Kind:    scripts.KindInline,
		Inline:  "true",
		EnvFile: filepath.Join(t.TempDir(), "absent.env"),
	}, nil)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Run() error = %v, want errors.Is(_, os.ErrNotExist)", err)
	}

	if run.Status != scripts.StatusFailed {
		t.Fatalf("Run() status = %q, want %q", run.Status, scripts.StatusFailed)
	}
}

// stuckExecutor держит трубу вывода открытой и не закрывает её по Kill: так
// ведёт себя процесс, чей потомок унаследовал stdout и пережил родителя.
type stuckExecutor struct {
	started chan struct{}
	writer  *io.PipeWriter
}

// Start отдаёт читателя трубы, которую Kill не закрывает.
func (e *stuckExecutor) Start(context.Context, scripts.Script) (scripts.Proc, error) {
	reader, writer := io.Pipe()
	e.writer = writer
	close(e.started)

	return scripts.Proc{
		Reader:   reader,
		Wait:     func() error { return nil },
		Kill:     func() {},
		ExitCode: func() int { return -1 },
	}, nil
}

func TestRunnerCancelClosesPipe(t *testing.T) {
	t.Parallel()

	exec := &stuckExecutor{started: make(chan struct{})}
	runner := scripts.NewRunner(exec, scripts.Config{LogDir: t.TempDir()})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type result struct {
		run scripts.Run
		err error
	}
	done := make(chan result, 1)

	go func() {
		run, err := runner.Run(ctx, scripts.Script{
			ID: 12, Kind: scripts.KindInline, Inline: "true", TimeoutSec: 30,
		}, nil)
		done <- result{run: run, err: err}
	}()

	<-exec.started
	t.Cleanup(func() { exec.writer.Close() })
	cancel()

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("Run() error = %v", got.err)
		}
		if got.run.Status != scripts.StatusCanceled {
			t.Fatalf("Run() status = %q, want %q", got.run.Status, scripts.StatusCanceled)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run() did not return: canceled run left the output pipe open")
	}
}

func TestRunWithLogPathReportsPath(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor("line")
	logDir := t.TempDir()
	runner := scripts.NewRunner(exec, scripts.Config{LogDir: logDir})

	var reported string

	run, err := runner.RunWithLogPath(context.Background(),
		scripts.Script{ID: 21, Name: "log-path"}, nil, func(path string) {
			reported = path
		})
	if err != nil {
		t.Fatalf("RunWithLogPath() error = %v", err)
	}
	if reported == "" || reported != run.LogPath {
		t.Fatalf("reported log path = %q, run.LogPath = %q", reported, run.LogPath)
	}
	if !strings.HasPrefix(reported, logDir) {
		t.Errorf("log path %q is outside log dir %q", reported, logDir)
	}
	if _, statErr := os.Stat(reported); statErr != nil {
		t.Errorf("log file %q: %v", reported, statErr)
	}
}
