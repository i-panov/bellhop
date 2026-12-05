package metrics

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// SampleStore сохраняет закрытые бакеты истории в базу.
type SampleStore interface {
	InsertSamples(ctx context.Context, samples []Sample) (duplicates int64, err error)
}

// SeriesStore сохраняет закрытые бакеты серий датчиков в базу.
type SeriesStore interface {
	InsertSeries(ctx context.Context, samples []SeriesSample) (duplicates int64, err error)
}

// Sampler опрашивает хост раз в Interval и складывает замеры в Ring.
type Sampler struct {
	// Interval — начальный период опроса; действующий период задаёт
	// SetInterval и возвращает CurrentInterval.
	Interval time.Duration
	Ring     *Ring
	Thermal  []string
	// OnSample получает каждый замер; nil отключает подписчика. Вызывается
	// синхронно из цикла опроса.
	OnSample func(Snapshot)
	// Store — приёмник истории; nil отключает персистентность.
	Store SampleStore
	// Rolluper сводит замеры в бакеты всех разрешений истории.
	Rolluper *Rolluper
	// Sensors собирает наблюдения датчиков на каждом тике опроса; nil
	// отключает сбор серий.
	Sensors *Sensors
	// SeriesRolluper сводит наблюдения серий в бакеты 60 и 600 секунд.
	SeriesRolluper *SeriesRolluper
	// SeriesStore — приёмник истории серий; nil отключает персистентность.
	SeriesStore SeriesStore

	prev          CPUTimes
	prevSet       bool
	batches       chan []Sample
	seriesBatches chan []SeriesSample
	dropped       atomic.Int64
	seriesDropped atomic.Int64
	// intervalNanos — действующий период в наносекундах: SetInterval меняет
	// его из HTTP-обработчика, а читают цикл опроса и запись истории.
	intervalNanos atomic.Int64
	// wakeMu защищает ленивое создание канала перезагрузки.
	wakeMu sync.Mutex
	// wake будит Run после SetInterval; буфер на один сигнал склеивает
	// частые переключения, а актуальный период Run перечитывает сам.
	wake chan struct{}
}

// Источники замера и умолчания сэмплера.
const (
	// pathCPUStat — суммарные тики CPU.
	pathCPUStat = "/proc/stat"
	// pathMeminfo — память и swap.
	pathMeminfo = "/proc/meminfo"
	// pathLoadavg — средняя загрузка.
	pathLoadavg = "/proc/loadavg"
	// pathUptime — время работы хоста.
	pathUptime = "/proc/uptime"
	// pathRootFS — ФС, занятость которой считается.
	pathRootFS = "/"
	// thermalRoot — каталог sysfs с тепловыми зонами.
	thermalRoot = "/sys/class/thermal"
	// sampleInterval — период опроса по умолчанию.
	sampleInterval = 5 * time.Second
	// ringCapacity — час при минимальном допустимом периоде 2 с плюс текущий
	// замер: период настраивается из UI, фиксированные 721 слот давали бы
	// «живой час» только при 5 с.
	ringCapacity = 1801
	// batchBuffer — ёмкость канала записи истории: одна пачка в очереди.
	batchBuffer = 1
	// writeTimeout — бюджет записи пачки истории. Не зависит от периода опроса:
	// при интервале 2 с он был бы меньше busy_timeout SQLite (5 с).
	writeTimeout = 10 * time.Second
)

// NewSampler создаёт сэмплер с периодом 5 секунд, кольцом на час и набором
// бакетов истории.
func NewSampler() *Sampler {
	return &Sampler{
		Interval: sampleInterval,
		Ring:     NewRing(ringCapacity),
		Thermal:  ThermalPaths(thermalRoot),
		Rolluper: NewRolluper(),
		wake:     make(chan struct{}, 1),
	}
}

