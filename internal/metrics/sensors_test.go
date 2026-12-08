package metrics_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bellhop/internal/metrics"
)

// Ошибки подменных исполнителей.
var (
	// errNoReply — подменный ping не получил ответа.
	errNoReply = errors.New("no reply")
	// errUnexpectedCommand — неожиданная команда в подменном исполнителе.
	errUnexpectedCommand = errors.New("unexpected command")
)

// sensorBase — метка времени для тиков датчиков.
var sensorBase = time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

// quietSensors возвращает коллектор с подменёнными корнями и тихим логом.
func quietSensors(t *testing.T) (*metrics.Sensors, string, string) {
	t.Helper()

	sysRoot := t.TempDir()
	procRoot := t.TempDir()
	sensors := metrics.NewSensors()
	sensors.SysRoot = sysRoot
	sensors.ProcRoot = procRoot
	sensors.Logger = slog.New(slog.DiscardHandler)

	return sensors, sysRoot, procRoot
}

// writeFixture создаёт файл с содержимым внутри root.
func writeFixture(t *testing.T, root, relative, content string) {
	t.Helper()

	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir fixture %q: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write fixture %q: %v", path, err)
	}
}

// netDevLine собирает строку интерфейса с заданными счётчиками байтов.
func netDevLine(name string, rx, tx uint64) string {
	return name + ": " + itoa(rx) + " 10 0 0 0 0 0 0 " + itoa(tx) + " 20 0 0 0 0 0 0\n"
}

// itoa переводит счётчик байтов в строку.
func itoa(value uint64) string {
	return strconv.FormatUint(value, 10)
}

func TestSensorsTemperaturesFromSysfs(t *testing.T) {
	t.Parallel()

	sensors, sysRoot, _ := quietSensors(t)
	writeFixture(t, sysRoot, "class/hwmon/hwmon0/name", "coretemp\n")
	writeFixture(t, sysRoot, "class/hwmon/hwmon0/temp1_input", "48500\n")
	writeFixture(t, sysRoot, "class/hwmon/hwmon0/temp1_label", "Package id 0\n")
	writeFixture(t, sysRoot, "class/hwmon/hwmon1/name", "acpitz\n")
	writeFixture(t, sysRoot, "class/hwmon/hwmon1/temp2_input", "40000\n")
	writeFixture(t, sysRoot, "class/hwmon/hwmon1/temp3_input", "not-a-number\n")
	writeFixture(t, sysRoot, "class/thermal/thermal_zone0/type", "cpu-thermal\n")
	writeFixture(t, sysRoot, "class/thermal/thermal_zone0/temp", "55000\n")

	sensors.Tick(sensorBase)
	snapshot := sensors.Snapshot()

	want := map[string]float64{
		"temp.coretemp.Package id 0": 48.5,
		"temp.acpitz.temp2":          40,
		"temp.thermal.cpu-thermal":   55,
	}
	if len(snapshot.Temperatures) != len(want) {
		t.Fatalf("temperatures = %+v, want %d entries", snapshot.Temperatures, len(want))
	}
	for _, temperature := range snapshot.Temperatures {
		expected, ok := want[temperature.Series]
		if !ok {
			t.Errorf("unexpected series %q", temperature.Series)

			continue
		}
		if temperature.Value != expected {
			t.Errorf("series %q = %v, want %v", temperature.Series, temperature.Value, expected)
		}
	}
	if snapshot.At != sensorBase {
		t.Errorf("At = %v, want %v", snapshot.At, sensorBase)
	}
}

