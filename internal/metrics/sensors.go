package metrics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// RunnerFunc выполняет внешнюю команду и возвращает её stdout.
type RunnerFunc func(name string, args ...string) ([]byte, error)

// Temperature — показание температурного датчика.
type Temperature struct {
	Series string  `json:"series"`
	Label  string  `json:"label"`
	Value  float64 `json:"value"`
}

// NetworkRate — скорость интерфейса на текущем тике.
type NetworkRate struct {
	Iface    string  `json:"iface"`
	RxBps    float64 `json:"rxBps"`
	TxBps    float64 `json:"txBps"`
	Loopback bool    `json:"loopback,omitempty"`
}

// DiskUsage — занятость и объём файловой системы.
type DiskUsage struct {
	Mount      string `json:"mount"`
	UsedBytes  uint64 `json:"usedBytes"`
	TotalBytes uint64 `json:"totalBytes"`
}

// PingResult — последний результат эха до цели.
type PingResult struct {
	Target string  `json:"target"`
	RTTMs  float64 `json:"rttMs"`
	OK     bool    `json:"ok"`
}

// SmartTemp — температура накопителя по данным SMART.
type SmartTemp struct {
	Device string  `json:"device"`
	TempC  float64 `json:"tempC"`
	// Serial — серийный номер, Model — модель из smartctl -i.
	Serial string `json:"serial,omitempty"`
	Model  string `json:"model,omitempty"`
	// Kind — ssd, hdd или unknown.
	Kind string `json:"kind"`
	// Label — подпись из sensors.smart.labels.
	Label string `json:"label,omitempty"`
}

// PiState — состояние Raspberry Pi по данным vcgencmd.
type PiState struct {
	Throttled float64 `json:"throttled"`
}

// SensorSnapshot — текущий снимок датчиков для /api/sensors.
type SensorSnapshot struct {
	At           time.Time     `json:"at"`
	Temperatures []Temperature `json:"temperatures"`
	Network      []NetworkRate `json:"network"`
	Disks        []DiskUsage   `json:"disks"`
	Pings        []PingResult  `json:"pings"`
	Smart        []SmartTemp   `json:"smart"`
	Pi           *PiState      `json:"pi,omitempty"`
}

const (
	// defaultSysRoot — корень sysfs.
	defaultSysRoot = "/sys"
	// defaultProcRoot — корень procfs.
	defaultProcRoot = "/proc"
	// pingInterval — период опроса целей ping.
	pingInterval = 60 * time.Second
	// piInterval — период опроса vcgencmd.
	piInterval = 60 * time.Second
	// smartInterval — период опроса SMART.
	smartInterval = 5 * time.Minute
)

// Sensors собирает температуры, сеть, диски, ping, SMART и состояние Pi.
// Источники и внешние команды подменяемы, поэтому коллектор тестируется без
// настоящего железа. Методы Tick, PingRound, SmartRound и PiRound могут
// вызываться из разных горутин: снимок и очередь наблюдений защищены мьютексом.
type Sensors struct {
	// SysRoot — корень sysfs (по умолчанию /sys).
	SysRoot string
	// ProcRoot — корень procfs (по умолчанию /proc).
	ProcRoot string
	// Runner выполняет smartctl и vcgencmd; nil — настоящий exec.
	Runner RunnerFunc
	// LookPath ищет внешнюю команду; nil — exec.LookPath.
	LookPath func(name string) (string, error)
	// PingFn выполняет один эхо-запрос; nil — ICMP через x/net.
	PingFn func(ctx context.Context, target string, timeout time.Duration) (time.Duration, error)
	// Now — источник текущего времени для периодов; nil — time.Now.
	Now func() time.Time
	// Logger — приёмник предупреждений; nil — slog.Default().
	Logger *slog.Logger
	// PingTargets — явные цели ping; пусто — шлюз по умолчанию и 1.1.1.1.
	PingTargets []string
	// PingTimeout — ожидание ответа на один эхо-запрос.
	PingTimeout time.Duration
	// SMARTEnabled включает опрос smartctl.
	SMARTEnabled bool
	// SMARTLabels — подписи накопителей по серийнику или пути устройства.
	SMARTLabels map[string]string

	mu             sync.Mutex
	latest         SensorSnapshot
	pending        []Observation
	prevNet        map[string]netCounters
	prevNetAt      time.Time
	degraded       map[string]bool
	pingWarnedAt   time.Time
	socketWarnedAt time.Time
	// collected — наблюдения, собранные RunFast для сэмплера.
	collected    []Observation
	smartMissing bool
	piMissing    bool
}

