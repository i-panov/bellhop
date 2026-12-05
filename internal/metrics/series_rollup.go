package metrics

import (
	"cmp"
	"log/slog"
	"slices"
	"time"
)

// SeriesSample — агрегат одной серии за бакет одного разрешения истории.
type SeriesSample struct {
	Series string
	Res    int64
	Ts     int64
	Avg    float64
	Max    float64
}

// Observation — одно наблюдение серии. At — время измерения: медленные
// коллекторы (ping, SMART, vcgencmd) опрашиваются реже тика сэмплера, и бакет
// истории должен строиться по их времени, а не по времени следующего Tick.
type Observation struct {
	Series string
	Value  float64
	At     time.Time
}

// seriesBucket — открытый бакет одной серии одного разрешения.
type seriesBucket struct {
	series string
	start  int64
	count  int
	sum    float64
	peak   float64
}

// add складывает значение в бакет и обновляет пик.
func (b *seriesBucket) add(value float64) {
	b.count++
	b.sum += value
	b.peak = max(b.peak, value)
}

// sample собирает агрегат бакета: среднее и максимум.
func (b *seriesBucket) sample(res int64) SeriesSample {
	return SeriesSample{
		Series: b.series,
		Res:    res,
		Ts:     b.start,
		Avg:    b.sum / float64(b.count),
		Max:    b.peak,
	}
}

// seriesTier — открытые бакеты одного разрешения по именам серий.
type seriesTier struct {
	res  int64
	open map[string]*seriesBucket
}

// SeriesRolluper сводит наблюдения серий в бакеты двух разрешений (60 и 600
// секунд). Он не потокобезопасен: его вызывает только цикл сэмплера.
type SeriesRolluper struct {
	tiers  []seriesTier
	lastAt time.Time
}

// NewSeriesRolluper создаёт пустые бакеты для разрешений истории серий.
func NewSeriesRolluper() *SeriesRolluper {
	tiers := SeriesTiers()
	rolluper := &SeriesRolluper{tiers: make([]seriesTier, len(tiers))}
	for index, tier := range tiers {
		rolluper.tiers[index] = seriesTier{res: tier.Res, open: make(map[string]*seriesBucket)}
	}

	return rolluper
}

// Add складывает наблюдения в открытые бакеты. Если время шагнуло назад,
// открытые бакеты закрываются немедленно и возвращаются вызывающему, а новые
// начинаются с текущего момента: иначе замер дописался бы в старый бакет и
// история получила бы заниженные средние. Обычный вызов возвращает nil.
func (rp *SeriesRolluper) Add(now time.Time, observations []Observation) []SeriesSample {
	var closed []SeriesSample
	if !rp.lastAt.IsZero() && now.Before(rp.lastAt) {
		closed = rp.FlushAll()
		slog.Default().Warn("series clock stepped back",
			"previous", rp.lastAt, "current", now, "closed", len(closed))
	}
	rp.lastAt = now
	seconds := now.Unix()
	for _, observation := range observations {
		if observation.Series == "" {
			continue
		}
		observationSeconds := seconds
		if !observation.At.IsZero() {
			observationSeconds = observation.At.Unix()
		}
		closed = append(closed, rp.addObservation(observation, observationSeconds)...)
	}

	return sortSeriesSamples(closed)
}

// Flush закрывает бакеты, у которых к now истёк срок, и возвращает их
// агрегаты. Пустые бакеты в результат не попадают: разрыв остаётся разрывом.
func (rp *SeriesRolluper) Flush(now time.Time) ([]SeriesSample, bool) {
	samples := make([]SeriesSample, 0, len(rp.tiers))
	seconds := now.Unix()
	for index := range rp.tiers {
		tier := &rp.tiers[index]
		for series, bucket := range tier.open {
			if seconds < bucket.start+tier.res {
				continue
			}
			samples = append(samples, bucket.sample(tier.res))
			delete(tier.open, series)
		}
	}

	return sortSeriesSamples(samples), len(samples) > 0
}

// FlushAll закрывает все непустые бакеты, не дожидаясь конца интервала:
// остановка сэмплера сохраняет хвост истории до закрытия хранилища.
func (rp *SeriesRolluper) FlushAll() []SeriesSample {
	samples := make([]SeriesSample, 0, len(rp.tiers))
	for index := range rp.tiers {
		tier := &rp.tiers[index]
		for series, bucket := range tier.open {
			samples = append(samples, bucket.sample(tier.res))
			delete(tier.open, series)
		}
	}

	return sortSeriesSamples(samples)
}

// addObservation кладёт значение во все разрешения, закрывая переполненные
// бакеты этой серии.
func (rp *SeriesRolluper) addObservation(observation Observation, seconds int64) []SeriesSample {
	var closed []SeriesSample
	for index := range rp.tiers {
		tier := &rp.tiers[index]
		bucket, open := tier.open[observation.Series]
		if open && seconds >= bucket.start+tier.res {
			closed = append(closed, bucket.sample(tier.res))
			delete(tier.open, observation.Series)
			open = false
		}
		if !open {
			bucket = &seriesBucket{series: observation.Series, start: seconds / tier.res * tier.res}
			tier.open[observation.Series] = bucket
		}
		bucket.add(observation.Value)
	}

	return closed
}

// sortSeriesSamples возвращает агрегаты в предсказуемом порядке: разрешение,
// метка времени, имя серии. Без сортировки порядок строк в пачке зависел бы
// от обхода карты, а история должна быть воспроизводимой.
func sortSeriesSamples(samples []SeriesSample) []SeriesSample {
	slices.SortFunc(samples, func(left, right SeriesSample) int {
		if order := cmp.Compare(left.Res, right.Res); order != 0 {
			return order
		}
		if order := cmp.Compare(left.Ts, right.Ts); order != 0 {
			return order
		}

		return cmp.Compare(left.Series, right.Series)
	})

	return samples
}
