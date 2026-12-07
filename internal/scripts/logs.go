package scripts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// RemoveLogFiles удаляет файлы логов, записи о которых уже удалены из базы.
// Отсутствующий файл ошибкой не считается: его мог убрать администратор.
// Ошибки отдельных файлов объединяются, чтобы вызывающий залогировал их разом.
// Пути вне каталога dir пропускаются: повреждённая строка в базе не должна
// удалять произвольный файл.
func RemoveLogFiles(dir string, paths []string) error {
	var failures []error

	for _, path := range paths {
		if path == "" {
			continue
		}
		if !IsPathInDir(dir, path) {
			continue
		}
		if err := os.Remove(filepath.Clean(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failures = append(failures, fmt.Errorf("remove log %q: %w", path, err))
		}
	}

	return errors.Join(failures...)
}

// IsPathInDir проверяет, что абсолютный путь лежит внутри dir.
// Используется и при чтении логов, и при их удалении: повреждённая строка
// в базе не должна читать или удалять произвольный файл.
func IsPathInDir(dir, path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}

	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
