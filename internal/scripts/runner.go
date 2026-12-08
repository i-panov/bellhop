package scripts

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bellhop/internal/errs"
)

const (
	// defaultMaxConcurrent — сколько запусков разрешено одновременно, если лимит не задан.
	defaultMaxConcurrent = 3
	// defaultLogMax — предел объёма лога в байтах, если LogMax не задан: 10 МиБ.
	defaultLogMax int64 = 10 << 20
	// scanBufferInit — размер буфера чтения вывода.
	scanBufferInit = 64 << 10
	// defaultMaxLineBytes — предельная длина одной строки вывода: 8 МиБ.
	// Более длинная строка обрезается, а не роняет запуск.
	defaultMaxLineBytes = 8 << 20
	// lineTruncatedSuffix — маркер, который дописывается к обрезанной строке.
	lineTruncatedSuffix = "… (truncated)"
	// logTruncatedMarker — маркер, который пишется один раз после достижения LogMax.
	logTruncatedMarker = "--- log truncated ---\n"
	// logFileMode — права файла лога: читать и писать может только владелец.
	logFileMode os.FileMode = 0o600
	// logDirMode — права каталога логов.
	logDirMode os.FileMode = 0o750
)

var (
	// ErrAlreadyRunning — по скрипту уже идёт запуск. Ошибка оборачивает
	// errs.ErrConflict: для HTTP-слоя это конфликт с текущим состоянием (409).
	ErrAlreadyRunning = fmt.Errorf("%w: script is already running", errs.ErrConflict)
	// ErrTooManyRuns — исчерпан общий лимит одновременных запусков. Ошибка
	// тоже оборачивает errs.ErrConflict: заняты ресурсы панели, а не запись (409).
	ErrTooManyRuns = fmt.Errorf("%w: too many concurrent runs", errs.ErrConflict)
)

// Proc — запущенный процесс, абстрагированный для тестов.
type Proc struct {
	// Reader — объединённый вывод процесса (stdout и stderr).
	Reader io.ReadCloser
	// Wait ждёт завершения процесса и возвращает ошибку запуска.
	Wait func() error
	// Kill завершает процесс вместе с порождёнными им процессами.
	Kill func()
	// ExitCode возвращает код выхода; nil означает, что код неизвестен.
	ExitCode func() int
}

// Executor запускает процесс по описанию скрипта.
type Executor interface {
	// Start запускает скрипт и возвращает описатель запущенного процесса.
	Start(ctx context.Context, script Script) (Proc, error)
}

// Config — настройки раннера.
type Config struct {
	// LogDir — каталог файлов лога; пустое значение означает os.TempDir().
	LogDir string
	// LogMax — предел объёма файла лога в байтах; значение <= 0 означает 10 МиБ.
	LogMax int64
	// MaxConcurrent — предел одновременных запусков; значение <= 0 означает 3.
	MaxConcurrent int
	// MaxLineBytes — предел длины одной строки вывода; значение <= 0
	// означает 8 МиБ. Более длинная строка обрезается и помечается.
	MaxLineBytes int
}

// Runner запускает скрипты, пишет их логи и ограничивает параллелизм.
type Runner struct {
	exec   Executor
	cfg    Config
	sem    chan struct{}
	mu     sync.Mutex
	active map[int64]bool
}

// NewRunner создаёт раннер поверх исполнителя. Нулевые поля конфигурации
// заменяются значениями по умолчанию, чтобы раннер работал без настройки.
func NewRunner(exec Executor, cfg Config) *Runner {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = defaultMaxConcurrent
	}

	if cfg.LogMax <= 0 {
		cfg.LogMax = defaultLogMax
	}

	if cfg.LogDir == "" {
		cfg.LogDir = os.TempDir()
	}

	if cfg.MaxLineBytes <= 0 {
		cfg.MaxLineBytes = defaultMaxLineBytes
	}

	return &Runner{
		exec:   exec,
		cfg:    cfg,
		sem:    make(chan struct{}, cfg.MaxConcurrent),
		active: make(map[int64]bool),
	}
}

// MaxConcurrent возвращает предел одновременных запусков. HTTP-слой сверяет
// с ним число активных запусков, чтобы ответить на конфликт до старта процесса.
func (r *Runner) MaxConcurrent() int {
	return cap(r.sem)
}

// LogDir возвращает каталог, в котором раннер создаёт файлы логов. HTTP-слой
// проверяет по нему, что запись из базы указывает внутрь каталога логов.
func (r *Runner) LogDir() string {
	return r.cfg.LogDir
}

// LogMax возвращает предел объёма файла лога в байтах. HTTP-слой ограничивает
// им ответы ручки лога, чтобы настроенный run.log_max_bytes действовал и на
// чтение, а не только на запись.
func (r *Runner) LogMax() int64 {
	return r.cfg.LogMax
}

