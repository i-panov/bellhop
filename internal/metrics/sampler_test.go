package metrics

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeStore копит пачки и отдаёт заданное число дубликатов.
type fakeStore struct {
	mu      sync.Mutex
	batches [][]Sample
	dups    int64
}

// InsertSamples записывает пачку в память.
func (fake *fakeStore) InsertSamples(_ context.Context, samples []Sample) (int64, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.batches = append(fake.batches, slices.Clone(samples))

	return fake.dups, nil
}

// stored возвращает все сохранённые агрегаты в порядке записи.
func (fake *fakeStore) stored() []Sample {
	fake.mu.Lock()
	defer fake.mu.Unlock()

	var all []Sample
	for _, batch := range fake.batches {
		all = append(all, batch...)
	}

	return all
}

func TestSamplerStopFlushesAllTiers(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	sampler := NewSampler()
	sampler.Store = store
	sampler.Rolluper.Add(Snapshot{At: time.Now(), CPU: 10, TempC: 40})
	sampler.Stop(context.Background())

	samples := store.stored()
	stored := make(map[int64]int, len(samples))
	for _, sample := range samples {
		stored[sample.Res]++
	}
	for _, tier := range tierTable {
		if stored[tier.Res] != 1 {
			t.Errorf("res=%d stored %d rows, want 1", tier.Res, stored[tier.Res])
		}
	}

	// Повторный Stop не пишет пустые бакеты.
	sampler.Stop(context.Background())
	if got := len(store.stored()); got != len(samples) {
		t.Errorf("second Stop stored %d rows, want %d", got, len(samples))
	}
}

func TestSamplerDropsOldestBatch(t *testing.T) {
	t.Parallel()

	sampler := NewSampler()
	sampler.Store = &fakeStore{}
	sampler.batches = make(chan []Sample, batchBuffer)
	sampler.enqueueBatches(context.Background(), []Sample{{Res: Res10s, Ts: 1}})
	sampler.enqueueBatches(context.Background(), []Sample{{Res: Res10s, Ts: 2}})

	if got := sampler.DroppedBatches(); got != 1 {
		t.Errorf("DroppedBatches() = %d, want 1", got)
	}
	batch := <-sampler.batches
	if len(batch) != 1 || batch[0].Ts != 2 {
		t.Errorf("queued batch = %+v, want the newer ts 2", batch)
	}
}

func TestSamplerFlushesBeforeAddingSample(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	sampler := NewSampler()
	sampler.Store = store
	sampler.Rolluper.Add(Snapshot{At: time.Now().Add(-2 * time.Minute), CPU: 5, TempC: 40})
	sampler.Collect(context.Background())

	samples := store.stored()
	if len(samples) < 2 {
		t.Fatalf("stored %d samples, want the due 10s and 1m buckets", len(samples))
	}
	for _, sample := range samples {
		if sample.CPUAvg != 5 {
			t.Errorf("res=%d CPUAvg = %v, want 5: the fresh sample must start a new bucket",
				sample.Res, sample.CPUAvg)
		}
	}
}

func TestSamplerRunStopsAndFlushes(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	sampler := NewSampler()
	sampler.Store = store
	sampler.Interval = time.Millisecond
	first := make(chan struct{})
	var once sync.Once
	sampler.OnSample = func(Snapshot) {
		once.Do(func() { close(first) })
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sampler.Run(ctx)
	}()

	select {
	case <-first:
	case <-time.After(2 * time.Second):
		t.Fatal("sampler did not produce a sample")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after context cancel")
	}

	stored := make(map[int64]bool)
	for _, sample := range store.stored() {
		stored[sample.Res] = true
	}
	for _, tier := range tierTable {
		if !stored[tier.Res] {
			t.Errorf("res=%d was not stored on shutdown", tier.Res)
		}
	}
}
