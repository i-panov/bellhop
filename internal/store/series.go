package store

import (
	"context"
	"fmt"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/metrics"
)

const (
	// seriesInsert — вставка агрегата серии; повторный бакет с тем же ключом
	// игнорируется, чтобы откат часов не перезаписал уже сохранённую историю.
	seriesInsert = "INSERT INTO series_samples (series, res, ts, avg, max) " +
		"VALUES (?,?,?,?,?) ON CONFLICT(series, res, ts) DO NOTHING"
	// seriesHistoryQuery — выборка истории серии с бакетированием.
	seriesHistoryQuery = `SELECT ts/?*? AS bucket, AVG(avg)
		FROM series_samples WHERE series = ? AND res = ? AND ts >= ? AND ts < ?
		GROUP BY bucket ORDER BY bucket LIMIT 5000`
	// seriesPruneQuery — удаление устаревших агрегатов одного разрешения.
	seriesPruneQuery = "DELETE FROM series_samples WHERE res = ? AND ts < ?"
	// seriesNamesQuery — имена всех известных серий для выбора в UI.
	seriesNamesQuery = "SELECT DISTINCT series FROM series_samples ORDER BY series"
)

// InsertSeries сохраняет агрегаты серий одной транзакцией. Пустой срез ничего
// не делает. Дубликаты по ключу (series, res, ts) не перезаписываются; их
// число возвращается вызывающему.
func (st *Store) InsertSeries(ctx context.Context, samples []metrics.SeriesSample) (int64, error) {
	if len(samples) == 0 {
		return 0, nil
	}
	for _, sample := range samples {
		if sample.Series == "" {
			return 0, fmt.Errorf("%w: series name must not be empty", errs.ErrInvalid)
		}
		if sample.Res <= 0 {
			return 0, fmt.Errorf("%w: series resolution %d must be positive", errs.ErrInvalid, sample.Res)
		}
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin series tx: %w", err)
	}
	// Откат уже зафиксированной транзакции возвращает sql.ErrTxDone, поэтому
	// ошибку здесь игнорируем: на состояние данных она не влияет.
	defer func() {
		//nolint:errcheck,gosec // откат завершённой транзакции не влияет на данные
		tx.Rollback()
	}()

	inserted := int64(0)
	for _, sample := range samples {
		result, err := tx.ExecContext(ctx, seriesInsert,
			sample.Series, sample.Res, sample.Ts, sample.Avg, sample.Max)
		if err != nil {
			return 0, fmt.Errorf("insert series %q res=%d ts=%d: %w",
				sample.Series, sample.Res, sample.Ts, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("series rows affected: %w", err)
		}
		inserted += affected
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit series: %w", err)
	}

	return int64(len(samples)) - inserted, nil
}

// NewestSeriesTs возвращает время самой свежей точки разрешения (0 — данных нет).
func (st *Store) NewestSeriesTs(ctx context.Context, res int) (int64, error) {
	var newest int64
	if err := st.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(ts), 0) FROM series_samples WHERE res = ?`, res).Scan(&newest); err != nil {
		return 0, fmt.Errorf("newest series res=%d: %w", res, err)
	}

	return newest, nil
}

// SeriesHistory отдаёт историю серии за [from, to), сгруппированную в бакеты
// по bucket секунд. Значение точки — среднее по сохранённым агрегатам.
func (st *Store) SeriesHistory(ctx context.Context, series string, res int, from, to int64, bucket int) ([]metrics.Point, error) {
	if series == "" {
		return nil, fmt.Errorf("%w: series name must not be empty", errs.ErrInvalid)
	}
	if res <= 0 {
		return nil, fmt.Errorf("%w: history resolution %d must be positive", errs.ErrInvalid, res)
	}
	if from >= to {
		return nil, fmt.Errorf("%w: history range [%d, %d) is empty", errs.ErrInvalid, from, to)
	}
	if bucket < res {
		bucket = res
	}
	rows, err := st.db.QueryContext(ctx, seriesHistoryQuery, bucket, bucket, series, res, from, to)
	if err != nil {
		return nil, fmt.Errorf("select series samples: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	points := make([]metrics.Point, 0)
	for rows.Next() {
		var bucketTs int64
		var avg float64
		if err := rows.Scan(&bucketTs, &avg); err != nil {
			return nil, fmt.Errorf("scan series sample: %w", err)
		}
		points = append(points, metrics.Point{
			At:    time.Unix(bucketTs, 0).UTC(),
			Value: avg,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate series samples: %w", err)
	}

	return points, nil
}

// PruneSeries удаляет агрегаты разрешения res старше before и возвращает
// число удалённых строк.
func (st *Store) PruneSeries(ctx context.Context, res int, before int64) (int64, error) {
	result, err := st.db.ExecContext(ctx, seriesPruneQuery, res, before)
	if err != nil {
		return 0, fmt.Errorf("delete series samples: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("series rows affected: %w", err)
	}

	return removed, nil
}

// SeriesNames возвращает имена всех сохранённых серий в алфавитном порядке.
func (st *Store) SeriesNames(ctx context.Context) ([]string, error) {
	rows, err := st.db.QueryContext(ctx, seriesNamesQuery)
	if err != nil {
		return nil, fmt.Errorf("select series names: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan series name: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate series names: %w", err)
	}

	return names, nil
}