// Collect собирает один замер, кладёт его в Ring и вызывает OnSample.
// Ошибки отдельных источников не прерывают замер: поле остаётся нулевым.
func (smp *Sampler) Collect(ctx context.Context) Snapshot {
	now := time.Now()
	smp.flushRollups(ctx, now)
	smp.collectSeries(ctx, now)
	snap := Snapshot{At: now}
	snap.CPU = smp.readCPU()
	snap.Load1, snap.Load5, snap.Load15 = readLoadAvg()
	smp.fillMemory(&snap)
	snap.TempC, snap.TempOK = ReadTempC(smp.Thermal)
	smp.fillDisk(&snap)
	snap.UptimeSec = readUptime()
	if smp.Rolluper != nil {
		smp.enqueueBatches(ctx, smp.Rolluper.Add(snap))
	}
	if smp.Ring != nil {
		smp.Ring.Add(snap)
	}
	if smp.OnSample != nil {
		smp.OnSample(snap)
	}

	return snap
}

// Run опрашивает хост до отмены ctx: первый замер делается сразу, следующие —
// по тикеру с периодом Interval. Пачки истории пишет отдельная горутина,
// чтобы fsync не задерживал опрос; при остановке открытые бакеты сбрасываются
// и сохраняются до возврата.
func (smp *Sampler) Run(ctx context.Context) {
	interval := smp.interval()
	batches := make(chan []Sample, batchBuffer)
	smp.batches = batches
	seriesBatches := make(chan []SeriesSample, batchBuffer)
	smp.seriesBatches = seriesBatches
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		smp.writeLoop(ctx, batches)
	}()
	seriesDone := make(chan struct{})
	go func() {
		defer close(seriesDone)
		smp.writeSeriesLoop(ctx, seriesBatches)
	}()

	smp.Collect(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	wake := smp.wakeChan()

	for {
		select {
		case <-ctx.Done():
			smp.Stop(ctx)
			close(batches)
			close(seriesBatches)
			<-writerDone
			<-seriesDone

			return
		case <-wake:
			// SetInterval уже записал новый период: переставляем тикер без
			// перезапуска цикла, следующий замер придёт через новый период.
			ticker.Reset(smp.CurrentInterval())
		case <-ticker.C:
			smp.Collect(ctx)
		}
	}
}

// Stop закрывает все открытые бакеты и сохраняет их до закрытия хранилища.
// Run вызывает Stop при отмене ctx; отмена самой записи не обрывает, поэтому
// прямой вызов безопасен, в том числе в тестах без цикла опроса. Вызывать его
// параллельно с Collect нельзя: Rolluper не потокобезопасен.
func (smp *Sampler) Stop(ctx context.Context) {
	if smp.Rolluper != nil {
		smp.writeSamples(ctx, smp.Rolluper.FlushAll())
	}
	if smp.SeriesRolluper != nil {
		smp.writeSeries(ctx, smp.SeriesRolluper.FlushAll())
	}
}

// DroppedBatches возвращает число пачек истории, потерянных из-за занятого
// канала записи: сэмплер не блокируется на диске.
func (smp *Sampler) DroppedBatches() int64 {
	return smp.dropped.Load()
}

// DroppedSeriesBatches возвращает число потерянных пачек истории серий.
func (smp *Sampler) DroppedSeriesBatches() int64 {
	return smp.seriesDropped.Load()
}

// CurrentInterval возвращает действующий период опроса: его читает API
// настроек и применяет цикл Run после перезагрузки тикера.
func (smp *Sampler) CurrentInterval() time.Duration {
	return smp.interval()
}

// SetInterval меняет период опроса на лету. Цикл Run переставляет тикер и не
// перезапускается, поэтому SSE-поток и история следуют за новым периодом без
// разрыва соединения. Вызов до Run тоже допустим: Run сразу возьмёт новый
// период. Неположительный период сбрасывает настройку к значению по умолчанию.
func (smp *Sampler) SetInterval(period time.Duration) {
	if period <= 0 {
		period = sampleInterval
	}
	smp.intervalNanos.Store(int64(period))
	select {
	case smp.wakeChan() <- struct{}{}:
	default:
		// Сигнал уже ждёт обработки: Run всё равно перечитает последний период.
	}
}

// interval возвращает настроенный период опроса или значение по умолчанию.
func (smp *Sampler) interval() time.Duration {
	if nanos := smp.intervalNanos.Load(); nanos > 0 {
		return time.Duration(nanos)
	}
	if smp.Interval <= 0 {
		return sampleInterval
	}

	return smp.Interval
}

