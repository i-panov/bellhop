// Package metrics собирает метрики хоста из /proc и /sys.
package metrics

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// CPUTimes — суммарные тики CPU из /proc/stat.
type CPUTimes struct{ Total, Idle uint64 }

// MemInfo — память хоста в байтах.
type MemInfo struct{ Total, Available, SwapTotal, SwapFree uint64 }

const (
	// cpuIdleField — индекс поля idle в строке "cpu" из /proc/stat.
	cpuIdleField = 4
	// cpuGuestField — индекс поля guest: guest и guest_nice (поля 10–11)
	// ядро уже включает в user и nice, поэтому в сумму тиков они не входят.
	cpuGuestField = 9
	// meminfoKB — размер кибибайта, в котором /proc/meminfo отдаёт значения.
	meminfoKB = 1024
	// celsiusMilli — делитель миллиградусов sysfs до градусов Цельсия.
	celsiusMilli = 1000
)

var (
	// errNoCPULine — в /proc/stat нет строки суммарных тиков "cpu ".
	errNoCPULine = errors.New("cpu: no summary line")
	// errShortCPULine — строка "cpu " короче обязательных полей.
	errShortCPULine = errors.New("cpu: summary line too short")
	// errNoMemTotal — в /proc/meminfo нет строки MemTotal.
	errNoMemTotal = errors.New("meminfo: no MemTotal")
	// thermalTypes — типы sysfs-зон, которые отдают температуру SoC.
	thermalTypes = [...]string{"cpu-thermal", "soc-thermal"}
)

// ParseCPU читает первую строку "cpu " из /proc/stat и возвращает суммарные
// тики: Total — сумма всех полей, Idle — поле idle.
func ParseCPU(r io.Reader) (CPUTimes, error) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || fields[0] != "cpu" {
			continue
		}
		if len(fields) <= cpuIdleField {
			return CPUTimes{}, errShortCPULine
		}
		idle, err := strconv.ParseUint(fields[cpuIdleField], 10, 64)
		if err != nil {
			return CPUTimes{}, fmt.Errorf("parse cpu idle: %w", err)
		}
		limit := min(len(fields), cpuGuestField)
		var total uint64
		for _, field := range fields[1:limit] {
			ticks, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return CPUTimes{}, fmt.Errorf("parse cpu ticks: %w", err)
			}
			total += ticks
		}

		return CPUTimes{Total: total, Idle: idle}, nil
	}
	if err := scanner.Err(); err != nil {
		return CPUTimes{}, fmt.Errorf("read cpu: %w", err)
	}

	return CPUTimes{}, errNoCPULine
}

// CPUPercent считает загрузку между двумя замерами в процентах.
// Нулевой прирост тиков (или их сброс) даёт ноль.
func CPUPercent(prev, next CPUTimes) float64 {
	if next.Total <= prev.Total {
		return 0
	}
	totalDelta := next.Total - prev.Total
	if next.Idle <= prev.Idle {
		return 100
	}
	idleDelta := next.Idle - prev.Idle
	if idleDelta >= totalDelta {
		return 0
	}

	busyDelta := totalDelta - idleDelta

	return 100 * float64(busyDelta) / float64(totalDelta)
}

// ParseMeminfo читает /proc/meminfo и отдаёт значения в байтах.
// Ошибка возвращается, если в выводе нет MemTotal.
func ParseMeminfo(r io.Reader) (MemInfo, error) {
	var info MemInfo
	targets := map[string]*uint64{
		"MemTotal":     &info.Total,
		"MemAvailable": &info.Available,
		"SwapTotal":    &info.SwapTotal,
		"SwapFree":     &info.SwapFree,
	}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		target, ok := targets[strings.TrimSuffix(fields[0], ":")]
		if !ok {
			continue
		}
		kib, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return MemInfo{}, fmt.Errorf("parse meminfo %s: %w", fields[0], err)
		}
		*target = kib * meminfoKB
	}
	if err := scanner.Err(); err != nil {
		return MemInfo{}, fmt.Errorf("read meminfo: %w", err)
	}
	if info.Total == 0 {
		return MemInfo{}, errNoMemTotal
	}

	return info, nil
}

// ReadTempC читает температуру SoC из sysfs в градусах Цельсия: берётся первый
// существующий путь. Второе значение — найден ли датчик: вызывающий слой
// отличает «нет датчика» от честного нуля.
func ReadTempC(paths []string) (float64, bool) {
	for _, path := range paths {
		data, err := os.ReadFile(path) //nolint:gosec // paths задаёт владелец сэмплера: это только sysfs-зоны.
		if err != nil {
			continue
		}
		millis, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		if err != nil {
			continue
		}

		return float64(millis) / celsiusMilli, true
	}

	return 0, false
}

// ThermalPaths ищет в root тепловые зоны SoC по файлу type и возвращает пути
// к их temp. Пустой результат означает, что подходящих зон нет (температура
// останется нулевой); жёстко заданных номеров зон здесь нет.
func ThermalPaths(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "thermal_zone") {
			continue
		}
		zone := filepath.Join(root, entry.Name())
		kind, err := os.ReadFile(filepath.Join(zone, "type")) //nolint:gosec // путь строится из sysfs-каталога зон
		if err != nil {
			continue
		}
		if !isSoCThermal(strings.TrimSpace(string(kind))) {
			continue
		}
		paths = append(paths, filepath.Join(zone, "temp"))
	}

	return paths
}

// isSoCThermal сообщает, относится ли тип зоны к температуре SoC.
func isSoCThermal(kind string) bool {
	for _, want := range thermalTypes {
		if strings.Contains(kind, want) {
			return true
		}
	}

	return false
}
