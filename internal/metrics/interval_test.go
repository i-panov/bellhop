package metrics

import (
	"testing"
	"time"
)

func TestValidIntervalSeconds(t *testing.T) {
	t.Parallel()

	for _, seconds := range []int{2, 5, 10, 30, 60} {
		if !ValidIntervalSeconds(seconds) {
			t.Errorf("ValidIntervalSeconds(%d) = false, want true", seconds)
		}
		if !ValidIntervalDuration(IntervalFromSeconds(seconds)) {
			t.Errorf("ValidIntervalDuration(%v) = false, want true", IntervalFromSeconds(seconds))
		}
	}
	for _, seconds := range []int{-1, 0, 1, 3, 7, 11, 120} {
		if ValidIntervalSeconds(seconds) {
			t.Errorf("ValidIntervalSeconds(%d) = true, want false", seconds)
		}
	}
	if ValidIntervalDuration(7 * time.Second) {
		t.Error("ValidIntervalDuration(7s) = true, want false")
	}
	if ValidIntervalDuration(5*time.Second + time.Millisecond) {
		t.Error("ValidIntervalDuration(5s+1ms) = true, want false")
	}
}