// NewSensors создаёт коллектор с настоящими источниками и пустым снимком.
func NewSensors() *Sensors {
	return &Sensors{
		SysRoot:      defaultSysRoot,
		ProcRoot:     defaultProcRoot,
		PingTimeout:  defaultPingTimeout,
		SMARTEnabled: true,
		SMARTLabels:  map[string]string{},
		latest: SensorSnapshot{
			Temperatures: []Temperature{},
			Network:      []NetworkRate{},
			Disks:        []DiskUsage{},
			Pings:        []PingResult{},
			Smart:        []SmartTemp{},
		},
	}
}

// Snapshot возвращает копию текущего снимка; пустые списки остаются пустыми
// массивами, а не null.
func (s *Sensors) Snapshot() SensorSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := s.latest
	snapshot.Temperatures = append([]Temperature{}, s.latest.Temperatures...)
	snapshot.Network = append([]NetworkRate{}, s.latest.Network...)
	snapshot.Disks = append([]DiskUsage{}, s.latest.Disks...)
	snapshot.Pings = append([]PingResult{}, s.latest.Pings...)
	snapshot.Smart = append([]SmartTemp{}, s.latest.Smart...)
	if s.latest.Pi != nil {
		pi := *s.latest.Pi
		snapshot.Pi = &pi
	}

	return snapshot
}

// RunFast собирает быстрые датчики в отдельной горутине: statfs и обход
// hwmon могут блокироваться на зависшем диске или шине, и это не должно
// задерживать чтение /proc и SSE-поток метрик. Наблюдения копятся в collected,
// их забирает сэмплер (DrainCollected).
func (s *Sensors) RunFast(ctx context.Context, interval func() time.Duration) {
	period := interval()
	if period <= 0 {
		period = time.Second
	}
	ticker := time.NewTicker(period)
	defer ticker.Stop()

	collect := func(now time.Time) {
		observations := s.Tick(now)
		if len(observations) == 0 {
			return
		}
		s.mu.Lock()
		s.collected = append(s.collected, observations...)
		s.mu.Unlock()
	}

	collect(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			// Период меняется из UI: переставляем тикер без перезапуска.
			if next := interval(); next > 0 && next != period {
				period = next
				ticker.Reset(period)
			}
			collect(now)
		}
	}
}

// RunPeriodic опрашивает медленные источники до отмены ctx: ping и vcgencmd
// раз в минуту, SMART раз в пять минут. У каждого источника свои горутина и
// таймер: зависший smartctl не задерживает ping, а сбой одного не
// останавливает остальные.
func (s *Sensors) RunPeriodic(ctx context.Context) {
	var group sync.WaitGroup
	group.Go(func() { s.runEvery(ctx, pingInterval, s.PingRound) })
	group.Go(func() { s.runEvery(ctx, piInterval, s.PiRound) })
	group.Go(func() { s.runEvery(ctx, smartInterval, s.SmartRound) })
	group.Wait()
}

func (s *Sensors) Tick(now time.Time) []Observation {
	if now.IsZero() {
		now = s.now()
	}
	temperatures := s.temperatures()
	rates, networkObservations := s.networkRates(now)
	disks, diskObservations := s.disks()

	observations := make([]Observation, 0, len(temperatures)+len(networkObservations)+len(diskObservations))
	for _, temperature := range temperatures {
		observations = append(observations, Observation{
			Series: temperature.Series,
			Value:  temperature.Value,
			At:     now,
		})
	}
	observations = append(observations, networkObservations...)
	observations = append(observations, diskObservations...)
	for index := range observations {
		observations[index].At = now
	}

	s.mu.Lock()
	s.latest.At = now
	s.latest.Temperatures = temperatures
	s.latest.Network = rates
	s.latest.Disks = disks
	observations = append(observations, s.pending...)
	s.pending = nil
	s.mu.Unlock()

	return mergeObservations(observations)
}

