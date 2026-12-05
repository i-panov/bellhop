package metrics

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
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

// Периоды медленных коллекторов и пределы опроса.
const (
	// defaultSysRoot — корень sysfs.
	defaultSysRoot = "/sys"
	// defaultProcRoot — корень procfs.
	defaultProcRoot = "/proc"
	// defaultPingTimeout — ожидание ответа на один эхо-запрос.
	defaultPingTimeout = 2 * time.Second
	// pingInterval — период опроса целей ping.
	pingInterval = 60 * time.Second
	// piInterval — период опроса vcgencmd.
	piInterval = 60 * time.Second
	// smartInterval — период опроса SMART.
	smartInterval = 5 * time.Minute
	// hwmonTempMilli — делитель миллиградусов hwmon до градусов.
	hwmonTempMilli = 1000
	// pingTokenLen — длина случайной метки эха для сопоставления ответа.
	pingTokenLen = 8
	// icmpProtocol — номер протокола ICMP в ParseMessage.
	icmpProtocol = 1
	// MaxPingTargets — предел числа целей ping.
	MaxPingTargets = 10
)

// realFilesystems — типы ФС, которые считаются настоящими дисками.
var realFilesystems = map[string]bool{
	"ext2":  true,
	"ext3":  true,
	"ext4":  true,
	"xfs":   true,
	"btrfs": true,
	"f2fs":  true,
	"vfat":  true,
	"zfs":   true,
}

// Ошибки опроса: они позволяют отличить отказ окружения от потери пакетов.
var (
	// errPingUnavailable — сокет ICMP не открылся (нет прав или сети).
	errPingUnavailable = errors.New("icmp socket unavailable")
	// errPingResolve — имя цели не разрешилось в адрес.
	errPingResolve = errors.New("resolve ping target")
	// errPingReply — ответ на эхо не пришёл за отведённое время.
	errPingReply = errors.New("ping reply timeout")
	// errPingSocket — временный сбой сокета (например, EMFILE): это не повод
	// считать ICMP недоступным и обрывать раунд.
	errPingSocket = errors.New("icmp socket error")
	// errSmartStandby — устройство в режиме ожидания: smartctl с -n standby
	// не раскручивает диск и возвращает код с битом 2.
	errSmartStandby = errors.New("smart device is in standby")
)

// netCounters — счётчики байтов одного интерфейса из /proc/net/dev.
type netCounters struct {
	name string
	rx   uint64
	tx   uint64
}

// mountEntry — строка /proc/mounts с точкой монтирования и типом ФС.
type mountEntry struct {
	device string
	mount  string
	fstype string
}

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

// Tick снимает быстрые показатели (температуры, сеть, диски), обновляет снимок
// и отдаёт наблюдения для свёртки. Медленные наблюдения, накопленные ping,
// SMART и vcgencmd, тоже попадают в результат: RunFast складывает его в
// collected, а сэмплер скармливает свёртке на каждом тике.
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

// temperatures читает hwmon и тепловые зоны sysfs, пропуская нечитаемое.
func (s *Sensors) temperatures() []Temperature {
	temperatures := make([]Temperature, 0)
	hwmonRoot := filepath.Join(s.sysRoot(), "class", "hwmon")
	hwmon, err := readHwmonTemps(hwmonRoot)
	if err != nil {
		s.degrade("sys hwmon", err)
	} else {
		temperatures = append(temperatures, hwmon...)
	}
	thermalRoot := filepath.Join(s.sysRoot(), "class", "thermal")
	temperatures = append(temperatures, readThermalTemps(thermalRoot)...)

	return dedupeTemperatures(temperatures)
}

// networkRates считает скорости по приросту счётчиков /proc/net/dev.
func (s *Sensors) networkRates(now time.Time) ([]NetworkRate, []Observation) {
	data, err := os.ReadFile(filepath.Join(s.procRoot(), "net", "dev"))
	if err != nil {
		s.degrade("proc net dev", err)

		return nil, nil
	}
	counters, err := parseNetDev(bytes.NewReader(data))
	if err != nil {
		s.degrade("proc net dev", err)

		return nil, nil
	}

	s.mu.Lock()
	previous := s.prevNet
	previousAt := s.prevNetAt
	s.mu.Unlock()

	elapsed := now.Sub(previousAt).Seconds()
	next := make(map[string]netCounters, len(counters))
	rates := make([]NetworkRate, 0, len(counters))
	observations := make([]Observation, 0, 2*len(counters))
	for _, current := range counters {
		next[current.name] = current
		if !s.interfaceUp(current.name) {
			continue
		}
		if ephemeralInterface(current.name) {
			// veth/docker/bridge-интерфейсы меняют имя при каждом запуске
			// контейнера: их ряды только мусорят историю и выбор датчиков.
			continue
		}
		rate := NetworkRate{Iface: current.name, Loopback: current.name == "lo"}
		old, known := previous[current.name]
		// Сброс счётчика (перезапуск интерфейса или обёртка) не даёт скорости:
		// дельта отрицательная, и писать её как ноль было бы ложью.
		if known && elapsed > 0 && current.rx >= old.rx && current.tx >= old.tx {
			rate.RxBps = float64(current.rx-old.rx) / elapsed
			rate.TxBps = float64(current.tx-old.tx) / elapsed
			observations = append(observations,
				Observation{Series: "net." + current.name + ".rx_bps", Value: rate.RxBps},
				Observation{Series: "net." + current.name + ".tx_bps", Value: rate.TxBps},
			)
		}
		rates = append(rates, rate)
	}

	s.mu.Lock()
	s.prevNet = next
	s.prevNetAt = now
	s.mu.Unlock()
	slices.SortFunc(rates, func(left, right NetworkRate) int { return strings.Compare(left.Iface, right.Iface) })

	return rates, observations
}