// Run запускает скрипт и возвращает итог запуска. Ошибка возвращается только
// на этапе подготовки: занятый скрипт, исчерпанный лимит, файл лога или старт
// процесса. В этих случаях Run тоже заполнен, но с терминальным failed-статусом
// и кодом -1, чтобы вызывающий код мог сразу сохранить запись о запуске.
// Поток вывода передаётся в onLine целиком, даже когда лог уже обрезан.
func (r *Runner) Run(ctx context.Context, script Script, onLine func(string)) (Run, error) { //nolint:gocritic // контракт: Script по значению.
	return r.run(ctx, script, onLine, nil)
}

// RunWithLogPath — вариант Run, который дополнительно сообщает путь файла
// лога сразу после его создания. HTTP-слой сохраняет путь в базе до старта
// процесса: журнал доступен во время выполнения, а файл не считается
// осиротевшим, если сервис упадёт до завершения запуска.
func (r *Runner) RunWithLogPath(
	ctx context.Context,
	script Script, //nolint:gocritic // контракт: Script по значению.
	onLine func(string),
	onLogPath func(string),
) (Run, error) {

	return r.run(ctx, script, onLine, onLogPath)
}

// run — общая реализация Run и RunWithLogPath.
func (r *Runner) run(
	ctx context.Context,
	script Script, //nolint:gocritic // контракт: Script по значению.
	onLine func(string),
	onLogPath func(string),
) (Run, error) {

	if err := r.acquire(script.ID); err != nil {
		return failedRun(&Run{ScriptID: script.ID, StartedAt: time.Now().UTC()}), err
	}

	defer r.release(script.ID)

	run := Run{ScriptID: script.ID, Status: StatusRunning, StartedAt: time.Now().UTC()}

	logFile, logPath, err := r.openLog(script.ID)
	if err != nil {
		return failedRun(&run), err
	}

	run.LogPath = logPath
	if onLogPath != nil {
		onLogPath(logPath)
	}

	defer logFile.Close() //nolint:errcheck // ошибка закрытия файла лога не влияет на итог запуска.

	runCtx, cancel := context.WithTimeout(ctx, runTimeout(script.TimeoutSec))
	defer cancel()

	proc, err := r.exec.Start(runCtx, script)
	if err != nil {
		if runCtx.Err() != nil {
			// Отмена пришла до старта процесса: это canceled, а не failed.
			run.Status = runStatus(ctx, runCtx, err, nil)
			run.ExitCode = -1
			run.FinishedAt = time.Now().UTC()

			return run, fmt.Errorf("start script %d: %w", script.ID, err)
		}

		return failedRun(&run), fmt.Errorf("start script %d: %w", script.ID, err)
	}

	if proc.Reader != nil {
		defer proc.Reader.Close() //nolint:errcheck // закрытие потока вывода не влияет на итог запуска.
	}

	stop := killOnDone(runCtx, proc)
	defer stop()

	sink := &logSink{writer: logFile, limit: r.cfg.LogMax}
	readErr := streamOutput(proc.Reader, sink, r.cfg.MaxLineBytes, onLine)
	waitErr := waitFor(proc)

	run.Status = runStatus(ctx, runCtx, waitErr, readErr)
	run.ExitCode = exitCode(proc)
	run.FinishedAt = time.Now().UTC()

	return run, nil
}

// acquire занимает слот запуска и отмечает скрипт активным. Проверки идут под
// одним мьютексом, поэтому два одновременных вызова не могут занять один слот.
func (r *Runner) acquire(scriptID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.active[scriptID] {
		return ErrAlreadyRunning
	}

	select {
	case r.sem <- struct{}{}:
	default:
		return ErrTooManyRuns
	}

	r.active[scriptID] = true
	return nil
}

// release освобождает слот и снимает отметку активности скрипта.
func (r *Runner) release(scriptID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.active, scriptID)
	<-r.sem
}

// openLog создаёт файл лога запуска с правами 0600.
func (r *Runner) openLog(scriptID int64) (*os.File, string, error) {
	if err := os.MkdirAll(r.cfg.LogDir, logDirMode); err != nil {
		return nil, "", fmt.Errorf("create log dir %q: %w", r.cfg.LogDir, err)
	}

	path := filepath.Join(r.cfg.LogDir, fmt.Sprintf("run-%d-%d.log", scriptID, time.Now().UnixNano()))

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, logFileMode) //nolint:gosec // путь из настроенного LogDir и ID запуска.
	if err != nil {
		return nil, path, fmt.Errorf("create log file %q: %w", path, err)
	}

	return file, path, nil
}

// logSink пишет строки лога, не превышая лимит, и запоминает первую ошибку записи.
type logSink struct {
	writer    io.Writer
	limit     int64
	written   int64
	truncated bool
	err       error
}

// writeLine пишет строку, пока объём лога меньше лимита; после этого один раз
// появляется маркер обрезки, а дальнейшие строки в лог не попадают.
func (sink *logSink) writeLine(line string) {
	if sink.err != nil {
		return
	}

	text := line + "\n"
	// Строка пишется целиком или не пишется вовсе: лог не должен превышать
	// LogMax даже на одну длинную строку (раньше переполнение было возможно).
	if sink.written+int64(len(text)) > sink.limit {
		sink.markTruncated()

		return
	}

	count, err := io.WriteString(sink.writer, text)
	sink.written += int64(count)

	if err != nil {
		sink.err = fmt.Errorf("write log: %w", err)
	}
}

