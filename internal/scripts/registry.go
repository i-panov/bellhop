package scripts

import (
	"fmt"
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

// Registry проверяет и нормализует записи скриптов.
type Registry struct {
	roots []string
}

// NewRegistry создаёт реестр с разрешёнными корнями.
// Корни очищаются filepath.Clean, пустые и относительные отбрасываются:
// проверка пути опирается только на абсолютные каталоги, поэтому хвостовые
// слэши и элементы «.» в корнях не ломают проверку вложенности.
func NewRegistry(roots []string) *Registry {
	cleaned := make([]string, 0, len(roots))
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}

		root = filepath.Clean(root)
		if !filepath.IsAbs(root) {
			continue
		}

		cleaned = append(cleaned, root)
	}

	return &Registry{roots: cleaned}
}

// Validate проверяет запись и возвращает нормализованную копию.
// Входная запись не изменяется: путь очищается, аргументы клонируются.
func (r *Registry) Validate(in Script) (Script, error) { //nolint:gocritic // Script передаётся по значению по контракту API: Validate не меняет вход.
	out := in
	out.Name = strings.TrimSpace(in.Name)
	if out.Name == "" {
		return Script{}, fmt.Errorf("%w: script name is required", errs.ErrInvalid)
	}

	switch in.Kind {
	case KindPath:
		path, err := r.normalizePath(in.Path)
		if err != nil {
			return Script{}, err
		}

		out.Path = path
	case KindInline:
		if strings.TrimSpace(in.Inline) == "" {
			return Script{}, fmt.Errorf("%w: inline command is required", errs.ErrInvalid)
		}
	default:
		return Script{}, fmt.Errorf("%w: unknown script kind %q", errs.ErrInvalid, in.Kind)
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

// normalizePath проверяет, что путь абсолютен и лежит внутри одного из корней.
func (r *Registry) normalizePath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: script path must not contain NUL", errs.ErrInvalid)
	}

	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: script path %q must be absolute", errs.ErrInvalid, raw)
	}

	if len(r.roots) == 0 {
		return "", fmt.Errorf("%w: script path %q: no script roots configured", errs.ErrInvalid, raw)
	}

	path := filepath.Clean(raw)

	for _, root := range r.roots {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			continue
		}

		if rel == "." {
			return "", fmt.Errorf("%w: script path %q must be inside a root, not the root itself", errs.ErrInvalid, raw)
		}

		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}

		return path, nil
	}

	return "", fmt.Errorf("%w: script path %q is outside script roots", errs.ErrInvalid, raw)
}

// normalizeTimeout подставляет значение по умолчанию и ограничивает верхнюю границу.
func normalizeTimeout(sec int) (int, error) {
	if sec <= 0 {
		return defaultTimeoutSec, nil
	}

	if sec > maxTimeoutSec {
		return 0, fmt.Errorf("%w: timeout %ds exceeds %ds", errs.ErrInvalid, sec, maxTimeoutSec)
	}

	return sec, nil
}

// normalizeArgs клонирует аргументы, чтобы вызывающий код не делил с ними срез,
// и отклоняет NUL, который обрезал бы аргумент на уровне exec.
func normalizeArgs(args []string) ([]string, error) {
	cloned := slices.Clone(args)
	for _, arg := range cloned {
		if strings.ContainsRune(arg, 0) {
			return nil, fmt.Errorf("%w: script arguments must not contain NUL", errs.ErrInvalid)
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
		return "", fmt.Errorf("%w: workdir must not contain NUL", errs.ErrInvalid)
	}

	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: workdir %q must be absolute", errs.ErrInvalid, raw)
	}

	if slices.Contains(strings.Split(raw, string(filepath.Separator)), "..") {
		return "", fmt.Errorf("%w: workdir %q must not contain parent directory segments", errs.ErrInvalid, raw)
	}

	return filepath.Clean(raw), nil
}
