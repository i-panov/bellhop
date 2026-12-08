package metrics

import (
	"sync"
	"time"
)

// Snapshot — один замер хоста.
type Snapshot struct {
	At        time.Time `json:"at"`
	CPU       float64   `json:"cpu"`
	Load1     float64   `json:"load1"`
	Load5     float64   `json:"load5"`
	Load15    float64   `json:"load15"`
	MemTotal  uint64    `json:"memTotal"`
	MemUsed   uint64    `json:"memUsed"`
	SwapTotal uint64    `json:"swapTotal"`
	SwapUsed  uint64    `json:"swapUsed"`
	TempC     float64   `json:"tempC"`
	// TempOK — датчик найден; false означает «нет данных», а не 0 °C.
	TempOK    bool    `json:"tempOk"`
	DiskUsed  uint64  `json:"diskUsed"`
	DiskTotal uint64  `json:"diskTotal"`
	UptimeSec float64 `json:"uptimeSec"`
}

// Ring хранит последние замеры в фиксированном буфере. Он безопасен для
// одновременного чтения из обработчиков и записи из цикла сэмплера.
type Ring struct {
	mu    sync.RWMutex
	buf   []Snapshot
	start int
	size  int
}

// NewRing создаёт кольцо на capacity замеров; ёмкость меньше единицы
// поднимается до единицы, чтобы Add не делил на ноль.
func NewRing(capacity int) *Ring {
	if capacity < 1 {
		capacity = 1
	}

	return &Ring{buf: make([]Snapshot, capacity)}
}

// Add складывает замер в кольцо, вытесняя самый старый при переполнении.
func (r *Ring) Add(s Snapshot) { //nolint:gocritic,varnamelen // s — имя из контракта; Snapshot неизменяем, копия дешевле указателя.
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) == 0 {
		return
	}
	if r.size < len(r.buf) {
		r.buf[(r.start+r.size)%len(r.buf)] = s
		r.size++

		return
	}
	r.buf[r.start] = s
	r.start = (r.start + 1) % len(r.buf)
}

// Last возвращает последний замер и признак его наличия.
func (r *Ring) Last() (Snapshot, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.size == 0 {
		return Snapshot{}, false
	}

	return r.buf[(r.start+r.size-1)%len(r.buf)], true
}

// Window возвращает копию замеров не старше d относительно последнего замера,
// от самого старого к самому новому. Окно считается от последнего замера,
// а не от текущего времени, чтобы ответ не зависел от момента чтения.
func (r *Ring) Window(d time.Duration) []Snapshot { //nolint:varnamelen // d — имя параметра окна из контракта API.
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Snapshot, 0, r.size)
	if r.size == 0 {
		return out
	}
	last := r.buf[(r.start+r.size-1)%len(r.buf)]
	cutoff := last.At.Add(-d)
	for index := range r.size {
		snap := r.buf[(r.start+index)%len(r.buf)]
		if snap.At.Before(cutoff) {
			continue
		}
		out = append(out, snap)
	}

	return out
}

// Downsample сжимает in до n бакетов, усредняя значения полей. Метка времени
// бакета — время последнего замера в нём, поэтому последняя метка in
// сохраняется. Если n <= 0 или in уже не длиннее n, возвращается in как есть.
func Downsample(in []Snapshot, n int) []Snapshot { //nolint:varnamelen // n — общепринятое имя числа бакетов.
	if n <= 0 || len(in) <= n {
		return in
	}
	out := make([]Snapshot, 0, n)
	for index := range n {
		start := index * len(in) / n
		end := (index + 1) * len(in) / n
		bucket := in[start:end]
		avg := averageSnapshot(bucket)
		avg.At = bucket[len(bucket)-1].At
		out = append(out, avg)
	}
	// Последний бакет заканчивается последним замером in, поэтому метка
	// времени в нём уже верная; присваивание фиксирует это явно.
	out[len(out)-1].At = in[len(in)-1].At

	return out
}

// averageSnapshot усредняет числовые поля бакета; время не усредняется.
func averageSnapshot(bucket []Snapshot) Snapshot {
	var (
		cpu, load1, load5, load15, temp, uptime                     float64
		memTotal, memUsed, swapTotal, swapUsed, diskUsed, diskTotal float64
	)
	for i := range bucket {
		snap := &bucket[i]
		cpu += snap.CPU
		load1 += snap.Load1
		load5 += snap.Load5
		load15 += snap.Load15
		temp += snap.TempC
		uptime += snap.UptimeSec
		memTotal += float64(snap.MemTotal)
		memUsed += float64(snap.MemUsed)
		swapTotal += float64(snap.SwapTotal)
		swapUsed += float64(snap.SwapUsed)
		diskUsed += float64(snap.DiskUsed)
		diskTotal += float64(snap.DiskTotal)
	}
	count := float64(len(bucket))

	return Snapshot{
		CPU:       cpu / count,
		Load1:     load1 / count,
		Load5:     load5 / count,
		Load15:    load15 / count,
		MemTotal:  uint64(memTotal / count),
		MemUsed:   uint64(memUsed / count),
		SwapTotal: uint64(swapTotal / count),
		SwapUsed:  uint64(swapUsed / count),
		TempC:     temp / count,
		DiskUsed:  uint64(diskUsed / count),
		DiskTotal: uint64(diskTotal / count),
		UptimeSec: uptime / count,
	}
}