func TestSensorsNetworkRatesFromCounterDeltas(t *testing.T) {
	t.Parallel()

	sensors, sysRoot, procRoot := quietSensors(t)
	writeFixture(t, sysRoot, "class/net/eth0/operstate", "up\n")
	writeFixture(t, sysRoot, "class/net/lo/operstate", "unknown\n")
	writeFixture(t, sysRoot, "class/net/docker0/operstate", "down\n")
	writeFixture(t, procRoot, "net/dev", headerNetDev+
		netDevLine("lo", 1000, 2000)+
		netDevLine("eth0", 1000, 2000)+
		netDevLine("docker0", 0, 0))

	first := sensors.Tick(sensorBase)
	if hasPrefixSeries(first, "net.") {
		t.Fatalf("first tick produced network rates: %+v", first)
	}
	writeFixture(t, procRoot, "net/dev", headerNetDev+
		netDevLine("lo", 3000, 6000)+
		netDevLine("eth0", 5000, 4000)+
		netDevLine("docker0", 0, 0))
	second := sensors.Tick(sensorBase.Add(2 * time.Second))

	rates := map[string]metrics.NetworkRate{}
	for _, rate := range sensors.Snapshot().Network {
		rates[rate.Iface] = rate
	}
	if got := rates["eth0"]; got.RxBps != 2000 || got.TxBps != 1000 {
		t.Errorf("eth0 rate = %+v, want rx 2000 tx 1000", got)
	}
	if got := rates["lo"]; got.RxBps != 1000 || !got.Loopback {
		t.Errorf("lo rate = %+v, want rx 1000 and loopback mark", got)
	}
	if _, ok := rates["docker0"]; ok {
		t.Errorf("down interface docker0 is present: %+v", rates)
	}
	wantObservations := map[string]float64{
		"net.eth0.rx_bps": 2000,
		"net.eth0.tx_bps": 1000,
		"net.lo.rx_bps":   1000,
		"net.lo.tx_bps":   2000,
	}
	for _, observation := range second {
		if expected, ok := wantObservations[observation.Series]; ok && observation.Value != expected {
			t.Errorf("observation %q = %v, want %v", observation.Series, observation.Value, expected)
		}
	}
}

func TestSensorsNetworkCounterResetSkipsRate(t *testing.T) {
	t.Parallel()

	sensors, sysRoot, procRoot := quietSensors(t)
	writeFixture(t, sysRoot, "class/net/eth0/operstate", "up\n")
	writeFixture(t, procRoot, "net/dev", headerNetDev+netDevLine("eth0", 5000, 5000))
	sensors.Tick(sensorBase)

	// Счётчики сброшены: дельта отрицательная, скорость писать нельзя.
	writeFixture(t, procRoot, "net/dev", headerNetDev+netDevLine("eth0", 100, 100))
	observations := sensors.Tick(sensorBase.Add(time.Second))

	if hasPrefixSeries(observations, "net.") {
		t.Errorf("counter reset produced rates: %+v", observations)
	}
	if rate := sensors.Snapshot().Network[0]; rate.RxBps != 0 || rate.TxBps != 0 {
		t.Errorf("rate after reset = %+v, want zeros", rate)
	}
}

func TestSensorsDisksFromMounts(t *testing.T) {
	t.Parallel()

	sensors, _, procRoot := quietSensors(t)
	mount := t.TempDir()
	writeFixture(t, procRoot, "mounts",
		"/dev/sda1 "+mount+" ext4 rw,relatime 0 0\n"+
			"proc /proc proc rw 0 0\n"+
			"tmpfs /run tmpfs rw 0 0\n"+
			"/dev/sda1 "+mount+" ext4 rw 0 0\n")

	observations := sensors.Tick(sensorBase)

	disks := sensors.Snapshot().Disks
	if len(disks) != 1 || disks[0].Mount != mount {
		t.Fatalf("disks = %+v, want one mount %q", disks, mount)
	}
	if disks[0].TotalBytes == 0 || disks[0].UsedBytes > disks[0].TotalBytes {
		t.Errorf("disk usage = %+v, want plausible bytes", disks[0])
	}
	for _, series := range []string{
		"disk." + mount + ".used_bytes",
		"disk." + mount + ".total_bytes",
	} {
		if !hasSeries(observations, series) {
			t.Errorf("observation %q is missing: %+v", series, observations)
		}
	}
}

func TestSensorsPingTargetsFromDefaultRoute(t *testing.T) {
	t.Parallel()

	sensors, _, procRoot := quietSensors(t)
	writeFixture(t, procRoot, "net/route", "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n"+
		"eth0\t00000000\t0100A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n")
	var targets []string
	sensors.PingFn = func(_ context.Context, target string, _ time.Duration) (time.Duration, error) {
		targets = append(targets, target)

		return 5 * time.Millisecond, nil
	}

	sensors.PingRound(t.Context())

	if len(targets) != 2 || targets[0] != "192.168.0.1" || targets[1] != "1.1.1.1" {
		t.Fatalf("ping targets = %v, want [192.168.0.1 1.1.1.1]", targets)
	}
	pings := sensors.Snapshot().Pings
	if len(pings) != 2 || pings[0].Target != "192.168.0.1" || pings[1].Target != "1.1.1.1" {
		t.Fatalf("pings = %+v, want 192.168.0.1 and 1.1.1.1", pings)
	}
}

