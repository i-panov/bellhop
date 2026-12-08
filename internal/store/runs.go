package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
)

const (
	// runColumns — список колонок runs для всех SELECT.
	runColumns = `id, script_id, status, exit_code, started_at, finished_at, log_path, device, ip`
	// runSelect — начало выборки запуска.
	runSelect = "SELECT " + runColumns + " FROM runs "
	// defaultRunLimit — сколько запусков отдавать при limit <= 0.
	defaultRunLimit = 50
	// maxRunLimit — верхняя граница limit.
	maxRunLimit = 200
	// maxRunFieldRunes — предел device и ip в рунах: сырой User-Agent и
	// мусор из X-Forwarded-For не должны раздувать базу. Совпадает с
	// пределом имени устройства в пейринге (auth.maxDeviceNameRunes).
	maxRunFieldRunes = 64
	// pruneRunsRanked — ранжирование запусков: свежие сверху отдельно по
	// скрипту и по всей таблице.
	pruneRunsRanked = `WITH ranked AS (
		SELECT id, log_path, status,
			ROW_NUMBER() OVER (PARTITION BY script_id ORDER BY id DESC) AS script_rank,
			ROW_NUMBER() OVER (ORDER BY id DESC) AS total_rank
		FROM runs) `
	// pruneRunsFilter — общее условие чистки: сверх лимитов и только
	// завершённые запуски. Активный запуск нельзя убрать из базы и потерять
	// его лог, пока процесс пишет.
	pruneRunsFilter = `(script_rank > ? OR total_rank > ?) AND status <> ?`
	// pruneRunsSelect — запуски, попадающие под чистку истории.
	pruneRunsSelect = pruneRunsRanked +
		`SELECT id, log_path FROM ranked WHERE ` + pruneRunsFilter
	// pruneRunsDelete — удаление тех же запусков.
	pruneRunsDelete = pruneRunsRanked +
		`DELETE FROM runs WHERE id IN (SELECT id FROM ranked WHERE ` + pruneRunsFilter + `)`
)

