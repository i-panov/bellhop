package metrics

import (
	"context"
	"log/slog"
	"time"
)

// TierRetention — срок хранения истории одного разрешения.
type TierRetention struct {
	Res       int64
	Retention time.Duration
}

// SamplePruner удаляет агрегаты разрешения res старше before и сообщает время
// самой свежей точки (0 — данных нет).
type SamplePruner interface {
	PruneSamples(ctx context.Context, res, before int64) (int64, error)
	NewestSampleTs(ctx context.Context, res int64) (int64, error)
}

// SeriesPruner удаляет агрегаты серий разрешения res старше before и сообщает
// время самой свежей точки (0 — данных нет).
type SeriesPruner interface {
	PruneSeries(ctx context.Context, res int, before int64) (int64, error)
	NewestSeriesTs(ctx context.Context, res int) (int64, error)
}

const (
	// pruneInterval — период фоновой чистки истории.
	pruneInterval = 24 * time.Hour
	// pruneGuardWindow — допустимый скачок вперёд между запусками чистки.
	// Больший скачок считается сбоем часов, и разрешение пропускается.
	pruneGuardWindow = 2 * 24 * time.Hour
	// pruneGuardSeconds — pruneGuardWindow в секундах.
	pruneGuardSeconds = int64(pruneGuardWindow / time.Second)
)

// pruneFunc удаляет агрегаты одного разрешения старше before.
type pruneFunc func(ctx context.Context, res, before int64) (int64, error)

// newestFunc возвращает время самой свежей точки разрешения (0 — данных нет).
type newestFunc func(ctx context.Context, res int64) (int64, error)

// PruneLoop чистит устаревшие агрегаты метрик хоста сразу и далее раз в сутки
// до отмены ctx. Ошибки базы не останавливают цикл: следующая попытка будет
// через сутки.
func PruneLoop(ctx context.Context, pruner SamplePruner, tiers []TierRetention, logger *slog.Logger) {
	pruneLoop(ctx, func(ctx context.Context, res, before int64) (int64, error) {
		return pruner.PruneSamples(ctx, res, before)
	}, func(ctx context.Context, res int64) (int64, error) {
		return pruner.NewestSampleTs(ctx, res)
	}, tiers, "metric_samples", logger)
}

// PruneSeriesLoop чистит устаревшие агрегаты серий по тем же правилам, что и
// историю метрик хоста: отдельный набор разрешений, потому что разрешения
// 60 и 600 секунд пересекаются с таблицей metric_samples.
func PruneSeriesLoop(ctx context.Context, pruner SeriesPruner, tiers []TierRetention, logger *slog.Logger) {
	pruneLoop(ctx, func(ctx context.Context, res, before int64) (int64, error) {
		return pruner.PruneSeries(ctx, int(res), before)
	}, func(ctx context.Context, res int64) (int64, error) {
		return pruner.NewestSeriesTs(ctx, int(res))
	}, tiers, "series_samples", logger)
}

// pruneLoop — общий цикл чистки: сразу при старте и далее раз в сутки.
func pruneLoop(
	ctx context.Context,
	prune pruneFunc,
	newest newestFunc,
	tiers []TierRetention,
	table string,
	logger *slog.Logger,
) {

	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(pruneInterval)
	defer ticker.Stop()

	last := make(map[int64]int64, len(tiers))
	pruneTiersWith(ctx, prune, newest, tiers, last, time.Now(), table, logger)
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			pruneTiersWith(ctx, prune, newest, tiers, last, now, table, logger)
		}
	}
}

// pruneTiers удаляет устаревшие агрегаты каждого разрешения метрик хоста.
func pruneTiers(ctx context.Context, pruner SamplePruner, tiers []TierRetention, last map[int64]int64, now time.Time, logger *slog.Logger) {
	pruneTiersWith(ctx, func(ctx context.Context, res, before int64) (int64, error) {
		return pruner.PruneSamples(ctx, res, before)
	}, pruner.NewestSampleTs, tiers, last, now, "metric_samples", logger)
}

// pruneTiersWith удаляет устаревшие агрегаты каждого разрешения. Сбой одного
// разрешения не мешает остальным, а отмена ctx прекращает обход. Если срок
// хранения уехал вперёд больше чем на pruneGuardWindow, чистка разрешения
// пропускается: сбой часов иначе стёр бы свежую историю. Пропуск не сдвигает
// сохранённую границу, поэтому защита держится, пока часы не вернутся.
func pruneTiersWith(
	ctx context.Context,
	prune pruneFunc,
	newest newestFunc,
	tiers []TierRetention,
	last map[int64]int64,
	now time.Time,
	table string,
	logger *slog.Logger,
) {

	if logger == nil {
		logger = slog.Default()
	}
	for _, tier := range tiers {
		if ctx.Err() != nil {
			return
		}
		// Якорь — последняя сохранённая точка: сбитые часы на старте (до NTP)
		// иначе сдвинули бы границу и стёрли свежую историю.
		anchor := now
		if newestTs, err := newest(ctx, tier.Res); err != nil {
			logger.Warn("newest sample", "table", table, "res", tier.Res, "error", err)
		} else if newestTs > 0 {
			anchor = time.Unix(newestTs, 0)
		}
		before := anchor.Add(-tier.Retention).Unix()
		if previous, ok := last[tier.Res]; ok && before > previous+pruneGuardSeconds {
			logger.Warn("skip samples prune: clock stepped forward",
				"table", table, "res", tier.Res, "before", before, "previous", previous)
			continue
		}
		removed, err := prune(ctx, tier.Res, before)
		if err != nil {
			logger.Warn("prune samples", "table", table, "res", tier.Res, "error", err)
			continue
		}
		last[tier.Res] = before
		if removed > 0 {
			logger.Info("pruned samples", "table", table, "res", tier.Res, "rows", removed)
		}
	}
}
