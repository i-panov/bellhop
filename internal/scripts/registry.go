package scripts

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bellhop/internal/errs"
)

const (
	// defaultTimeoutSec — таймаут запуска, если он не задан явно.
	defaultTimeoutSec = 300
	// maxTimeoutSec — верхняя граница таймаута запуска: 24 часа.
	maxTimeoutSec = 24 * 60 * 60
)

// ValidationError — ошибка проверки записи скрипта. Сообщение предназначено
// пользователю интерфейса (HTTP-слой отдаёт его в detail), поэтому текст
// русский и не содержит служебного префикса errs.ErrInvalid.
type ValidationError struct{ Message string }

// Error возвращает текст для интерфейса.
func (e *ValidationError) Error() string { return e.Message }

// Unwrap сохраняет errors.Is(err, errs.ErrInvalid) для HTTP-слоя.
func (e *ValidationError) Unwrap() error { return errs.ErrInvalid }

// Registry проверяет и нормализует записи скриптов.
type Registry struct {
	dir string
}

// NewRegistry создаёт реестр с единственной папкой скриптов.
func NewRegistry(dir string) *Registry {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		dir = filepath.Clean(dir)
	}

	return &Registry{dir: dir}
}

// Dir возвращает настроенную папку скриптов.
func (r *Registry) Dir() string {
	return r.dir
}

// Validate проверяет запись и возвращает нормализованную копию.
// Входная запись не изменяется: путь очищается, аргументы клонируются.
func (r *Registry) Validate(in Script) (Script, error) { //nolint:gocritic // Script передаётся по значению по контракту API: Validate не меняет вход.
	out := in
	out.Name = strings.TrimSpace(in.Name)
	if out.Name == "" {
		return Script{}, &ValidationError{Message: "Укажите имя"}
	}

	switch in.Kind {
	case KindPath:
		path, err := r.normalizePath(in.Path)
		if err != nil {
			return Script{}, err
		}

		out.Path = path
	case KindInline:
		return Script{}, &ValidationError{Message: "Inline-скрипты отключены: выберите файл из папки скриптов"}
	default:
		return Script{}, &ValidationError{Message: fmt.Sprintf("Неизвестный тип скрипта %q", in.Kind)}
	}

	timeout, err := normalizeTimeout(in.TimeoutSec)
	if err != nil {
		return Script{}, err
	}

	out.TimeoutSec = timeout

	args, err := normalizeArgs(in.Args)
	if err != nil {
		return Script{}, err
	}

	out.Args = args

	workdir, err := normalizeWorkdir(in.Workdir)
	if err != nil {
		return Script{}, err
	}

	out.Workdir = workdir

	return out, nil
}

// normalizePath проверяет, что путь абсолютен, лежит прямо в папке скриптов,
// существует, не пуст и исполняем. Симлинк разрешён, если его цель — обычный
// исполняемый файл; цель может быть вне папки.
func (r *Registry) normalizePath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", &ValidationError{Message: "Путь не должен содержать нулевой байт"}
	}

	if !filepath.IsAbs(raw) {
		return "", &ValidationError{Message: fmt.Sprintf("Путь %q должен быть абсолютным", raw)}
	}

	if r.dir == "" {
		return "", &ValidationError{Message: "Не настроена папка скриптов (BELLHOP_SCRIPTS_DIR)"}
	}

	path := filepath.Clean(raw)
	if filepath.Dir(path) != r.dir {
		return "", &ValidationError{Message: fmt.Sprintf(
			"Файл должен лежать прямо в папке %s, без вложенных каталогов", r.dir)}
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", &ValidationError{Message: fmt.Sprintf("Файл %q недоступен: %v", path, err)}
	}
	if !info.Mode().IsRegular() {
		return "", &ValidationError{Message: fmt.Sprintf("Путь %q не является обычным файлом", path)}
	}
	if info.Size() == 0 {
		return "", &ValidationError{Message: fmt.Sprintf("Файл %q пуст", path)}
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", &ValidationError{Message: fmt.Sprintf(
			"Файл %q не исполняемый: нужен chmod +x", path)}
	}

	return path, nil
}

// normalizeTimeout подставляет значение по умолчанию и ограничивает верхнюю границу.
func normalizeTimeout(sec int) (int, error) {
	if sec <= 0 {
		return defaultTimeoutSec, nil
	}

	if sec > maxTimeoutSec {
		return 0, &ValidationError{Message: fmt.Sprintf("Таймаут %d с превышает предел %d с", sec, maxTimeoutSec)}
	}

	return sec, nil
}

// normalizeArgs клонирует аргументы, чтобы вызывающий код не делил с ними срез,
// и отклоняет NUL, который обрезал бы аргумент на уровне exec.
func normalizeArgs(args []string) ([]string, error) {
	cloned := slices.Clone(args)
	for _, arg := range cloned {
		if strings.ContainsRune(arg, 0) {
			return nil, &ValidationError{Message: "Аргументы не должны содержать нулевой байт"}
		}
	}

	return cloned, nil
}

// normalizeWorkdir проверяет рабочий каталог: он абсолютен и не содержит «..».
func normalizeWorkdir(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}

	if strings.ContainsRune(raw, 0) {
		return "", &ValidationError{Message: "Рабочая папка не должна содержать нулевой байт"}
	}

	if !filepath.IsAbs(raw) {
		return "", &ValidationError{Message: fmt.Sprintf("Рабочая папка %q должна быть абсолютной", raw)}
	}

	if slices.Contains(strings.Split(raw, string(filepath.Separator)), "..") {
		return "", &ValidationError{Message: fmt.Sprintf("Рабочая папка %q не должна содержать «..»", raw)}
	}

	return filepath.Clean(raw), nil
}