// StartRun создаёт запись о запуске в статусе running и возвращает её ID.
// Скрипт должен существовать, иначе возвращается errs.ErrNotFound. Длинные
// device и clientIP обрезаются до 64 рун: сырой User-Agent и мусор из
// X-Forwarded-For не должны раздувать базу.
func (st *Store) StartRun(ctx context.Context, scriptID int64, device, clientIP string) (int64, error) {
	res, err := st.db.ExecContext(ctx,
		`INSERT INTO runs (script_id, status, started_at, device, ip)
		 SELECT id, ?, ?, ?, ? FROM scripts WHERE id = ?`,
		scripts.StatusRunning, time.Now().UTC(),
		truncateRunes(device, maxRunFieldRunes), truncateRunes(clientIP, maxRunFieldRunes), scriptID)
	if err != nil {
		return 0, fmt.Errorf("insert run: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return 0, fmt.Errorf("script %d: %w", scriptID, errs.ErrNotFound)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("run id: %w", err)
	}
	return id, nil
}

// SetRunLogPath сохраняет путь файла лога до завершения запуска. HTTP-слой
// вызывает его сразу после создания файла: журнал доступен во время
// выполнения, а стартовая уборка не удаляет файл как осиротевший, если
// процесс упадёт. Запуск мог успеть завершиться: одинаковый путь в
// FinishRun ничего не испортит. Несуществующий запуск даёт errs.ErrNotFound,
// а не тихий no-op.
func (st *Store) SetRunLogPath(ctx context.Context, id int64, path string) error {
	if id <= 0 || path == "" {
		return fmt.Errorf("run %d log path: %w", id, errs.ErrInvalid)
	}
	res, err := st.db.ExecContext(ctx,
		`UPDATE runs SET log_path = ? WHERE id = ?`, path, id)
	if err != nil {
		return fmt.Errorf("set run %d log path: %w", id, err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("run %d log path rows affected: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("run %d: %w", id, errs.ErrNotFound)
	}

	return nil
}

// FinishRun записывает итог запуска. Завершить можно только запуск в статусе
// running, причём итоговый статус обязан быть терминальным; повторное
// завершение и отсутствующий ID дают errs.ErrNotFound.
func (st *Store) FinishRun(ctx context.Context, id int64, run *scripts.Run) error {
	if err := validateRunStatus(run.Status); err != nil {
		return fmt.Errorf("run %d: %w", id, err)
	}
	finishedAt := run.FinishedAt
	if finishedAt.IsZero() {
		finishedAt = time.Now().UTC()
	}

	// Пустой LogPath (паника до открытия файла) не должен затирать путь,
	// сохранённый SetRunLogPath в начале запуска: иначе файл станет сиротой.
	res, err := st.db.ExecContext(ctx,
		`UPDATE runs SET status = ?, exit_code = ?, finished_at = ?,
			log_path = COALESCE(NULLIF(?, ''), log_path)
		 WHERE id = ? AND status = ?`,
		run.Status, run.ExitCode, finishedAt.UTC(), run.LogPath, id, scripts.StatusRunning)
	if err != nil {
		return fmt.Errorf("update run %d: %w", id, err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("run %d: %w", id, errs.ErrNotFound)
	}
	return nil
}

// ListRuns возвращает последние запуски; scriptID = 0 означает все скрипты.
// limit <= 0 заменяется на 50, limit > 200 ограничивается 200.
func (st *Store) ListRuns(ctx context.Context, scriptID int64, limit int) ([]scripts.Run, error) {
	limit = clampRunLimit(limit)
	if scriptID == 0 {
		return st.queryRuns(ctx, runSelect+`ORDER BY id DESC LIMIT ?`, limit)
	}
	return st.queryRuns(ctx, runSelect+`WHERE script_id = ? ORDER BY id DESC LIMIT ?`, scriptID, limit)
}

// GetRun возвращает один запуск по ID.
func (st *Store) GetRun(ctx context.Context, id int64) (scripts.Run, error) {
	row := st.db.QueryRowContext(ctx, runSelect+`WHERE id = ?`, id)

	item, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return scripts.Run{}, fmt.Errorf("run %d: %w", id, errs.ErrNotFound)
	}
	if err != nil {
		return scripts.Run{}, err
	}
	return item, nil
}

// queryRuns выполняет выборку запусков и разбирает результат.
func (st *Store) queryRuns(ctx context.Context, query string, args ...any) ([]scripts.Run, error) {
	rows, err := st.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("select runs: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	list := make([]scripts.Run, 0)
	for rows.Next() {
		item, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate runs: %w", err)
	}
	return list, nil
}

// truncateRunes обрезает строку до limit рун: сырой User-Agent и мусор из
// заголовков не должны раздувать базу и ломать выдачу списков запусков.
func truncateRunes(value string, limit int) string {
	if runes := []rune(value); len(runes) > limit {
		return string(runes[:limit])
	}

	return value
}

// clampRunLimit приводит limit к допустимому диапазону.
func clampRunLimit(limit int) int {
	if limit <= 0 {
		return defaultRunLimit
	}
	if limit > maxRunLimit {
		return maxRunLimit
	}
	return limit
}

// validateRunStatus проверяет, что статус терминальный и входит в известный набор.
func validateRunStatus(status string) error {
	switch status {
	case scripts.StatusSuccess, scripts.StatusFailed, scripts.StatusTimeout, scripts.StatusCanceled:
		return nil
	default:
		return fmt.Errorf("%w: run status %q is not terminal", errs.ErrInvalid, status)
	}
}

// scanRun разбирает одну строку выборки запуска. Пустые exit_code и
// finished_at у незавершённого запуска остаются нулевыми значениями.
func scanRun(row rowScanner) (scripts.Run, error) {
	var (
		item       scripts.Run
		exitCode   sql.NullInt64
		finishedAt sql.NullTime
	)
	err := row.Scan(&item.ID, &item.ScriptID, &item.Status, &exitCode,
		&item.StartedAt, &finishedAt, &item.LogPath, &item.Device, &item.IP)
	if err != nil {
		return scripts.Run{}, fmt.Errorf("scan run: %w", err)
	}

	item.ExitCode = int(exitCode.Int64)
	if finishedAt.Valid {
		item.FinishedAt = finishedAt.Time
	}
	return item, nil
}

// MarkStaleRuns помечает запуски, оставшиеся в running после падения сервиса,
// как failed: активные запуски отслеживает только живой процесс. Возвращает
// число исправленных записей.
func (st *Store) MarkStaleRuns(ctx context.Context) (int64, error) {
	res, err := st.db.ExecContext(ctx,
		`UPDATE runs SET status = ?, exit_code = ?, finished_at = ? WHERE status = ?`,
		scripts.StatusFailed, -1, time.Now().UTC(), scripts.StatusRunning)
	if err != nil {
		return 0, fmt.Errorf("mark stale runs: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("stale runs affected: %w", err)
	}

	return affected, nil
}

// RunLogPaths возвращает пути логов всех запусков скрипта: их нужно удалить
// после каскадного удаления записи скрипта.
func (st *Store) RunLogPaths(ctx context.Context, scriptID int64) ([]string, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT log_path FROM runs WHERE script_id = ? AND log_path <> ''`, scriptID)
	if err != nil {
		return nil, fmt.Errorf("select script run logs: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	paths := make([]string, 0)
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, fmt.Errorf("scan run log path: %w", err)
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate run log paths: %w", err)
	}

	return paths, nil
}

// AllRunLogPaths возвращает множество путей логов всех запусков: по нему
// стартовая уборка отличает нужные файлы от осиротевших.
func (st *Store) AllRunLogPaths(ctx context.Context) (map[string]struct{}, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT log_path FROM runs WHERE log_path <> ''`)
	if err != nil {
		return nil, fmt.Errorf("select run log paths: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	paths := make(map[string]struct{})
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, fmt.Errorf("scan run log path: %w", err)
		}
		paths[path] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate run log paths: %w", err)
	}

	return paths, nil
}

// PruneRuns удаляет запуски сверх perScript последних на скрипт и сверх total
// последних всего. Возвращает пути логов удалённых записей: файлы удаляет
// вызывающий после коммита. Неположительные лимиты отклоняются.
func (st *Store) PruneRuns(ctx context.Context, perScript, total int) ([]string, error) {
	if perScript <= 0 || total <= 0 {
		return nil, fmt.Errorf("%w: prune limits must be positive", errs.ErrInvalid)
	}

	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin prune runs tx: %w", err)
	}
	// Откат уже зафиксированной транзакции возвращает sql.ErrTxDone и на
	// данные не влияет.
	defer func() {
		//nolint:errcheck,gosec // откат завершённой транзакции не влияет на данные
		tx.Rollback()
	}()

	paths, err := collectPrunePaths(ctx, tx, perScript, total)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, pruneRunsDelete, perScript, total, scripts.StatusRunning); err != nil {
		return nil, fmt.Errorf("delete prunable runs: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit prune runs: %w", err)
	}

	return paths, nil
}

// collectPrunePaths собирает пути логов запусков, которые удалит чистка.
func collectPrunePaths(ctx context.Context, tx *sql.Tx, perScript, total int) ([]string, error) {
	rows, err := tx.QueryContext(ctx, pruneRunsSelect, perScript, total, scripts.StatusRunning)
	if err != nil {
		return nil, fmt.Errorf("select prunable runs: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	paths := make([]string, 0)
	for rows.Next() {
		var (
			id   int64
			path string
		)
		if err := rows.Scan(&id, &path); err != nil {
			return nil, fmt.Errorf("scan prunable run: %w", err)
		}
		if path != "" {
			paths = append(paths, path)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate prunable runs: %w", err)
	}

	return paths, nil
}
