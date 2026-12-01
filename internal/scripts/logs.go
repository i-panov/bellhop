package scripts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// RemoveLogFiles удаляет файлы логов, записи о которых уже удалены из базы.
// Отсутствующий файл ошибкой не считается: его мог убрать администратор.
// Ошибки отдельных файлов объединяются, чтобы вызывающий залогировал их разом.
func RemoveLogFiles(paths []string) error {
	var failures []error

	for _, path := range paths {
		if path == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failures = append(failures, fmt.Errorf("remove log %q: %w", path, err))
		}
	}

	return errors.Join(failures...)
}
