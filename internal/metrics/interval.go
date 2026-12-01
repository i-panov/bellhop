package metrics

import "time"

// allowedIntervalSeconds — периоды опроса, которые разрешено выбирать из UI.
// Список намеренно короткий: тикер истории и SSE-поток рассчитаны на эти
// значения, а произвольный период сделал бы бакеты неровными.
var allowedIntervalSeconds = [...]int{2, 5, 10, 30, 60}

// IntervalOptions возвращает допустимые периоды в секундах по возрастанию.
// Возвращается копия: вызывающий не может испортить таблицу.
func IntervalOptions() []int {
	options := make([]int, len(allowedIntervalSeconds))
	copy(options, allowedIntervalSeconds[:])

	return options
}

// ValidIntervalSeconds сообщает, входит ли период опроса в разрешённый набор.
func ValidIntervalSeconds(seconds int) bool {
	for _, allowed := range allowedIntervalSeconds {
		if seconds == allowed {
			return true
		}
	}

	return false
}

// ValidIntervalDuration сообщает, входит ли период в разрешённый набор.
func ValidIntervalDuration(period time.Duration) bool {
	return period > 0 && period%time.Second == 0 && ValidIntervalSeconds(int(period/time.Second))
}

// IntervalFromSeconds переводит разрешённый период в duration.
func IntervalFromSeconds(seconds int) time.Duration {
	return time.Duration(seconds) * time.Second
}
