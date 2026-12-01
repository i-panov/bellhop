package metrics_test

import (
	"math"
	"sync"
	"testing"
	"time"

	"bellhop/internal/metrics"
)

// ringBase — фиксированная точка отсчёта, чтобы тесты не зависели от времени.
var ringBase = time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

// makeSnapshots строит n замеров с шагом step и CPU = индексу замера.
func makeSnapshots(n int, step time.Duration) []metrics.Snapshot {
	out := make([]metrics.Snapshot, n)
	for index := range n {
		out[index] = metrics.Snapshot{
			At:        ringBase.Add(time.Duration(index) * step),
			CPU:       float64(index),
			Load1:     float64(index),
			MemTotal:  uint64(index),
			MemUsed:   uint64(index),
			DiskTotal: uint64(index),
			UptimeSec: float64(index),
		}
	}

	return out
}

func TestRingKeepsLastSnapshots(t *testing.T) {
	t.Parallel()

	ring := metrics.NewRing(3)
	for _, snap := range makeSnapshots(5, time.Minute) {
		ring.Add(snap)
	}

	last, ok := ring.Last()
	if !ok {
		t.Fatal("Last() does not report a snapshot")
	}
	if !last.At.Equal(ringBase.Add(4 * time.Minute)) {
		t.Errorf("Last().At = %v, want the newest snapshot", last.At)
	}

	window := ring.Window(time.Hour)
	if len(window) != 3 {
		t.Fatalf("Window len = %d, want 3 (ring capacity)", len(window))
	}
	for index := 1; index < len(window); index++ {
		if !window[index].At.After(window[index-1].At) {
			t.Errorf("Window is not ordered at %d: %v after %v", index, window[index].At, window[index-1].At)
		}
	}
}

func TestRingWindowFiltersByLastSnapshot(t *testing.T) {
	t.Parallel()

	ring := metrics.NewRing(10)
	for _, snap := range makeSnapshots(6, time.Minute) {
		ring.Add(snap)
	}

	window := ring.Window(90 * time.Second)
	if len(window) != 2 {
		t.Fatalf("Window len = %d, want 2", len(window))
	}
	if !window[0].At.Equal(ringBase.Add(4 * time.Minute)) {
		t.Errorf("window[0].At = %v, want +4m", window[0].At)
	}
}

func TestRingEmpty(t *testing.T) {
	t.Parallel()

	ring := metrics.NewRing(4)
	if _, ok := ring.Last(); ok {
		t.Error("Last() reports a snapshot for an empty ring")
	}
	if got := ring.Window(time.Hour); len(got) != 0 {
		t.Errorf("Window len = %d, want 0", len(got))
	}
	ring.Add(metrics.Snapshot{At: ringBase})
	if _, ok := ring.Last(); !ok {
		t.Error("Last() does not report the added snapshot")
	}
}

func TestDownsampleKeepsLastTimestamp(t *testing.T) {
	t.Parallel()

	in := makeSnapshots(100, time.Minute)
	out := metrics.Downsample(in, 10)

	if len(out) != 10 {
		t.Fatalf("Downsample len = %d, want 10", len(out))
	}
	if !out[len(out)-1].At.Equal(in[len(in)-1].At) {
		t.Errorf("last At = %v, want %v", out[len(out)-1].At, in[len(in)-1].At)
	}
	for index := 1; index < len(out); index++ {
		if !out[index].At.After(out[index-1].At) {
			t.Errorf("Downsample is not ordered at %d: %v after %v", index, out[index].At, out[index-1].At)
		}
	}
	// Первый бакет — среднее CPU по замерам 0..9.
	if want := 4.5; math.Abs(out[0].CPU-want) > 1e-9 {
		t.Errorf("first bucket CPU = %v, want %v", out[0].CPU, want)
	}
	if want := uint64(4); out[0].MemUsed != want {
		t.Errorf("first bucket MemUsed = %d, want %d", out[0].MemUsed, want)
	}
}

func TestDownsampleKeepsInputWhenShort(t *testing.T) {
	t.Parallel()

	in := makeSnapshots(5, time.Minute)
	for _, n := range []int{0, -1, 5, 10} {
		if got := metrics.Downsample(in, n); len(got) != len(in) {
			t.Errorf("Downsample(len=%d, n=%d) len = %d, want %d", len(in), n, len(got), len(in))
		}
	}
}

func TestRingConcurrentAccess(t *testing.T) {
	t.Parallel()

	ring := metrics.NewRing(64)
	done := make(chan struct{})
	var wait sync.WaitGroup

	wait.Go(func() {
		defer close(done)
		for index := range 500 {
			ring.Add(metrics.Snapshot{At: ringBase.Add(time.Duration(index) * time.Second)})
		}
	})
	for range 4 {
		wait.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				ring.Last()
				ring.Window(time.Hour)
			}
		})
	}
	wait.Wait()
}
