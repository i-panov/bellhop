package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"bellhop/internal/store"
)

// runLogSuffix — расширение файлов логов запусков.
const runLogSuffix = ".log"

// sweepOrphanRunLogs удаляет из logDir файлы *.log, на которые не ссылается
// ни одна запись runs.log_path: они остались от запусков, чьи строки удалила
// чистка или потеряла база. Возвращает число удалённых файлов.
func sweepOrphanRunLogs(ctx context.Context, st *store.Store, logDir string, logger *slog.Logger) (int, error) {
	referenced, err := st.AllRunLogPaths(ctx)
	if err != nil {
		return 0, fmt.Errorf("read run log paths: %w", err)
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}

		return 0, fmt.Errorf("read run log dir %q: %w", logDir, err)
	}

	removed := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), runLogSuffix) {
			continue
		}
		path := filepath.Join(logDir, entry.Name())
		if _, found := referenced[path]; found {
			continue
		}
		if err := os.Remove(path); err != nil {
			logger.Warn("remove orphan run log", "path", path, "error", err)

			continue
		}
		removed++
	}
	if removed > 0 {
		logger.Info("removed orphan run logs", "logs", removed)
	}

	return removed, nil
}