// DrainCollected отдаёт накопленные RunFast наблюдения и очищает буфер.
func (s *Sensors) DrainCollected() []Observation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.collected) == 0 {
		return nil
	}
	observations := mergeObservations(s.collected)
	s.collected = nil

	return observations
}

// runEvery сразу выполняет опрос и далее повторяет его по таймеру до отмены
// ctx. Первый опрос не ждёт периода: снимок должен быть готов к открытию UI.
func (s *Sensors) runEvery(ctx context.Context, period time.Duration, round func(context.Context)) {
	round(ctx)
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			round(ctx)
		}
	}
}

// Tick снимает быстрые показатели (температуры, сеть, диски), обновляет снимок
// и отдаёт наблюдения для свёртки. Медленные наблюдения, накопленные ping,
// SMART и vcgencmd, тоже попадают в результат: RunFast складывает его в
// collected, а сэмплер скармливает свёртке на каждом тике.

// sysRoot возвращает корень sysfs с запасным значением по умолчанию.
func (s *Sensors) sysRoot() string {
	if s.SysRoot == "" {
		return defaultSysRoot
	}

	return s.SysRoot
}

// procRoot возвращает корень procfs с запасным значением по умолчанию.
func (s *Sensors) procRoot() string {
	if s.ProcRoot == "" {
		return defaultProcRoot
	}

	return s.ProcRoot
}

// now возвращает текущее время через подменяемый источник.
func (s *Sensors) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}

	return time.Now()
}

// logger возвращает логгер с запасным значением по умолчанию.
func (s *Sensors) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}

	return slog.Default()
}

// degrade пишет предупреждение об источнике один раз, чтобы недоступный sysfs
// или procfs не заливал лог на каждом тике.
func (s *Sensors) degrade(source string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.degraded == nil {
		s.degraded = make(map[string]bool)
	}
	if s.degraded[source] {
		return
	}
	s.degraded[source] = true
	s.logger().Warn("sensor source unavailable", "source", source, "error", err)
}

// runner возвращает исполнителя внешних команд с запасным значением.
func (s *Sensors) runner() RunnerFunc {
	if s.Runner != nil {
		return s.Runner
	}

	return execRunner
}

// hasCommand сообщает, что команда есть в PATH.
func (s *Sensors) hasCommand(name string) bool {
	lookPath := s.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	_, err := lookPath(name)

	return err == nil
}

// logMissingOnce пишет информационное сообщение об отсутствующей команде
// один раз за жизнь коллектора.
func (s *Sensors) logMissingOnce(kind string, flag *bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if *flag {
		return
	}
	*flag = true
	s.logger().Info("sensor source disabled: command not found", "source", kind)
}

const (
	// commandTimeout — предел выполнения внешней команды по умолчанию.
	commandTimeout = 10 * time.Second
)

// execRunner выполняет команду с таймаутом и возвращает stdout.
func execRunner(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	// Имена команд заданы вызовами smartctl и vcgencmd, аргументы не из сети.
	output, err := exec.CommandContext(ctx, name, args...).Output() //nolint:gosec // фиксированные команды коллектора.
	if err != nil {
		// smartctl возвращает ненулевой код и при валидном выводе (например,
		// при сработавшем атрибуте), поэтому stdout важнее кода возврата.
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if name == "smartctl" && exitErr.ExitCode()&2 != 0 {
				return output, errSmartStandby
			}
			if len(output) > 0 {
				return output, nil
			}
			if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
				return nil, fmt.Errorf("run %s: %w: %s", name, err, stderr)
			}
		}

		return nil, fmt.Errorf("run %s: %w", name, err)
	}

	return output, nil
}

// mergeObservations убирает повторы серий на одном тике: последнее значение
// важнее предыдущего, иначе среднее считалось бы по дублям.
func mergeObservations(observations []Observation) []Observation {
	merged := make([]Observation, 0, len(observations))
	index := make(map[string]int, len(observations))
	for _, observation := range observations {
		if observation.Series == "" {
			continue
		}
		if position, ok := index[observation.Series]; ok {
			merged[position].Value = observation.Value

			continue
		}
		index[observation.Series] = len(merged)
		merged = append(merged, observation)
	}

	return merged
}

// dedupeStrings убирает повторы, сохраняя порядок первого появления.
func dedupeStrings(values []string) []string {
	unique := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		unique = append(unique, value)
	}

	return unique
}
