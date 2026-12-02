package metrics

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// commandTimeout — предел выполнения внешней команды по умолчанию.
const commandTimeout = 10 * time.Second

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

// PingRound отправляет по одному эху каждой цели и обновляет снимок. Потеря
// пакета одной цели не мешает остальным: каждый отказ учитывается отдельно.
func (s *Sensors) PingRound(ctx context.Context) {
	targets := s.pingTargets()
	results := make([]PingResult, 0, len(targets))
	observations := make([]Observation, 0, 2*len(targets))
	for _, target := range targets {
		if ctx.Err() != nil {
			return
		}
		rtt, err := s.ping(ctx, target)
		if err != nil {
			// Недоступный сокет ICMP — отказ окружения, а не потеря пакета:
			// ложный loss=1 на всех целях встревожил бы владельца зря.
			if errors.Is(err, errPingUnavailable) {
				s.logPingUnavailable(err)

				return
			}
			results = append(results, PingResult{Target: target, OK: false})
			observations = append(observations, Observation{
				Series: "ping." + target + ".loss",
				Value:  1,
			})

			continue
		}
		results = append(results, PingResult{
			Target: target,
			RTTMs:  float64(rtt) / float64(time.Millisecond),
			OK:     true,
		})
		observations = append(observations,
			Observation{Series: "ping." + target + ".rtt_ms", Value: float64(rtt) / float64(time.Millisecond)},
			Observation{Series: "ping." + target + ".loss", Value: 0},
		)
	}
	if len(results) == 0 {
		return
	}

	s.mu.Lock()
	s.latest.Pings = results
	s.pending = append(s.pending, observations...)
	s.mu.Unlock()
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
		output, err := s.runner()("smartctl", "-A", device)
		if err != nil {
			s.logger().Warn("smartctl failed", "device", device, "error", err)

			continue
		}
		temperature, ok := parseSMARTTemp(output)
		if !ok {
			continue
		}
		results = append(results, SmartTemp{Device: device, TempC: temperature})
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

// PiRound читает get_throttled и обновляет снимок. Без vcgencmd опрос
// молча выключается с одной записью в лог.
func (s *Sensors) PiRound(ctx context.Context) {
	if !s.hasCommand("vcgencmd") {
		s.logMissingOnce("pi", &s.piMissing)

		return
	}
	if ctx.Err() != nil {
		return
	}
	output, err := s.runner()("vcgencmd", "get_throttled")
	if err != nil {
		s.logger().Warn("vcgencmd failed", "error", err)

		return
	}
	throttled, ok := parseThrottled(output)
	if !ok {
		return
	}

	s.mu.Lock()
	s.latest.Pi = &PiState{Throttled: throttled}
	s.pending = append(s.pending, Observation{Series: "pi.throttled", Value: throttled})
	s.mu.Unlock()
}

// ping выполняет один эхо-запрос через подменяемую функцию.
func (s *Sensors) ping(ctx context.Context, target string) (time.Duration, error) {
	timeout := s.PingTimeout
	if timeout <= 0 {
		timeout = defaultPingTimeout
	}
	if s.PingFn != nil {
		return s.PingFn(ctx, target, timeout)
	}

	return icmpPing(ctx, target, timeout)
}

// icmpPing отправляет одно ICMP-эхо и ждёт ответ с той же случайной меткой.
// Сначала пробуется неprivileged udp4, затем сырой ip4:icmp под root.
func icmpPing(ctx context.Context, target string, timeout time.Duration) (time.Duration, error) {
	destination, err := net.ResolveIPAddr("ip4", target)
	if err != nil {
		return 0, fmt.Errorf("%w %q: %w", errPingResolve, target, err)
	}
	connection, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil {
		connection, err = icmp.ListenPacket("ip4:icmp", "0.0.0.0")
		if err != nil {
			return 0, fmt.Errorf("%w: %w", errPingUnavailable, err)
		}
	}
	defer func() {
		//nolint:errcheck,gosec // закрытие сокета после ответа не влияет на результат.
		connection.Close()
	}()

	token := make([]byte, pingTokenLen)
	if _, err := rand.Read(token); err != nil {
		return 0, fmt.Errorf("ping token: %w", err)
	}
	message := icmp.Message{
		Type: ipv4.ICMPTypeEcho,
		Code: 0,
		Body: &icmp.Echo{ID: os.Getpid() & 0xffff, Seq: 1, Data: token},
	}
	payload, err := message.Marshal(nil)
	if err != nil {
		return 0, fmt.Errorf("marshal echo: %w", err)
	}
	deadline := time.Now().Add(timeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err := connection.SetDeadline(deadline); err != nil {
		return 0, fmt.Errorf("ping deadline: %w", err)
	}
	start := time.Now()
	if _, err := connection.WriteTo(payload, destination); err != nil {
		return 0, fmt.Errorf("send echo: %w", err)
	}

	buffer := make([]byte, 1500)
	for {
		length, _, err := connection.ReadFrom(buffer)
		if err != nil {
			return 0, fmt.Errorf("%w: %w", errPingReply, err)
		}
		reply, err := icmp.ParseMessage(icmpProtocol, buffer[:length])
		if err != nil {
			continue
		}
		echo, ok := reply.Body.(*icmp.Echo)
		if !ok || reply.Type != ipv4.ICMPTypeEchoReply || !bytes.Equal(echo.Data, token) {
			continue
		}

		return time.Since(start), nil
	}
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

// parseSMARTTemp ищет температуру в выводе smartctl -A: атрибут
// Temperature_Celsius и строку Temperature: для NVMe.
func parseSMARTTemp(output []byte) (float64, bool) {
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		for index, field := range fields {
			switch {
			case field == "Temperature:":
				if value, ok := parseFirstFloat(fields[index+1:]); ok {
					return value, true
				}
			case strings.HasPrefix(field, "Temperature_Celsius"):
				if value, ok := parseLastFloat(fields[index+1:]); ok {
					return value, true
				}
			}
		}
	}

	return 0, false
}

// parseThrottled разбирает вывод vcgencmd get_throttled: throttled=0x50000.
func parseThrottled(output []byte) (float64, bool) {
	_, raw, found := strings.Cut(strings.TrimSpace(string(output)), "=")
	if !found {
		return 0, false
	}
	value, err := strconv.ParseUint(strings.TrimSpace(raw), 0, 32)
	if err != nil {
		return 0, false
	}

	return float64(value), true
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

// parseLastFloat возвращает последнее поле, целиком разбираемое как число:
// в строке атрибута smartctl температура стоит в колонке RAW.
func parseLastFloat(fields []string) (float64, bool) {
	for _, field := range slices.Backward(fields) {
		value, err := strconv.ParseFloat(strings.TrimSpace(field), 64)
		if err == nil {
			return value, true
		}
	}

	return 0, false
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

// logPingUnavailable пишет предупреждение о недоступном ICMP один раз.
func (s *Sensors) logPingUnavailable(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.icmpUnavailable {
		return
	}
	s.icmpUnavailable = true
	s.logger().Warn("ping disabled: icmp socket unavailable", "error", err)
}

// execRunner выполняет команду с таймаутом и возвращает stdout.
func execRunner(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	// Имена команд заданы вызовами smartctl и vcgencmd, аргументы не из сети.
	output, err := exec.CommandContext(ctx, name, args...).Output() //nolint:gosec // фиксированные команды коллектора.
	if err != nil {
		// smartctl возвращает ненулевой код и при валидном выводе (например,
		// при сработавшем атрибуте), поэтому stdout важнее кода возврата.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(output) > 0 {
			return output, nil
		}

		return nil, fmt.Errorf("run %s: %w", name, err)
	}

	return output, nil
}
