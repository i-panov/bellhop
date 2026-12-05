package metrics_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bellhop/internal/metrics"
)

// Замеры /proc/stat: 1000 и 2000 тиков, из них idle 800 и 1600.
const (
	statFirst  = "cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 50 0 50 400 0 0 0 0 0 0\n"
	statSecond = "cpu  200 0 200 1600 0 0 0 0 0 0\ncpu0 100 0 100 800 0 0 0 0 0 0\n"
)

func TestParseCPU(t *testing.T) {
	t.Parallel()

	times, err := metrics.ParseCPU(strings.NewReader(statFirst))
	if err != nil {
		t.Fatalf("ParseCPU: %v", err)
	}
	if times.Total != 1000 || times.Idle != 800 {
		t.Errorf("ParseCPU = %+v, want Total 1000 Idle 800", times)
	}
}

func TestParseCPUExcludesGuestFromTotal(t *testing.T) {
	t.Parallel()

	// guest и guest_nice ядро уже включает в user и nice: повторный учёт
	// завысил бы знаменатель и занизил бы загрузку на хостах с виртуалками.
	times, err := metrics.ParseCPU(strings.NewReader("cpu  100 0 100 800 0 0 0 0 40 10\n"))
	if err != nil {
		t.Fatalf("ParseCPU: %v", err)
	}
	if times.Total != 1000 || times.Idle != 800 {
		t.Errorf("ParseCPU = %+v, want Total 1000 Idle 800", times)
	}
}

func TestParseCPUWithoutSummaryLine(t *testing.T) {
	t.Parallel()

	if _, err := metrics.ParseCPU(strings.NewReader("intr 1 2 3\n")); err == nil {
		t.Fatal("ParseCPU error = nil, want error for input without cpu line")
	}
}

func TestCPUPercent(t *testing.T) {
	t.Parallel()

	prev, err := metrics.ParseCPU(strings.NewReader(statFirst))
	if err != nil {
		t.Fatalf("ParseCPU(prev): %v", err)
	}
	next, err := metrics.ParseCPU(strings.NewReader(statSecond))
	if err != nil {
		t.Fatalf("ParseCPU(next): %v", err)
	}
	if got := metrics.CPUPercent(prev, next); got < 19.9 || got > 20.1 {
		t.Errorf("CPUPercent = %v, want 20", got)
	}
	if got := metrics.CPUPercent(next, next); got != 0 {
		t.Errorf("CPUPercent of equal samples = %v, want 0", got)
	}
}

func TestThermalPaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeZone := func(name, kind string) {
		t.Helper()

		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("mkdir zone %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "type"), []byte(kind+"\n"), 0o600); err != nil {
			t.Fatalf("write zone type %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "temp"), []byte("50000\n"), 0o600); err != nil {
			t.Fatalf("write zone temp %s: %v", name, err)
		}
	}
	writeZone("thermal_zone0", "acpitz")
	writeZone("thermal_zone1", "cpu-thermal")
	writeZone("thermal_zone2", "soc-thermal")
	writeZone("thermal_zone3", "battery")
	if err := os.MkdirAll(filepath.Join(root, "cooling_device0"), 0o750); err != nil {
		t.Fatalf("mkdir cooling device: %v", err)
	}

	paths := metrics.ThermalPaths(root)
	want := []string{
		filepath.Join(root, "thermal_zone1", "temp"),
		filepath.Join(root, "thermal_zone2", "temp"),
	}
	if len(paths) != len(want) || paths[0] != want[0] || paths[1] != want[1] {
		t.Fatalf("ThermalPaths() = %v, want %v", paths, want)
	}
	if got, ok := metrics.ReadTempC(paths); got != 50 || !ok {
		t.Errorf("ReadTempC(ThermalPaths()) = %v, %v, want 50, true", got, ok)
	}
	if got := metrics.ThermalPaths(filepath.Join(root, "missing")); len(got) != 0 {
		t.Errorf("ThermalPaths(missing) = %v, want none", got)
	}
}

func TestParseMeminfo(t *testing.T) {
	t.Parallel()

	const fixture = `MemTotal:       16384000 kB
MemFree:          1000000 kB
MemAvailable:     8192000 kB
Buffers:           100000 kB
SwapTotal:        2048000 kB
SwapFree:         1024000 kB
`
	info, err := metrics.ParseMeminfo(strings.NewReader(fixture))
	if err != nil {
		t.Fatalf("ParseMeminfo: %v", err)
	}
	want := metrics.MemInfo{
		Total:     16384000 * 1024,
		Available: 8192000 * 1024,
		SwapTotal: 2048000 * 1024,
		SwapFree:  1024000 * 1024,
	}
	if info != want {
		t.Errorf("ParseMeminfo = %+v, want %+v", info, want)
	}
}

func TestParseMeminfoWithoutMemTotal(t *testing.T) {
	t.Parallel()

	if _, err := metrics.ParseMeminfo(strings.NewReader("MemFree: 1024 kB\n")); err == nil {
		t.Fatal("ParseMeminfo error = nil, want error for missing MemTotal")
	}
}

func TestReadTempC(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "temp")
	if err := os.WriteFile(path, []byte("55000\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	missing := filepath.Join(t.TempDir(), "missing")
	if got, ok := metrics.ReadTempC([]string{missing, path}); got != 55 || !ok {
		t.Errorf("ReadTempC = %v, %v, want 55, true", got, ok)
	}
	if got, ok := metrics.ReadTempC(nil); got != 0 || ok {
		t.Errorf("ReadTempC(nil) = %v, %v, want 0, false", got, ok)
	}
	if got, ok := metrics.ReadTempC([]string{missing}); got != 0 || ok {
		t.Errorf("ReadTempC(missing) = %v, %v, want 0, false", got, ok)
	}
}
