package metrics

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

var (
	// errSmartStandby — устройство в режиме ожидания: smartctl с -n standby
	// не раскручивает диск и возвращает код с битом 2.
	errSmartStandby = errors.New("smart device is in standby")
)

// smartRawField — индекс колонки RAW_VALUE в строке атрибута smartctl -A
// (ID, NAME, FLAG, VALUE, WORST, THRESH, TYPE, UPDATED, WHEN_FAILED, RAW).
const smartRawField = 9

// mountEntry — строка /proc/mounts с точкой монтирования и типом ФС.
type mountEntry struct {
	device string
	mount  string
	fstype string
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

// SmartRound опрашивает smartctl для блочных устройств и обновляет снимок.
// Без smartctl в PATH опрос молча выключается с одной записью в лог.
func (s *Sensors) SmartRound(ctx context.Context) {
	if !s.SMARTEnabled {
		return
	}
	if !s.hasCommand("smartctl") {
		s.logMissingOnce("smart", &s.smartMissing)

		return
	}
	devices := s.smartDevices()
	results := make([]SmartTemp, 0, len(devices))
	observations := make([]Observation, 0, len(devices))
	for _, device := range devices {
		if ctx.Err() != nil {
			return
		}
		// -n standby не раскручивает спящий диск: smartctl возвращает код с
		// битом 2, и такой диск просто пропускается. -i даёт модель,
		// серийник и тип (SSD/HDD) в том же вызове, что и температуры.
		output, err := s.runner()("smartctl", "-n", "standby", "-i", "-A", device)
		if err != nil {
			if errors.Is(err, errSmartStandby) {
				continue
			}
			// Сбой по одному устройству (USB-мост, не-SMART mmc) не должен
			// спамить журнал каждые пять минут.
			s.degrade("smartctl "+device, err)

			continue
		}
		temperature, ok := parseSMARTTemp(output)
		if !ok {
			continue
		}
		info := parseSMARTInfo(output)
		label := s.SMARTLabels[info.serial]
		if label == "" {
			label = s.SMARTLabels[device]
		}
		results = append(results, SmartTemp{
			Device: device,
			TempC:  temperature,
			Serial: info.serial,
			Model:  info.model,
			Kind:   info.kind,
			Label:  label,
		})
		observations = append(observations, Observation{
			Series: "smart." + device + ".temp_c",
			Value:  temperature,
		})
	}

	s.mu.Lock()
	s.latest.Smart = results
	s.pending = append(s.pending, observations...)
	s.mu.Unlock()
}

// smartDevices возвращает уникальные блочные устройства из /proc/mounts.
func (s *Sensors) smartDevices() []string {
	data, err := os.ReadFile(filepath.Join(s.procRoot(), "mounts"))
	if err != nil {
		s.degrade("proc mounts", err)

		return nil
	}
	devices := make([]string, 0)
	for _, entry := range parseMounts(bytes.NewReader(data)) {
		if device, ok := smartDevice(entry.device); ok {
			devices = append(devices, device)
		}
	}

	return dedupeStrings(devices)
}

// smartDevice приводит имя устройства монтирования к диску: разделы
// отбрасываются, потому что smartctl работает с накопителем целиком.
func smartDevice(device string) (string, bool) {
	if !strings.HasPrefix(device, "/dev/") {
		return "", false
	}
	name := filepath.Base(device)
	base, ok := baseDiskName(name)
	if !ok {
		return "", false
	}

	return "/dev/" + base, true
}

// baseDiskName отбрасывает номер раздела у известных схем имён.
func baseDiskName(name string) (string, bool) {
	switch {
	case strings.HasPrefix(name, "nvme"), strings.HasPrefix(name, "mmcblk"):
		if position := strings.LastIndex(name, "p"); position > 0 && allDigits(name[position+1:]) {
			return name[:position], true
		}

		return name, true
	case hasDiskPrefix(name, "sd"), hasDiskPrefix(name, "vd"), hasDiskPrefix(name, "hd"):
		trimmed := strings.TrimRight(name, "0123456789")

		return trimmed, trimmed != ""
	default:
		return "", false
	}
}

// hasDiskPrefix сообщает, что имя начинается с префикса и содержит хотя бы
// одну букву после него.
func hasDiskPrefix(name, prefix string) bool {
	return strings.HasPrefix(name, prefix) && len(name) > len(prefix)
}

// allDigits сообщает, что строка непустая и состоит только из цифр.
func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return false
		}
	}

	return true
}

// parseSMARTTemp ищет температуру в текстовом выводе smartctl -A: строку
// NVMe "Temperature..." и атрибуты с Temperature в имени (190 Airflow,
// 194 Celsius, 231 Drive_Temperature и т. п.). Из RAW берётся первое число:
// подзначения в скобках (Min/Max, вендорные) температурой не являются.
func parseSMARTTemp(output []byte) (float64, bool) {
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		if strings.HasPrefix(strings.ToLower(fields[0]), "temperature") {
			for index, field := range fields {
				if !strings.HasSuffix(field, ":") {
					continue
				}
				if value, ok := parseFirstFloat(fields[index+1:]); ok {
					return value, true
				}

				break
			}

			continue
		}
		if len(fields) <= smartRawField || !strings.Contains(strings.ToLower(fields[1]), "temp") {
			continue
		}
		if value, ok := parseLeadingFloat(fields[smartRawField]); ok {
			return value, true
		}
	}

	return 0, false
}

// parseLeadingFloat разбирает число в начале поля: "23" и "23 (0 20…)" дают 23.
func parseLeadingFloat(field string) (float64, bool) {
	end := 0
	for end < len(field) &&
		(field[end] >= '0' && field[end] <= '9' || field[end] == '.' || field[end] == '-') {
		end++
	}
	if end == 0 {
		return 0, false
	}
	value, err := strconv.ParseFloat(field[:end], 64)
	if err != nil {
		return 0, false
	}

	return value, true
}

// parseFirstFloat возвращает первое поле, целиком разбираемое как число.
func parseFirstFloat(fields []string) (float64, bool) {
	for _, field := range fields {
		value, err := strconv.ParseFloat(strings.TrimSpace(field), 64)
		if err == nil {
			return value, true
		}
	}

	return 0, false
}

// smartInfo — модель, серийник и тип накопителя из smartctl -i.
type smartInfo struct {
	serial string
	model  string
	kind   string
}

// parseSMARTInfo разбирает секцию INFORMATION: Rotation Rate «Solid State
// Device» даёт ssd, «5400 rpm» — hdd. Неизвестный тип остаётся unknown.
func parseSMARTInfo(output []byte) smartInfo {
	info := smartInfo{kind: "unknown"}
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		key, value, found := strings.Cut(scanner.Text(), ":")
		if !found {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "serial number":
			info.serial = value
		case "device model", "model number", "product":
			if info.model == "" {
				info.model = value
			}
		case "rotation rate":
			switch {
			case strings.Contains(strings.ToLower(value), "solid state"):
				info.kind = "ssd"
			case strings.Contains(strings.ToLower(value), "rpm"):
				info.kind = "hdd"
			}
		}
	}

	return info
}
