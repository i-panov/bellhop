package metrics

import (
	"context"
	"strconv"
	"strings"
)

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
