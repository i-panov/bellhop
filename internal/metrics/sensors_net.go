package metrics

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// netCounters — счётчики байтов одного интерфейса из /proc/net/dev.
type netCounters struct {
	name string
	rx   uint64
	tx   uint64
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
