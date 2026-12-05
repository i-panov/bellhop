package store

import (
	"context"
	"fmt"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/metrics"
)

const (
	// sampleColumns — колонки metric_samples в порядке INSERT.
	sampleColumns = `res, ts, cpu_avg, cpu_max, mem_used, mem_total, swap_used,
		temp_avg, temp_max, disk_used, disk_total, load1, load5, load15, uptime_sec`
	// sampleInsert — вставка агрегата; повторный бакет с тем же ключом
	// игнорируется, чтобы откат часов не перезаписал уже сохранённую историю.
	sampleInsert = "INSERT INTO metric_samples (" + sampleColumns + ") " +
		"VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(res, ts) DO NOTHING"
	// historyQuery — выборка истории с бакетированием и усреднением.
	historyQuery = `SELECT ts/?*? AS bucket, AVG(cpu_avg), MAX(cpu_max), AVG(mem_used),
		MAX(mem_total), AVG(temp_avg), MAX(temp_max), AVG(disk_used), AVG(disk_total),
		AVG(load1)
		FROM metric_samples WHERE res = ? AND ts >= ? AND ts < ?
		GROUP BY bucket ORDER BY bucket LIMIT 5000`
	// pruneSamplesQuery — удаление устаревших агрегатов одного разрешения.
	pruneSamplesQuery = "DELETE FROM metric_samples WHERE res = ? AND ts < ?"
)

// InsertSamples сохраняет агрегаты одной транзакцией: Rolluper отдаёт их
// пачкой при закрытии бакетов. Пустой срез ничего не делает. Дубликаты по
// ключу (res, ts) не перезаписываются; их число возвращается вызывающему.
func (st *Store) InsertSamples(ctx context.Context, samples []metrics.Sample) (int64, error) {
	if len(samples) == 0 {
		return 0, nil
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin samples tx: %w", err)
	}
	// Откат уже зафиксированной транзакции возвращает sql.ErrTxDone, поэтому
	// ошибку здесь игнорируем: на состояние данных она не влияет.
	defer func() {
		//nolint:errcheck,gosec // откат завершённой транзакции не влияет на данные
		tx.Rollback()
	}()

	inserted := int64(0)
	for _, sample := range samples {
		result, err := tx.ExecContext(ctx, sampleInsert,
			sample.Res, sample.Ts, sample.CPUAvg, sample.CPUMax,
			sample.MemUsed, sample.MemTotal, sample.SwapUsed,
			sample.TempAvg, sample.TempMax,
			sample.DiskUsed, sample.DiskTotal,
			sample.Load1, sample.Load5, sample.Load15, sample.UptimeSec)
		if err != nil {
			return 0, fmt.Errorf("insert sample res=%d ts=%d: %w", sample.Res, sample.Ts, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("sample rows affected: %w", err)
		}
		inserted += affected
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit samples: %w", err)
	}

	return int64(len(samples)) - inserted, nil
}

// NewestSampleTs возвращает время самой свежей сохранённой точки разрешения
// (0 — данных нет). По нему чистка якорится на данные, а не на системные
// часы: скачок вперёд на старте иначе стёр бы свежую историю.
func (st *Store) NewestSampleTs(ctx context.Context, res int64) (int64, error) {
	var newest int64
	if err := st.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(ts), 0) FROM metric_samples WHERE res = ?`, res).Scan(&newest); err != nil {
		return 0, fmt.Errorf("newest sample res=%d: %w", res, err)
	}

	return newest, nil
}

// History отдаёт историю разрешения res за [from, to), сгруппированную в
// бакеты по bucket секунд. Значения усредняются, пики берутся максимумом:
// AVG поверх уже усреднённых минутных строк — это сознательное решение, при
// котором первый и последний бакеты диапазона могут быть неполными.
func (st *Store) History(ctx context.Context, res, from, to, bucket int64) ([]metrics.Point, error) {
	if res <= 0 {
		return nil, fmt.Errorf("%w: history resolution %d must be positive", errs.ErrInvalid, res)
	}
	if from >= to {
		return nil, fmt.Errorf("%w: history range [%d, %d) is empty", errs.ErrInvalid, from, to)
	}
	if bucket < res {
		bucket = res
	}
	rows, err := st.db.QueryContext(ctx, historyQuery, bucket, bucket, res, from, to)
	if err != nil {
		return nil, fmt.Errorf("select samples: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	points := make([]metrics.Point, 0)
	for rows.Next() {
		var (
			bucketTs                            int64
			cpu, cpuMax, memUsed, memTotal      float64
			tempC, tempMax, diskUsed, diskTotal float64
			load1                               float64
		)
		if err := rows.Scan(&bucketTs, &cpu, &cpuMax, &memUsed, &memTotal,
			&tempC, &tempMax, &diskUsed, &diskTotal, &load1); err != nil {
			return nil, fmt.Errorf("scan sample: %w", err)
		}
		points = append(points, metrics.Point{
			At:        time.Unix(bucketTs, 0).UTC(),
			CPU:       cpu,
			CPUMax:    cpuMax,
			MemUsed:   bytesFromAvg(memUsed),
			MemTotal:  bytesFromAvg(memTotal),
			TempC:     tempC,
			TempMax:   tempMax,
			DiskUsed:  bytesFromAvg(diskUsed),
			DiskTotal: bytesFromAvg(diskTotal),
			Load1:     load1,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate samples: %w", err)
	}

	return points, nil
}

// PruneSamples удаляет агрегаты разрешения res старше before и возвращает
// число удалённых строк.
func (st *Store) PruneSamples(ctx context.Context, res, before int64) (int64, error) {
	result, err := st.db.ExecContext(ctx, pruneSamplesQuery, res, before)
	if err != nil {
		return 0, fmt.Errorf("delete samples: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("samples affected: %w", err)
	}

	return removed, nil
}

// bytesFromAvg переводит среднее байтовое значение в uint64; SQL отдаёт
// результат AVG как REAL, а объёмы неотрицательны.
func bytesFromAvg(value float64) uint64 {
	if value <= 0 {
		return 0
	}

	return uint64(value)
}
