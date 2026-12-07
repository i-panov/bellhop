package metrics

import (
	"log/slog"
	"time"
)

// Sample — агрегат метрик за один бакет одного разрешения истории.
type Sample struct {
	Res       int64
	Ts        int64
	CPUAvg    float64
	CPUMax    float64
	MemUsed   uint64
	MemTotal  uint64
	SwapUsed  uint64
	TempAvg   float64
	TempMax   float64
	DiskUsed  uint64
	DiskTotal uint64
	Load1     float64
	Load5     float64
	Load15    float64
	UptimeSec float64
}

// Point — точка истории метрик в ответе API. Value заполняется только для
// истории серий датчиков: у метрик хоста поле остаётся нулевым и в JSON не
// попадает.
type Point struct {
	At        time.Time `json:"at"`
	CPU       float64   `json:"cpu"`
	CPUMax    float64   `json:"cpuMax"`
	MemUsed   uint64    `json:"memUsed"`
	MemTotal  uint64    `json:"memTotal"`
	TempC     float64   `json:"tempC"`
	TempMax   float64   `json:"tempMax"`
	DiskUsed  uint64    `json:"diskUsed"`
	DiskTotal uint64    `json:"diskTotal"`
	Load1     float64   `json:"load1"`
	Value     float64   `json:"value,omitempty"`
}

// Point возвращает точку истории для API: у одиночного замера пик совпадает
// с текущим значением, а поля живого потока в точку не входят.
func (s *Snapshot) Point() Point {
	return Point{
		At:        s.At,
		CPU:       s.CPU,
		CPUMax:    s.CPU,
		MemUsed:   s.MemUsed,
		MemTotal:  s.MemTotal,
		TempC:     s.TempC,
		TempMax:   s.TempC,
		DiskUsed:  s.DiskUsed,
		DiskTotal: s.DiskTotal,
		Load1:     s.Load1,
	}
}

// bucket — открытый бакет одного разрешения.
type bucket struct {
	count   int
	start   int64
	cpuSum  float64
	cpuMax  float64
	tempSum float64
	tempMax float64
	last    Snapshot
}

// Rolluper сводит замеры в бакеты всех разрешений истории. Он не
// потокобезопасен: его вызывает только цикл сэмплера.
type Rolluper struct {
	buckets []bucket
	lastAt  time.Time
}

// NewRolluper создаёт пустые бакеты для всех разрешений истории.
func NewRolluper() *Rolluper {
	return &Rolluper{buckets: make([]bucket, len(tierTable))}
}

// Add складывает замер в открытые бакеты. Если замер пришёл раньше
// предыдущего (часы шагнули назад), открытые бакеты закрываются немедленно, а
// их агрегаты возвращаются вызывающему: иначе замер дописался бы в старый
// бакет и история получила бы заниженные средние. Обычный вызов возвращает nil.
func (rp *Rolluper) Add(snap Snapshot) []Sample { //nolint:gocritic // Snapshot неизменяем: копия дешевле указателя.
	var closed []Sample
	if !rp.lastAt.IsZero() && snap.At.Before(rp.lastAt) {
		closed = rp.closeAhead(snap.At.Unix())
		slog.Default().Warn("metrics clock stepped back",
			"previous", rp.lastAt, "current", snap.At, "closed", len(closed))
	}
	rp.lastAt = snap.At
	for index := range rp.buckets {
		rp.buckets[index].add(snap, tierTable[index].Res)
	}

	return closed
}

// Flush закрывает бакеты, у которых к now истёк срок, и возвращает их
// агрегаты. Пустые бакеты в результат не попадают: разрыв остаётся разрывом.
func (rp *Rolluper) Flush(now time.Time) ([]Sample, bool) {
	samples := make([]Sample, 0, len(rp.buckets))
	for index := range rp.buckets {
		if now.Unix() < rp.buckets[index].start+tierTable[index].Res {
			continue
		}
		if sample, ok := rp.close(index); ok {
			samples = append(samples, sample)
		}
	}

	return samples, len(samples) > 0
}

// FlushAll закрывает все непустые бакеты, не дожидаясь конца интервала:
// Stop сэмплера сохраняет хвост истории до закрытия хранилища.
func (rp *Rolluper) FlushAll() []Sample {
	samples := make([]Sample, 0, len(rp.buckets))
	for index := range rp.buckets {
		if sample, ok := rp.close(index); ok {
			samples = append(samples, sample)
		}
	}

	return samples
}

// closeAhead закрывает бакеты, не совпадающие с окном нового замера, но не
// повторяет ключ окна, в которое тот попадёт: иначе повторный (res, ts)
// игнорируется хранилищем и теряются новые данные.
func (rp *Rolluper) closeAhead(seconds int64) []Sample {
	var closed []Sample
	for index := range rp.buckets {
		res := tierTable[index].Res
		newStart := seconds / res * res
		open := &rp.buckets[index]
		if open.count == 0 || open.start == newStart {
			continue
		}
		if sample, ok := rp.close(index); ok {
			closed = append(closed, sample)
		}
	}

	return closed
}

// close отдаёт агрегат непустого бакета и очищает его.
func (rp *Rolluper) close(index int) (Sample, bool) {
	open := &rp.buckets[index]
	if open.count == 0 {
		return Sample{}, false
	}
	sample := open.sample(tierTable[index].Res)
	open.reset()

	return sample, true
}

// add складывает замер в бакет разрешения res; бакет начинается с замера,
// открывшего его, и хранит последний замер для значений-калибровок.
func (b *bucket) add(snap Snapshot, res int64) { //nolint:gocritic // Snapshot неизменяем: копия дешевле указателя.
	if b.count == 0 {
		b.start = snap.At.Unix() / res * res
	}
	b.count++
	b.cpuSum += snap.CPU
	b.cpuMax = max(b.cpuMax, snap.CPU)
	b.tempSum += snap.TempC
	b.tempMax = max(b.tempMax, snap.TempC)
	b.last = snap
}

// sample собирает агрегат бакета: CPU и температура усредняются, их пики
// сохраняются, остальные значения берутся из последнего замера.
func (b *bucket) sample(res int64) Sample {
	count := float64(b.count)

	return Sample{
		Res:       res,
		Ts:        b.start,
		CPUAvg:    b.cpuSum / count,
		CPUMax:    b.cpuMax,
		MemUsed:   b.last.MemUsed,
		MemTotal:  b.last.MemTotal,
		SwapUsed:  b.last.SwapUsed,
		TempAvg:   b.tempSum / count,
		TempMax:   b.tempMax,
		DiskUsed:  b.last.DiskUsed,
		DiskTotal: b.last.DiskTotal,
		Load1:     b.last.Load1,
		Load5:     b.last.Load5,
		Load15:    b.last.Load15,
		UptimeSec: b.last.UptimeSec,
	}
}

// reset очищает бакет под следующий интервал.
func (b *bucket) reset() {
	*b = bucket{}
}
