package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/metrics"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// samplesBase — начало часа, чтобы бакеты были предсказуемыми.
var samplesBase = time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC).Unix()

// minuteSamples строит count минутных агрегатов подряд, начиная с samplesBase.
func minuteSamples(count int) []metrics.Sample {
	samples := make([]metrics.Sample, count)
	for index := range count {
		samples[index] = metrics.Sample{
			Res:       metrics.Res1m,
			Ts:        samplesBase + int64(index)*60,
			CPUAvg:    float64(index),
			CPUMax:    float64(index) + 1,
			MemUsed:   uint64(index),
			MemTotal:  4096,
			TempAvg:   40,
			TempMax:   41,
			DiskUsed:  100,
			DiskTotal: 200,
			Load1:     0.5,
			Load5:     0.4,
			Load15:    0.3,
			UptimeSec: 100,
		}
	}

	return samples
}

// insertSamples сохраняет агрегаты и требует отсутствия дубликатов.
func insertSamples(t *testing.T, st *store.Store, samples []metrics.Sample) {
	t.Helper()

	duplicates, err := st.InsertSamples(context.Background(), samples)
	if err != nil {
		t.Fatalf("InsertSamples() error = %v", err)
	}
	if duplicates != 0 {
		t.Fatalf("InsertSamples() duplicates = %d, want 0", duplicates)
	}
}

func TestInsertAndHistorySamples(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()
	insertSamples(t, st, minuteSamples(90))

	points, err := st.History(ctx, metrics.Res1m, samplesBase, samplesBase+90*60, 60)
	if err != nil {
		t.Fatalf("History() error = %v", err)
	}
	if len(points) != 90 {
		t.Fatalf("History() points = %d, want 90", len(points))
	}
	if !points[0].At.Equal(time.Unix(samplesBase, 0)) {
		t.Errorf("first point At = %v, want %v", points[0].At, time.Unix(samplesBase, 0))
	}
	if points[89].CPU != 89 {
		t.Errorf("last point CPU = %v, want 89", points[89].CPU)
	}
}

func TestHistoryAveragesWithinBucket(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()
	insertSamples(t, st, minuteSamples(4))

	points, err := st.History(ctx, metrics.Res1m, samplesBase, samplesBase+4*60, 240)
	if err != nil {
		t.Fatalf("History() error = %v", err)
	}
	if len(points) != 1 {
		t.Fatalf("History() points = %d, want 1", len(points))
	}
	got := points[0]
	if got.CPU != 1.5 {
		t.Errorf("CPU = %v, want 1.5", got.CPU)
	}
	if got.CPUMax != 4 {
		t.Errorf("CPUMax = %v, want 4", got.CPUMax)
	}
	if got.MemUsed != 1 {
		t.Errorf("MemUsed = %d, want 1 (truncated average)", got.MemUsed)
	}
	if got.MemTotal != 4096 {
		t.Errorf("MemTotal = %d, want 4096", got.MemTotal)
	}
	if got.TempMax != 41 {
		t.Errorf("TempMax = %v, want 41", got.TempMax)
	}
}

func TestInsertSamplesDeduplicates(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()
	insertSamples(t, st, []metrics.Sample{{Res: metrics.Res1m, Ts: samplesBase, CPUAvg: 50, MemTotal: 4096}})

	duplicates, err := st.InsertSamples(ctx, []metrics.Sample{
		{Res: metrics.Res1m, Ts: samplesBase, CPUAvg: 1, MemTotal: 1},
	})
	if err != nil {
		t.Fatalf("InsertSamples() error = %v", err)
	}
	if duplicates != 1 {
		t.Errorf("InsertSamples() duplicates = %d, want 1", duplicates)
	}

	points, err := st.History(ctx, metrics.Res1m, samplesBase, samplesBase+60, 60)
	if err != nil {
		t.Fatalf("History() error = %v", err)
	}
	if len(points) != 1 || points[0].CPU != 50 || points[0].MemTotal != 4096 {
		t.Fatalf("History() = %+v, want the original row untouched", points)
	}
}

func TestHistoryValidation(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	if _, err := st.History(ctx, metrics.Res1m, samplesBase, samplesBase, 60); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("History(from == to) error = %v, want ErrInvalid", err)
	}
	if _, err := st.History(ctx, 0, samplesBase, samplesBase+60, 60); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("History(res=0) error = %v, want ErrInvalid", err)
	}

	insertSamples(t, st, minuteSamples(2))
	// Бакет меньше разрешения поднимается до разрешения, а не отвергается.
	points, err := st.History(ctx, metrics.Res1m, samplesBase, samplesBase+120, 1)
	if err != nil {
		t.Fatalf("History(bucket=1) error = %v", err)
	}
	if len(points) != 2 {
		t.Errorf("History(bucket=1) points = %d, want 2", len(points))
	}
}

func TestHistoryEmpty(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	points, err := st.History(context.Background(), metrics.Res10s, samplesBase, samplesBase+60, 10)
	if err != nil {
		t.Fatalf("History() error = %v", err)
	}
	if len(points) != 0 {
		t.Errorf("History() points = %d, want 0", len(points))
	}
}

func TestPruneSamplesKeepsOtherTiers(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	insertSamples(t, st, []metrics.Sample{
		{Res: metrics.Res10s, Ts: samplesBase - 60},
		{Res: metrics.Res10s, Ts: samplesBase},
		{Res: metrics.Res1m, Ts: samplesBase - 60},
		{Res: metrics.Res1m, Ts: samplesBase},
	})

	removed, err := st.PruneSamples(ctx, metrics.Res10s, samplesBase)
	if err != nil {
		t.Fatalf("PruneSamples() error = %v", err)
	}
	if removed != 1 {
		t.Errorf("PruneSamples() removed = %d, want 1", removed)
	}
	short, err := st.History(ctx, metrics.Res10s, samplesBase-120, samplesBase+60, 10)
	if err != nil {
		t.Fatalf("History(10s) error = %v", err)
	}
	if len(short) != 1 {
		t.Errorf("10s points = %d, want 1 surviving", len(short))
	}
	minute, err := st.History(ctx, metrics.Res1m, samplesBase-120, samplesBase+60, 60)
	if err != nil {
		t.Fatalf("History(1m) error = %v", err)
	}
	if len(minute) != 2 {
		t.Errorf("1m points = %d, want 2 untouched", len(minute))
	}
}
