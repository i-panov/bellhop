package metrics

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

const (
	// defaultPingTimeout — ожидание ответа на один эхо-запрос.
	defaultPingTimeout = 2 * time.Second
	// pingTokenLen — длина случайной метки эха для сопоставления ответа.
	pingTokenLen = 8
	// icmpProtocol — номер протокола ICMP в ParseMessage.
	icmpProtocol = 1
	// MaxPingTargets — предел числа целей ping.
	MaxPingTargets = 10
)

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
)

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
			if errors.Is(err, errPingSocket) {
				// Временный сбой сокета — потеря конкретной цели, а не
				// «ICMP недоступен»: раунд продолжается.
				s.logPingSocket(err)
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
	// Резолв ограничен тем же таймаутом, что и эхо-запрос: у net.Resolver
	// свои таймауты, и мёртвый DNS иначе задержит весь раунд.
	resolveCtx, cancelResolve := context.WithTimeout(ctx, timeout)
	defer cancelResolve()
	addresses, err := net.DefaultResolver.LookupNetIP(resolveCtx, "ip4", target)
	if err != nil {
		return 0, fmt.Errorf("%w %q: %w", errPingResolve, target, err)
	}
	if len(addresses) == 0 {
		return 0, fmt.Errorf("%w %q: no IPv4 address", errPingResolve, target)
	}
	destination := &net.IPAddr{IP: net.IP(addresses[0].AsSlice())}
	connection, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil {
		connection, err = icmp.ListenPacket("ip4:icmp", "0.0.0.0")
		if err != nil {
			if isPermanentSocketError(err) {
				return 0, fmt.Errorf("%w: %w", errPingUnavailable, err)
			}

			return 0, fmt.Errorf("%w: %w", errPingSocket, err)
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

// logPingUnavailable пишет предупреждение о недоступном ICMP один раз.
func (s *Sensors) logPingUnavailable(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.pingWarnedAt.IsZero() && time.Since(s.pingWarnedAt) < time.Hour {
		return
	}
	s.pingWarnedAt = time.Now()
	s.logger().Warn("ping disabled: icmp socket unavailable", "error", err)
}

// logPingSocket пишет о временном сбое сокета не чаще раза в час.
func (s *Sensors) logPingSocket(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.socketWarnedAt.IsZero() && time.Since(s.socketWarnedAt) < time.Hour {
		return
	}
	s.socketWarnedAt = time.Now()
	s.logger().Warn("ping socket error", "error", err)
}

// isPermanentSocketError отличает отсутствие прав/поддержки ICMP от
// временных сбоев вроде исчерпанных дескрипторов.
func isPermanentSocketError(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) ||
		errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPROTONOSUPPORT)
}