func TestSensorsPingDeduplicatesExplicitTargets(t *testing.T) {
	t.Parallel()

	sensors, _, _ := quietSensors(t)
	sensors.PingTargets = []string{"1.1.1.1", "1.1.1.1", "8.8.8.8"}
	sensors.PingFn = func(context.Context, string, time.Duration) (time.Duration, error) {
		return time.Millisecond, nil
	}

	sensors.PingRound(t.Context())

	if pings := sensors.Snapshot().Pings; len(pings) != 2 {
		t.Fatalf("pings = %+v, want two deduplicated targets", pings)
	}
}

func TestSensorsPingFailureIsPerTarget(t *testing.T) {
	t.Parallel()

	sensors, _, _ := quietSensors(t)
	sensors.PingTargets = []string{"192.0.2.1", "192.0.2.2"}
	sensors.PingFn = func(_ context.Context, target string, _ time.Duration) (time.Duration, error) {
		if target == "192.0.2.1" {
			return 0, errNoReply
		}

		return 10 * time.Millisecond, nil
	}

	sensors.PingRound(t.Context())
	observations := sensors.Tick(sensorBase)

	if !hasSeriesValue(observations, "ping.192.0.2.1.loss", 1) {
		t.Errorf("failed target has no loss=1 observation: %+v", observations)
	}
	if !hasSeriesValue(observations, "ping.192.0.2.2.loss", 0) {
		t.Errorf("healthy target has no loss=0 observation: %+v", observations)
	}
	if !hasSeriesValue(observations, "ping.192.0.2.2.rtt_ms", 10) {
		t.Errorf("healthy target has no rtt observation: %+v", observations)
	}
	pings := sensors.Snapshot().Pings
	if len(pings) != 2 || pings[0].OK || !pings[1].OK {
		t.Errorf("pings = %+v, want first failed and second healthy", pings)
	}
}

func TestSensorsSmartAndPiFromRunner(t *testing.T) {
	t.Parallel()

	sensors, _, procRoot := quietSensors(t)
	firstMount := t.TempDir()
	secondMount := t.TempDir()
	writeFixture(t, procRoot, "mounts",
		"/dev/sda1 "+firstMount+" ext4 rw 0 0\n"+
			"/dev/nvme0n1p2 "+secondMount+" ext4 rw 0 0\n")
	sensors.Runner = func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "vcgencmd":
			return []byte("throttled=0x50005\n"), nil
		case len(args) > 0 && args[len(args)-1] == "/dev/sda":
			return []byte("Device Model:     SSP10 512GB\nSerial Number:    SER-1\nRotation Rate:    Solid State Device\n194 Temperature_Celsius 0x0022 100 100 000 Old_age Always - 38\n"), nil
		case len(args) > 0 && args[len(args)-1] == "/dev/nvme0n1":
			return []byte("Model Number:     NVME-1\nSerial Number:    SER-2\nTemperature:                        41 Celsius\n"), nil
		default:
			return nil, errUnexpectedCommand
		}
	}
	sensors.LookPath = func(name string) (string, error) {
		return "/usr/bin/" + name, nil
	}
	sensors.SMARTLabels = map[string]string{"SER-1": "Система · SSD"}

	sensors.SmartRound(t.Context())
	sensors.PiRound(t.Context())

	smart := sensors.Snapshot().Smart
	if len(smart) != 2 || smart[0].Device != "/dev/sda" || smart[0].TempC != 38 {
		t.Fatalf("smart = %+v, want /dev/sda 38 and /dev/nvme0n1 41", smart)
	}
	if smart[0].Label != "Система · SSD" || smart[0].Model != "SSP10 512GB" ||
		smart[0].Kind != "ssd" || smart[0].Serial != "SER-1" {

		t.Errorf("smart[0] metadata = %+v", smart[0])
	}
	if smart[1].Kind != "unknown" || smart[1].Model != "NVME-1" {
		t.Errorf("smart[1] metadata = %+v", smart[1])
	}
	if smart[1].Device != "/dev/nvme0n1" || smart[1].TempC != 41 {
		t.Errorf("smart[1] = %+v, want /dev/nvme0n1 41", smart[1])
	}
	pi := sensors.Snapshot().Pi
	if pi == nil || pi.Throttled != 0x50005 {
		t.Fatalf("pi = %+v, want throttled 0x50005", pi)
	}

	observations := sensors.Tick(sensorBase)
	if !hasSeriesValue(observations, "smart./dev/sda.temp_c", 38) {
		t.Errorf("missing smart series: %+v", observations)
	}
	if !hasSeriesValue(observations, "pi.throttled", 0x50005) {
		t.Errorf("missing pi series: %+v", observations)
	}
}