// markTruncated пишет маркер обрезки ровно один раз.
func (sink *logSink) markTruncated() {
	if sink.truncated {
		return
	}

	sink.truncated = true

	if _, err := io.WriteString(sink.writer, logTruncatedMarker); err != nil {
		sink.err = fmt.Errorf("write log marker: %w", err)
	}
}

// streamOutput читает объединённый вывод построчно, отдаёт каждую строку в
// onLine и складывает её в лог. Строка длиннее maxBytes обрезается с маркером
// и не меняет статус запуска: длинный вывод одного процесса не должен
// превращаться в failed.
func streamOutput(reader io.Reader, sink *logSink, maxBytes int, onLine func(string)) error {
	if reader == nil {
		return nil
	}

	buffered := bufio.NewReaderSize(reader, scanBufferInit)
	for {
		line, err := readOutputLine(buffered, maxBytes)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read script output: %w", err)
		}
		sink.writeLine(line)

		if onLine != nil {
			onLine(line)
		}
	}

	return sink.err
}

// readOutputLine читает строку до перевода строки, не позволяя буферу вырасти
// больше maxBytes. Остаток слишком длинной строки выбрасывается до \n, а к
// результату дописывается маркер обрезки. io.EOF без данных означает конец
// вывода; последняя строка без \n тоже отдаётся.
func readOutputLine(reader *bufio.Reader, maxBytes int) (string, error) {
	var (
		line      []byte
		truncated bool
	)
	for {
		fragment, err := reader.ReadSlice('\n')
		content := fragment
		if err == nil && len(content) > 0 {
			// ReadSlice с err == nil всегда заканчивается разделителем.
			content = content[:len(content)-1]
		}
		if len(content) > 0 && !truncated {
			room := maxBytes - len(line)
			if len(content) <= room {
				line = append(line, content...)
			} else {
				line = append(line, content[:max(room, 0)]...)
				truncated = true
			}
		}
		switch {
		case err == nil:
			return finishLine(line, truncated), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(line) == 0 && !truncated {
				return "", io.EOF
			}

			return finishLine(line, truncated), nil
		default:
			return "", err
		}
	}
}

// finishLine убирает перевод строки и возвращенный кареткой \r, а обрезанной
// строке дописывает маркер.
func finishLine(raw []byte, truncated bool) string {
	line := strings.TrimSuffix(string(raw), "\r")
	if truncated {
		line += lineTruncatedSuffix
	}

	return line
}

// waitFor ждёт завершения процесса; отсутствие Wait означает успешное завершение.
func waitFor(proc Proc) error {
	if proc.Wait == nil {
		return nil
	}

	return proc.Wait()
}

// exitCode возвращает код выхода процесса. Неизвестный код обозначается -1:
// он же попадает в итог запуска, если процесс не удалось дождаться.
func exitCode(proc Proc) int {
	if proc.ExitCode == nil {
		return -1
	}

	return proc.ExitCode()
}

// killOnDone убивает процесс при отмене или таймауте контекста. Возвращённая
// функция останавливает наблюдение и вызывается ровно один раз.
func killOnDone(ctx context.Context, proc Proc) func() {
	done := make(chan struct{})

	go func() {
		select {
		case <-ctx.Done():
			if proc.Kill != nil {
				proc.Kill()
			}
			// Дочерний процесс мог унаследовать трубу вывода: без закрытия
			// читателя streamOutput ждал бы EOF бесконечно.
			if proc.Reader != nil {
				//nolint:errcheck,gosec // закрытие трубы при отмене не влияет на итог запуска.
				proc.Reader.Close()
			}
		case <-done:
		}
	}()

	return func() {
		close(done)
	}
}

// runStatus выбирает терминальный статус запуска: отмена родителя важнее
// таймаута, а любая ошибка запуска или чтения вывода даёт failed.
func runStatus(parent, runCtx context.Context, waitErr, readErr error) string {
	switch {
	case parent.Err() != nil:
		return StatusCanceled
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return StatusTimeout
	case waitErr != nil, readErr != nil:
		return StatusFailed
	default:
		return StatusSuccess
	}
}

// runTimeout переводит timeout_sec в длительность; неположительное значение
// заменяется общим таймаутом запуска по умолчанию.
func runTimeout(timeoutSec int) time.Duration {
	if timeoutSec <= 0 {
		return time.Duration(defaultTimeoutSec) * time.Second
	}

	return time.Duration(timeoutSec) * time.Second
}

// failedRun достраивает запуск, который не смог стартовать: терминальный
// статус failed и код -1, чтобы вызывающий код мог сразу его сохранить.
func failedRun(run *Run) Run {
	run.Status = StatusFailed
	run.ExitCode = -1
	run.FinishedAt = time.Now().UTC()

	return *run
}
