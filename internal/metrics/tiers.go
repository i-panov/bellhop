package metrics

import (
	"slices"
	"time"
)

// HistoryRange — диапазон API истории: имя, окно и шаг выборки.
type HistoryRange struct {
	Name     string
	Duration time.Duration
	Bucket   int64
}

// Tier — разрешение истории: минимальный срок хранения и диапазоны, которые
// из него читаются.
type Tier struct {
	Res          int64
	MinRetention time.Duration
	Ranges       []HistoryRange
}

// Разрешения истории в секундах.
const (
	// Res10s — десятисекундные бакеты.
	Res10s int64 = 10
	// Res1m — минутные бакеты.
	Res1m int64 = 60
	// Res10m — десятиминутные бакеты.
	Res10m int64 = 600
	// Res1h — часовые бакеты.
	Res1h int64 = 3600
)

// Разрешения и сроки хранения истории серий датчиков.
const (
	// SeriesRes1m — минутные бакеты серий.
	SeriesRes1m int64 = 60
	// SeriesRes10m — десятиминутные бакеты серий.
	SeriesRes10m int64 = 600
	// SeriesRetention1m — срок хранения минутных агрегатов: неделя.
	SeriesRetention1m = 7 * 24 * time.Hour
	// SeriesRetention10m — срок хранения десятиминутных агрегатов: месяц.
	SeriesRetention10m = 30 * 24 * time.Hour
)

// tierTable — единственная таблица разрешений истории: срок хранения каждого
// разрешения покрывает самый длинный диапазон, который из него читается.
var tierTable = []Tier{
	{
		Res:          Res10s,
		MinRetention: time.Hour,
		Ranges:       []HistoryRange{{Name: "1h", Duration: time.Hour, Bucket: Res10s}},
	},
	{
		Res:          Res1m,
		MinRetention: 24 * time.Hour,
		Ranges: []HistoryRange{
			{Name: "8h", Duration: 8 * time.Hour, Bucket: Res1m},
			{Name: "24h", Duration: 24 * time.Hour, Bucket: 300},
		},
	},
	{
		Res:          Res10m,
		MinRetention: 30 * 24 * time.Hour,
		Ranges: []HistoryRange{
			{Name: "7d", Duration: 7 * 24 * time.Hour, Bucket: 1800},
			{Name: "30d", Duration: 30 * 24 * time.Hour, Bucket: 7200},
		},
	},
	{
		Res:          Res1h,
		MinRetention: 365 * 24 * time.Hour,
		Ranges:       []HistoryRange{{Name: "365d", Duration: 365 * 24 * time.Hour, Bucket: 86400}},
	},
}

// Tiers возвращает таблицу разрешений истории с диапазонами API.
func Tiers() []Tier {
	tiers := make([]Tier, len(tierTable))
	for index, tier := range tierTable {
		tier.Ranges = slices.Clone(tier.Ranges)
		tiers[index] = tier
	}

	return tiers
}

// SeriesTiers возвращает разрешения истории серий и сроки их хранения:
// минутные агрегаты живут неделю, десятиминутные — месяц.
func SeriesTiers() []TierRetention {
	return []TierRetention{
		{Res: SeriesRes1m, Retention: SeriesRetention1m},
		{Res: SeriesRes10m, Retention: SeriesRetention10m},
	}
}
