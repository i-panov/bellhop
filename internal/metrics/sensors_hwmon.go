package metrics

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// hwmonTempMilli — делитель миллиградусов hwmon до градусов.
	hwmonTempMilli = 1000
)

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