// ephemeralInterface сообщает, что имя интерфейса относится к контейнерным
// или виртуальным сетям с нестабильным именем.
func ephemeralInterface(name string) bool {
	for _, prefix := range [...]string{"veth", "docker", "br-", "virbr", "vnet"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}

	return false
}

// interfaceUp сообщает, что интерфейс поднят. Если sysfs не отвечает, интерфейс
// считается поднятым: лучше показать его, чем потерять.
func (s *Sensors) interfaceUp(name string) bool {
	statePath := filepath.Join(s.sysRoot(), "class", "net", name, "operstate")
	data, err := os.ReadFile(statePath) //nolint:gosec // путь строится из корня sysfs, заданного владельцем.
	if err != nil {
		return true
	}
	state := strings.TrimSpace(string(data))

	return state == "up" || state == "unknown"
}

// disks читает /proc/mounts и снимает занятость настоящих файловых систем.
func (s *Sensors) disks() ([]DiskUsage, []Observation) {
	data, err := os.ReadFile(filepath.Join(s.procRoot(), "mounts"))
	if err != nil {
		s.degrade("proc mounts", err)

		return nil, nil
	}
	entries := parseMounts(bytes.NewReader(data))
	disks := make([]DiskUsage, 0, len(entries))
	observations := make([]Observation, 0, 2*len(entries))
	seen := make(map[syscall.Fsid]struct{}, len(entries))
	for _, entry := range entries {
		if ephemeralMount(entry.mount) {
			continue
		}
		var stat syscall.Statfs_t
		if err := syscall.Statfs(entry.mount, &stat); err != nil {
			continue
		}
		// Один ФС может быть смонтирован несколько раз (bind-mount, btrfs-
		// субтома): показываем его один раз по первому монтированию.
		if fsid := stat.Fsid; fsid != (syscall.Fsid{}) {
			if _, duplicate := seen[fsid]; duplicate {
				continue
			}
			seen[fsid] = struct{}{}
		}
		blockSize := uint64(stat.Bsize) //nolint:gosec // Bsize — размер блока ФС, он всегда положителен.
		total := stat.Blocks * blockSize
		var used uint64
		if stat.Bfree < stat.Blocks {
			used = (stat.Blocks - stat.Bfree) * blockSize
		}
		disks = append(disks, DiskUsage{Mount: entry.mount, UsedBytes: used, TotalBytes: total})
		observations = append(observations,
			Observation{Series: "disk." + entry.mount + ".used_bytes", Value: float64(used)},
			Observation{Series: "disk." + entry.mount + ".total_bytes", Value: float64(total)},
		)
	}

	return disks, observations
}

// ephemeralMount сообщает, что точка монтирования принадлежит временной
// сборке контейнера и не должна попадать в датчики и историю.
func ephemeralMount(mount string) bool {
	return strings.Contains(mount, "/containerd-mount") ||
		strings.Contains(mount, "/buildkit-mount")
}

// pingTargets возвращает цели ping: явные из конфига или шлюз по умолчанию
// вместе с 1.1.1.1.
func (s *Sensors) pingTargets() []string {
	if len(s.PingTargets) > 0 {
		return dedupeStrings(s.PingTargets)
	}
	targets := make([]string, 0, 2)
	routePath := filepath.Join(s.procRoot(), "net", "route")
	if data, err := os.ReadFile(routePath); err == nil { //nolint:gosec // путь строится из корня procfs, заданного владельцем.
		if gateway, ok := parseDefaultGateway(bytes.NewReader(data)); ok {
			targets = append(targets, gateway)
		}
	} else {
		s.degrade("proc net route", err)
	}
	targets = append(targets, "1.1.1.1")

	return dedupeStrings(targets)
}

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

// dedupeTemperatures оставляет первый датчик для каждой серии: два hwmon
// чипа с одинаковым именем и меткой не должны двоить наблюдение.
func dedupeTemperatures(temperatures []Temperature) []Temperature {
	unique := make([]Temperature, 0, len(temperatures))
	seen := make(map[string]bool, len(temperatures))
	for _, temperature := range temperatures {
		if temperature.Series == "" || seen[temperature.Series] {
			continue
		}
		seen[temperature.Series] = true
		unique = append(unique, temperature)
	}

	return unique
}

