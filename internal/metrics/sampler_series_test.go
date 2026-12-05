package metrics

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeSeriesStore копит пачки истории серий.
type fakeSeriesStore struct {
	mu      sync.Mutex
	batches [][]SeriesSample
}

// InsertSeries запоминает пачку.
func (fake *fakeSeriesStore) InsertSeries(_ context.Context, samples []SeriesSample) (int64, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.batches = append(fake.batches, append([]SeriesSample{}, samples...))

	return 0, nil
}

// rows возвращает все сохранённые агрегаты.
func (fake *fakeSeriesStore) rows() []SeriesSample {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	rows := make([]SeriesSample, 0)
	for _, batch := range fake.batches {
		rows = append(rows, batch...)
	}

	return rows
}

// seriesSampler собирает сэмплер с синтетическим коллектором дисков.
func seriesSampler(t *testing.T) (*Sampler, *fakeSeriesStore) {
	t.Helper()

	mount := t.TempDir()
	procRoot := t.TempDir()
	mounts := "/dev/sda1 " + mount + " ext4 rw 0 0\n"
	if err := os.WriteFile(filepath.Join(procRoot, "mounts"), []byte(mounts), 0o600); err != nil {
		t.Fatalf("write mounts: %v", err)
	}
	sensors := &Sensors{ProcRoot: procRoot, SysRoot: t.TempDir(), Logger: slog.New(slog.DiscardHandler)}
	store := &fakeSeriesStore{}
	sampler := &Sampler{
		Interval:       time.Second,
		Sensors:        sensors,
		SeriesRolluper: NewSeriesRolluper(),
		SeriesStore:    store,
	}

	return sampler, store
}

func TestSamplerCollectSeriesWritesBothTiers(t *testing.T) {
	t.Parallel()

	sampler, store := seriesSampler(t)
	start := time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

	// Датчики в проде собирает RunFast; тест наполняет его буфер вручную.
	stash := func(at time.Time) {
		t.Helper()
		observations := sampler.Sensors.Tick(at)
		sampler.Sensors.mu.Lock()
		sampler.Sensors.collected = append(sampler.Sensors.collected, observations...)
		sampler.Sensors.mu.Unlock()
	}
	stash(start)
	sampler.collectSeries(t.Context(), start)
	stash(start.Add(time.Minute))
	sampler.collectSeries(t.Context(), start.Add(time.Minute))
	sampler.Stop(t.Context())

	rows := store.rows()
	if len(rows) == 0 {
		t.Fatal("series store received no rows")
	}
	tiers := map[int64]bool{}
	for _, row := range rows {
		tiers[row.Res] = true
	}
	if !tiers[SeriesRes1m] || !tiers[SeriesRes10m] {
		t.Errorf("tiers = %v, want both %d and %d", tiers, SeriesRes1m, SeriesRes10m)
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		key := fmt.Sprintf("%s|%d|%d", row.Series, row.Res, row.Ts)
		if seen[key] {
			t.Errorf("duplicate row %+v", row)
		}
		seen[key] = true
	}
}