func TestSensorsSkipsMissingCommands(t *testing.T) {
	t.Parallel()

	sensors, _, _ := quietSensors(t)
	sensors.LookPath = func(string) (string, error) { return "", os.ErrNotExist }

	sensors.SmartRound(t.Context())
	sensors.PiRound(t.Context())

	snapshot := sensors.Snapshot()
	if len(snapshot.Smart) != 0 || snapshot.Pi != nil {
		t.Errorf("snapshot = %+v, want no smart and no pi data", snapshot)
	}
}

// headerNetDev — шапка /proc/net/dev до строк интерфейсов.
const headerNetDev = "Inter-|   Receive                                                |  Transmit\n" +
	" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"

// hasSeries сообщает, есть ли наблюдение с указанной серией.
func hasSeries(observations []metrics.Observation, series string) bool {
	for _, observation := range observations {
		if observation.Series == series {
			return true
		}
	}

	return false
}

// hasPrefixSeries сообщает, есть ли наблюдения с префиксом серии.
func hasPrefixSeries(observations []metrics.Observation, prefix string) bool {
	for _, observation := range observations {
		if strings.HasPrefix(observation.Series, prefix) {
			return true
		}
	}

	return false
}

// hasSeriesValue сообщает, есть ли наблюдение серии с нужным значением.
func hasSeriesValue(observations []metrics.Observation, series string, value float64) bool {
	for _, observation := range observations {
		if observation.Series == series && observation.Value == value {
			return true
		}
	}

	return false
}

func TestSensorsKeepsDuplicateHwmonChips(t *testing.T) {
	t.Parallel()

	sensors, sysRoot, _ := quietSensors(t)
	for _, chip := range []struct{ dir, temp string }{
		{dir: "hwmon0", temp: "41000"},
		{dir: "hwmon1", temp: "45000"},
	} {
		writeFixture(t, sysRoot, "class/hwmon/"+chip.dir+"/name", "nvme\n")
		writeFixture(t, sysRoot, "class/hwmon/"+chip.dir+"/temp1_input", chip.temp+"\n")
		writeFixture(t, sysRoot, "class/hwmon/"+chip.dir+"/temp1_label", "Composite\n")
	}

	sensors.Tick(sensorBase)
	temperatures := sensors.Snapshot().Temperatures
	if len(temperatures) != 2 {
		t.Fatalf("temperatures = %+v, want two sensors", temperatures)
	}
	values := make(map[string]float64, len(temperatures))
	for _, item := range temperatures {
		values[item.Series] = item.Value
	}
	if values["temp.nvme.Composite"] != 41 || values["temp.nvme.Composite@hwmon1"] != 45 {
		t.Errorf("series = %+v, want both hwmon chips", values)
	}
}

func TestSensorsSkipsEphemeralInterfaces(t *testing.T) {
	t.Parallel()

	sensors, _, procRoot := quietSensors(t)
	writeFixture(t, procRoot, "net/dev",
		headerNetDev+netDevLine("eth0", 100, 100)+netDevLine("veth1234", 500, 500))
	sensors.Tick(sensorBase)

	network := sensors.Snapshot().Network
	if len(network) != 1 || network[0].Iface != "eth0" {
		t.Fatalf("network = %+v, want only eth0", network)
	}
	observations := sensors.Tick(sensorBase.Add(time.Second))
	for _, observation := range observations {
		if strings.Contains(observation.Series, "veth1234") {
			t.Errorf("ephemeral interface leaked into history: %+v", observation)
		}
	}
}