// wakeChan возвращает канал перезагрузки, создавая его при первом обращении:
// сэмплер может быть собран и без NewSampler.
func (smp *Sampler) wakeChan() chan struct{} {
	smp.wakeMu.Lock()
	defer smp.wakeMu.Unlock()
	if smp.wake == nil {
		smp.wake = make(chan struct{}, 1)
	}

	return smp.wake
}

// writeLoop сохраняет пачки, пока канал не закрыт. Отмена ctx не обрывает
// уже начатую запись: у каждой пачки свой таймаут.
func (smp *Sampler) writeLoop(ctx context.Context, batches <-chan []Sample) {
	for batch := range batches {
		smp.writeSamples(ctx, batch)
	}
}

// writeSamples сохраняет пачку с таймаутом Interval; ошибки и дубликаты
// только логируются, чтобы сбой диска не останавливал опрос хоста.
func (smp *Sampler) writeSamples(ctx context.Context, samples []Sample) {
	if len(samples) == 0 || smp.Store == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), max(smp.interval(), writeTimeout))
	defer cancel()
	duplicates, err := smp.Store.InsertSamples(writeCtx, samples)
	if err != nil {
		slog.Default().Warn("store metric samples", "error", err)

		return
	}
	if duplicates > 0 {
		slog.Default().Warn("metric samples already stored", "rows", duplicates)
	}
}

// enqueueBatches отдаёт пачку писателю. Если канал занят, роняется самая
// старая пачка: опрос хоста важнее истории. Вне Run (канал ещё не создан)
// пачка пишется синхронно — так работают прямые вызовы Collect в тестах.
func (smp *Sampler) enqueueBatches(ctx context.Context, samples []Sample) {
	if len(samples) == 0 || smp.Store == nil {
		return
	}
	if smp.batches == nil {
		smp.writeSamples(ctx, samples)

		return
	}
	select {
	case smp.batches <- samples:
		return
	default:
	}
	select {
	case <-smp.batches:
		smp.dropped.Add(1)
	default:
	}
	select {
	case smp.batches <- samples:
	default:
		smp.dropped.Add(1)
	}
}

// writeSeriesLoop сохраняет пачки серий, пока канал не закрыт. Отмена ctx не
// обрывает уже начатую запись: у каждой пачки свой таймаут.
func (smp *Sampler) writeSeriesLoop(ctx context.Context, batches <-chan []SeriesSample) {
	for batch := range batches {
		smp.writeSeries(ctx, batch)
	}
}

// writeSeries сохраняет пачку серий с таймаутом Interval; ошибки и дубликаты
// только логируются, чтобы сбой диска не останавливал опрос датчиков.
func (smp *Sampler) writeSeries(ctx context.Context, samples []SeriesSample) {
	if len(samples) == 0 || smp.SeriesStore == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), max(smp.interval(), writeTimeout))
	defer cancel()
	duplicates, err := smp.SeriesStore.InsertSeries(writeCtx, samples)
	if err != nil {
		slog.Default().Warn("store series samples", "error", err)

		return
	}
	if duplicates > 0 {
		slog.Default().Warn("series samples already stored", "rows", duplicates)
	}
}

// collectSeries закрывает истёкшие бакеты серий, снимает текущие наблюдения
// датчиков и складывает их в свёртку. Сбой сбора не мешает метрикам хоста.
func (smp *Sampler) collectSeries(ctx context.Context, now time.Time) {
	if smp.SeriesRolluper == nil {
		return
	}
	if closed, ok := smp.SeriesRolluper.Flush(now); ok {
		smp.enqueueSeries(ctx, closed)
	}
	if smp.Sensors == nil {
		return
	}
	// Датчики собираются в своей горутине (RunFast): здесь только быстрый
	// обмен буфером, без statfs и обхода sysfs.
	if samples := smp.SeriesRolluper.Add(now, smp.Sensors.DrainCollected()); len(samples) > 0 {
		smp.enqueueSeries(ctx, samples)
	}
}

