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

// SamplePruner удаляет агрегаты разрешения res старше before.
type SamplePruner interface {
	PruneSamples(ctx context.Context, res, before int64) (int64, error)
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

// PruneLoop чистит устаревшие агрегаты сразу и далее раз в сутки до отмены
// ctx. Ошибки базы не останавливают цикл: следующая попытка будет через сутки.
func PruneLoop(ctx context.Context, pruner SamplePruner, tiers []TierRetention, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(pruneInterval)
	defer ticker.Stop()

	last := make(map[int64]int64, len(tiers))
	pruneTiers(ctx, pruner, tiers, last, time.Now(), logger)
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			pruneTiers(ctx, pruner, tiers, last, now, logger)
		}
	}
}

// pruneTiers удаляет устаревшие агрегаты каждого разрешения. Сбой одного
// разрешения не мешает остальным, а отмена ctx прекращает обход. Если срок
// хранения уехал вперёд больше чем на pruneGuardWindow, чистка разрешения
// пропускается: сбой часов иначе стёр бы свежую историю. Пропуск не сдвигает
// сохранённую границу, поэтому защита держится, пока часы не вернутся.
func pruneTiers(ctx context.Context, pruner SamplePruner, tiers []TierRetention, last map[int64]int64, now time.Time, logger *slog.Logger) {
	for _, tier := range tiers {
		if ctx.Err() != nil {
			return
		}
		before := now.Add(-tier.Retention).Unix()
		if previous, ok := last[tier.Res]; ok && before > previous+pruneGuardSeconds {
			logger.Warn("skip metric samples prune: clock stepped forward",
				"res", tier.Res, "before", before, "previous", previous)
			continue
		}
		removed, err := pruner.PruneSamples(ctx, tier.Res, before)
		if err != nil {
			logger.Warn("prune metric samples", "res", tier.Res, "error", err)
			continue
		}
		last[tier.Res] = before
		if removed > 0 {
			logger.Info("pruned metric samples", "res", tier.Res, "rows", removed)
		}
	}
}
