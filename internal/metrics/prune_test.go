package metrics

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// errPruneFake — сбой подменного прунера.
var errPruneFake = errors.New("prune failed")

// pruneCall — один вызов PruneSamples.
type pruneCall struct {
	res    int64
	before int64
}

// fakePruner запоминает вызовы и умеет падать по разрешению.
type fakePruner struct {
	mu      sync.Mutex
	calls   []pruneCall
	errs    map[int64]error
	newest  map[int64]int64
	removed int64
}

// NewestSampleTs возвращает заданное время последней точки (0 по умолчанию).
func (fake *fakePruner) NewestSampleTs(_ context.Context, res int64) (int64, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()

	return fake.newest[res], nil
}

// PruneSamples записывает вызов и возвращает заданный результат.
func (fake *fakePruner) PruneSamples(_ context.Context, res, before int64) (int64, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.calls = append(fake.calls, pruneCall{res: res, before: before})
	if err := fake.errs[res]; err != nil {
		return 0, err
	}

	return fake.removed, nil
}

// snapshot возвращает копию вызовов.
func (fake *fakePruner) snapshot() []pruneCall {
	fake.mu.Lock()
	defer fake.mu.Unlock()

	return append([]pruneCall(nil), fake.calls...)
}

// testTiers — разрешения с настроенными по умолчанию сроками хранения.
func testTiers() []TierRetention {
	return []TierRetention{
		{Res: Res10s, Retention: 6 * time.Hour},
		{Res: Res1m, Retention: 168 * time.Hour},
		{Res: Res10m, Retention: 1440 * time.Hour},
		{Res: Res1h, Retention: 17520 * time.Hour},
	}
}

func TestPruneTiersOneCallPerTier(t *testing.T) {
	t.Parallel()

	pruner := &fakePruner{removed: 5}
	tiers := testTiers()
	now := time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

	pruneTiers(context.Background(), pruner, tiers, map[int64]int64{}, now, slog.Default())

	calls := pruner.snapshot()
	if len(calls) != len(tiers) {
		t.Fatalf("calls = %d, want %d", len(calls), len(tiers))
	}
	for index, call := range calls {
		want := now.Add(-tiers[index].Retention).Unix()
		if call.res != tiers[index].Res || call.before != want {
			t.Errorf("call[%d] = res %d before %d, want res %d before %d",
				index, call.res, call.before, tiers[index].Res, want)
		}
	}
}

func TestPruneTiersAnchorsOnNewestSample(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)
	newest := now.Add(-time.Hour).Unix()
	pruner := &fakePruner{newest: map[int64]int64{Res10s: newest}}
	tiers := testTiers()

	pruneTiers(context.Background(), pruner, tiers, map[int64]int64{}, now, slog.Default())

	calls := pruner.snapshot()
	if len(calls) == 0 || calls[0].res != Res10s {
		t.Fatalf("calls = %+v, want the 10s tier first", calls)
	}
	want := time.Unix(newest, 0).Add(-tiers[0].Retention).Unix()
	if calls[0].before != want {
		t.Errorf("before = %d, want %d (anchored on the newest sample)", calls[0].before, want)
	}
}

func TestPruneTiersContinuesAfterError(t *testing.T) {
	t.Parallel()

	pruner := &fakePruner{errs: map[int64]error{Res1m: errPruneFake}}
	tiers := testTiers()
	now := time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

	pruneTiers(context.Background(), pruner, tiers, map[int64]int64{}, now, slog.Default())

	if calls := pruner.snapshot(); len(calls) != len(tiers) {
		t.Fatalf("calls = %d, want all %d tiers attempted", len(calls), len(tiers))
	}
}

func TestPruneTiersSkipsOnForwardClockStep(t *testing.T) {
	t.Parallel()

	pruner := &fakePruner{}
	tiers := testTiers()
	now := time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)
	last := make(map[int64]int64)

	pruneTiers(context.Background(), pruner, tiers, last, now, slog.Default())
	if calls := pruner.snapshot(); len(calls) != len(tiers) {
		t.Fatalf("first run calls = %d, want %d", len(calls), len(tiers))
	}

	// Скачок на трое суток вперёд: чистка всех разрешений пропускается.
	pruneTiers(context.Background(), pruner, tiers, last, now.Add(3*24*time.Hour), slog.Default())
	if calls := pruner.snapshot(); len(calls) != len(tiers) {
		t.Fatalf("after clock step calls = %d, want %d (no new prunes)", len(calls), len(tiers))
	}

	// Часы вернулись: чистка снова разрешена.
	pruneTiers(context.Background(), pruner, tiers, last, now.Add(time.Hour), slog.Default())
	if calls := pruner.snapshot(); len(calls) != 2*len(tiers) {
		t.Fatalf("after clock recovery calls = %d, want %d", len(calls), 2*len(tiers))
	}
}

func TestPruneTiersStopsOnCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pruner := &fakePruner{}

	pruneTiers(ctx, pruner, testTiers(), map[int64]int64{}, time.Now(), slog.Default())

	if calls := pruner.snapshot(); len(calls) != 0 {
		t.Fatalf("calls after cancel = %d, want 0", len(calls))
	}
}

func TestPruneLoopStopsOnCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		PruneLoop(ctx, &fakePruner{}, testTiers(), slog.Default())
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("PruneLoop did not return after context cancel")
	}
}