// enqueueSeries отдаёт пачку серий писателю; занятый канал роняет самую старую
// пачку, вне Run пачка пишется синхронно — так работают прямые Collect в тестах.
func (smp *Sampler) enqueueSeries(ctx context.Context, samples []SeriesSample) {
	if len(samples) == 0 || smp.SeriesStore == nil {
		return
	}
	if smp.seriesBatches == nil {
		smp.writeSeries(ctx, samples)

		return
	}
	select {
	case smp.seriesBatches <- samples:
		return
	default:
	}
	select {
	case <-smp.seriesBatches:
		smp.seriesDropped.Add(1)
	default:
	}
	select {
	case smp.seriesBatches <- samples:
	default:
		smp.seriesDropped.Add(1)
	}
}

// flushRollups закрывает истёкшие бакеты истории и отдаёт их писателю.
// Вызывается до добавления нового замера, чтобы он попал в следующий бакет.
func (smp *Sampler) flushRollups(ctx context.Context, now time.Time) {
	if smp.Rolluper == nil {
		return
	}
	samples, ok := smp.Rolluper.Flush(now)
	if ok {
		smp.enqueueBatches(ctx, samples)
	}
}

// readCPU считает загрузку CPU по приросту тиков с прошлого замера.
func (smp *Sampler) readCPU() float64 {
	next, err := readCPUTimes()
	if err != nil {
		return 0
	}
	if !smp.prevSet {
		// Сравнивать первый замер не с чем: средняя загрузка с момента
		// загрузки хоста ввела бы в заблуждение, поэтому CPU пропускается.
		smp.prev = next
		smp.prevSet = true

		return 0
	}
	percent := CPUPercent(smp.prev, next)
	smp.prev = next

	return percent
}

// fillMemory заполняет память и swap; ошибка чтения оставляет поля нулевыми.
func (smp *Sampler) fillMemory(snap *Snapshot) {
	info, err := readMeminfo()
	if err != nil {
		return
	}
	snap.MemTotal = info.Total
	snap.SwapTotal = info.SwapTotal
	if info.Available < info.Total {
		snap.MemUsed = info.Total - info.Available
	}
	if info.SwapFree < info.SwapTotal {
		snap.SwapUsed = info.SwapTotal - info.SwapFree
	}
}

// fillDisk заполняет занятость корневой ФС по Statfs.
func (smp *Sampler) fillDisk(snap *Snapshot) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(pathRootFS, &stat); err != nil {
		return
	}
	blockSize := uint64(stat.Bsize) //nolint:gosec // Bsize — размер блока ФС, он всегда положителен.
	snap.DiskTotal = stat.Blocks * blockSize
	if stat.Bfree < stat.Blocks {
		snap.DiskUsed = (stat.Blocks - stat.Bfree) * blockSize
	}
}

// readCPUTimes читает /proc/stat и парсит суммарные тики.
func readCPUTimes() (CPUTimes, error) {
	data, err := os.ReadFile(pathCPUStat)
	if err != nil {
		return CPUTimes{}, fmt.Errorf("read stat: %w", err)
	}
	times, err := ParseCPU(bytes.NewReader(data))
	if err != nil {
		return CPUTimes{}, fmt.Errorf("parse stat: %w", err)
	}

	return times, nil
}

// readMeminfo читает /proc/meminfo.
func readMeminfo() (MemInfo, error) {
	data, err := os.ReadFile(pathMeminfo)
	if err != nil {
		return MemInfo{}, fmt.Errorf("read meminfo: %w", err)
	}
	info, err := ParseMeminfo(bytes.NewReader(data))
	if err != nil {
		return MemInfo{}, fmt.Errorf("parse meminfo: %w", err)
	}

	return info, nil
}

// readLoadAvg читает /proc/loadavg; ошибка даёт нули.
func readLoadAvg() (float64, float64, float64) {
	data, err := os.ReadFile(pathLoadavg)
	if err != nil {
		return 0, 0, 0
	}
	var load1, load5, load15 float64
	if _, err := fmt.Sscanf(string(data), "%f %f %f", &load1, &load5, &load15); err != nil {
		return 0, 0, 0
	}

	return load1, load5, load15
}

// readUptime читает время работы хоста в секундах; ошибка даёт ноль.
func readUptime() float64 {
	data, err := os.ReadFile(pathUptime)
	if err != nil {
		return 0
	}
	var seconds float64
	if _, err := fmt.Sscanf(string(data), "%f", &seconds); err != nil {
		return 0
	}

	return seconds
}