// readHwmonTemps читает температуры всех датчиков hwmon под root.
func readHwmonTemps(root string) ([]Temperature, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read hwmon: %w", err)
	}
	temperatures := make([]Temperature, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "hwmon") {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		chip := readTrimmed(filepath.Join(dir, "name"))
		if chip == "" {
			chip = entry.Name()
		}
		inputs, err := filepath.Glob(filepath.Join(dir, "temp*_input"))
		if err != nil {
			continue
		}
		for _, input := range inputs {
			value, ok := readMilliDegrees(input)
			if !ok {
				continue
			}
			label := readTrimmed(strings.TrimSuffix(input, "_input") + "_label")
			if label == "" {
				label = strings.TrimSuffix(filepath.Base(input), "_input")
			}
			series := "temp." + chip + "." + label
			if _, duplicate := seen[series]; duplicate {
				// Два чипа с одинаковым name и меткой (типично для двух NVMe):
				// добавляем имя hwmon-каталога, чтобы не потерять датчик.
				series += "@" + entry.Name()
			}
			seen[series] = struct{}{}
			temperatures = append(temperatures, Temperature{
				Series: series,
				Label:  label,
				Value:  value,
			})
		}
	}

	return temperatures, nil
}

// readThermalTemps читает тепловые зоны sysfs по их типу.
func readThermalTemps(root string) []Temperature {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	temperatures := make([]Temperature, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "thermal_zone") {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		kind := readTrimmed(filepath.Join(dir, "type"))
		if kind == "" {
			continue
		}
		value, ok := readMilliDegrees(filepath.Join(dir, "temp"))
		if !ok {
			continue
		}
		series := "temp.thermal." + kind
		if _, duplicate := seen[series]; duplicate {
			series += "@" + entry.Name()
		}
		seen[series] = struct{}{}
		temperatures = append(temperatures, Temperature{
			Series: series,
			Label:  kind,
			Value:  value,
		})
	}

	return temperatures
}

// readMilliDegrees читает sysfs-температуру в миллиградусах и переводит в °C.
func readMilliDegrees(path string) (float64, bool) {
	data, err := os.ReadFile(path) //nolint:gosec // путь собран из каталога sysfs, заданного владельцем.
	if err != nil {
		return 0, false
	}
	millis, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, false
	}

	return float64(millis) / hwmonTempMilli, true
}

// readTrimmed читает файл и обрезает пробелы; ошибка даёт пустую строку.
func readTrimmed(path string) string {
	data, err := os.ReadFile(path) //nolint:gosec // путь собран из каталога sysfs, заданного владельцем.
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(data))
}

// parseNetDev разбирает /proc/net/dev; строки без интерфейса пропускаются.
func parseNetDev(reader io.Reader) ([]netCounters, error) {
	scanner := bufio.NewScanner(reader)
	counters := make([]netCounters, 0)
	for scanner.Scan() {
		line := scanner.Text()
		name, rest, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 9 {
			continue
		}
		rx, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		tx, err := strconv.ParseUint(fields[8], 10, 64)
		if err != nil {
			continue
		}
		counters = append(counters, netCounters{name: name, rx: rx, tx: tx})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read net dev: %w", err)
	}

	return counters, nil
}

// parseMounts разбирает /proc/mounts и оставляет настоящие файловые системы.
func parseMounts(reader io.Reader) []mountEntry {
	scanner := bufio.NewScanner(reader)
	entries := make([]mountEntry, 0)
	seen := make(map[string]bool)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		if !realFilesystems[fields[2]] {
			continue
		}
		mount := decodeMountPath(fields[1])
		if mount == "" || seen[mount] {
			continue
		}
		seen[mount] = true
		entries = append(entries, mountEntry{device: fields[0], mount: mount, fstype: fields[2]})
	}

	return entries
}

// decodeMountPath раскрывает восьмеричные escape-последовательности /proc/mounts.
func decodeMountPath(raw string) string {
	return strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	).Replace(raw)
}

// parseDefaultGateway находит шлюз маршрута по умолчанию в /proc/net/route.
func parseDefaultGateway(reader io.Reader) (string, bool) {
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 || fields[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(fields[3], 16, 32)
		if err != nil || flags&0x2 == 0 {
			continue
		}
		if gateway, ok := parseHexIPv4(fields[2]); ok {
			return gateway, true
		}
	}

	return "", false
}

// parseHexIPv4 переводит hex-адрес из /proc/net/route в текст: ядро печатает
// октеты в обратном порядке.
func parseHexIPv4(raw string) (string, bool) {
	value, err := strconv.ParseUint(raw, 16, 32)
	if err != nil {
		return "", false
	}
	//nolint:gosec // октеты ограничены маской адреса: усечение до byte безопасно.
	address := net.IPv4(byte(value), byte(value>>8), byte(value>>16), byte(value>>24))

	return address.String(), true
}
