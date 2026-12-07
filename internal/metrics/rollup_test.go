package metrics_test

import (
	"testing"
	"time"

	"bellhop/internal/metrics"
)

// rollupBase — начало часового бакета, чтобы метки времени были предсказуемы.
var rollupBase = time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

// newRolluperWithSamples создаёт Rolluper с двумя замерами в начале часа.
func newRolluperWithSamples() *metrics.Rolluper {
	rolluper := metrics.NewRolluper()
	rolluper.Add(metrics.Snapshot{At: rollupBase, CPU: 10, TempC: 40, MemUsed: 100})
	rolluper.Add(metrics.Snapshot{At: rollupBase.Add(5 * time.Second), CPU: 20, TempC: 50, MemUsed: 200})

	return rolluper
}

func TestRolluperClosesOneBucketPerTier(t *testing.T) {
	t.Parallel()

	rolluper := newRolluperWithSamples()

	// К base+10s истекает только десятисекундный бакет.
	samples, ok := rolluper.Flush(rollupBase.Add(10 * time.Second))
	if !ok || len(samples) != 1 {
		t.Fatalf("Flush(+10s) = %+v, %v, want exactly one sample", samples, ok)
	}
	got := samples[0]
	if got.Res != metrics.Res10s || got.Ts != rollupBase.Unix() {
		t.Errorf("sample key = res %d ts %d, want res 10 ts %d", got.Res, got.Ts, rollupBase.Unix())
	}
	if got.CPUAvg != 15 || got.CPUMax != 20 {
		t.Errorf("CPU = %v/%v, want avg 15 max 20", got.CPUAvg, got.CPUMax)
	}
	if got.TempAvg != 45 || got.TempMax != 50 {
		t.Errorf("temp = %v/%v, want avg 45 max 50", got.TempAvg, got.TempMax)
	}
	if got.MemUsed != 200 {
		t.Errorf("MemUsed = %d, want the last sample value 200", got.MemUsed)
	}

	// Пустой десятисекундный бакет не пишется.
	if samples, ok := rolluper.Flush(rollupBase.Add(20 * time.Second)); ok || len(samples) != 0 {
		t.Fatalf("Flush(empty) = %+v, %v, want no samples", samples, ok)
	}

	// К base+600s истекают минутный и десятиминутный бакеты, часовой ещё открыт.
	samples, ok = rolluper.Flush(rollupBase.Add(600 * time.Second))
	if !ok || len(samples) != 2 {
		t.Fatalf("Flush(+600s) = %+v, %v, want two samples", samples, ok)
	}
	for _, sample := range samples {
		if sample.Ts != rollupBase.Unix() {
			t.Errorf("sample ts = %d, want %d", sample.Ts, rollupBase.Unix())
		}
	}
	if samples[0].Res != metrics.Res1m || samples[1].Res != metrics.Res10m {
		t.Errorf("resolutions = %d, %d, want 60, 600", samples[0].Res, samples[1].Res)
	}

	// Часовой бакет закрывается только к base+3600s.
	samples, ok = rolluper.Flush(rollupBase.Add(3600 * time.Second))
	if !ok || len(samples) != 1 || samples[0].Res != metrics.Res1h {
		t.Fatalf("Flush(+3600s) = %+v, %v, want one hourly sample", samples, ok)
	}
}

func TestRolluperEmpty(t *testing.T) {
	t.Parallel()

	if samples, ok := metrics.NewRolluper().Flush(rollupBase); ok || len(samples) != 0 {
		t.Fatalf("Flush(empty) = %+v, %v, want no samples", samples, ok)
	}
}

func TestRolluperStartsNewBucketsAfterFlush(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewRolluper()
	rolluper.Add(metrics.Snapshot{At: rollupBase, CPU: 10})
	if _, ok := rolluper.Flush(rollupBase.Add(10 * time.Second)); !ok {
		t.Fatal("Flush(+10s) = false, want the first 10s bucket")
	}

	// Следующий замер попадает в бакет base+10s, а не в закрытый base.
	rolluper.Add(metrics.Snapshot{At: rollupBase.Add(10 * time.Second), CPU: 30})
	samples, ok := rolluper.Flush(rollupBase.Add(20 * time.Second))
	if !ok || len(samples) != 1 {
		t.Fatalf("Flush(+20s) = %+v, %v, want one sample", samples, ok)
	}
	if samples[0].Ts != rollupBase.Add(10*time.Second).Unix() {
		t.Errorf("ts = %d, want %d", samples[0].Ts, rollupBase.Add(10*time.Second).Unix())
	}
	if samples[0].CPUAvg != 30 {
		t.Errorf("CPUAvg = %v, want 30", samples[0].CPUAvg)
	}
}

func TestSnapshotPoint(t *testing.T) {
	t.Parallel()

	snap := metrics.Snapshot{
		At: rollupBase, CPU: 12, MemUsed: 3, MemTotal: 4, SwapUsed: 8,
		TempC: 40, DiskUsed: 5, DiskTotal: 6, Load1: 0.7, Load5: 1, Load15: 2, UptimeSec: 9,
	}
	want := metrics.Point{
		At: rollupBase, CPU: 12, CPUMax: 12, MemUsed: 3, MemTotal: 4, TempC: 40, TempMax: 40,
		DiskUsed: 5, DiskTotal: 6, Load1: 0.7,
	}
	if got := snap.Point(); got != want {
		t.Errorf("Point() = %+v, want %+v", got, want)
	}
}

func TestRolluperNeverEmitsBucketTwice(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewRolluper()
	seen := make(map[[2]int64]struct{})
	now := rollupBase
	for range 240 {
		rolluper.Add(metrics.Snapshot{At: now, CPU: 1, TempC: 40})
		now = now.Add(5 * time.Second)
		samples, ok := rolluper.Flush(now)
		if !ok {
			continue
		}
		for _, sample := range samples {
			key := [2]int64{sample.Res, sample.Ts}
			if _, duplicate := seen[key]; duplicate {
				t.Fatalf("bucket res=%d ts=%d emitted twice", sample.Res, sample.Ts)
			}
			seen[key] = struct{}{}
			if end := sample.Ts + sample.Res; end > now.Unix() {
				t.Errorf("bucket res=%d ts=%d emitted before its end %d > now %d",
					sample.Res, sample.Ts, end, now.Unix())
			}
		}
	}
	if len(seen) == 0 {
		t.Fatal("no buckets were emitted")
	}
}

func TestRolluperClosesBucketsOnClockStep(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewRolluper()
	rolluper.Add(metrics.Snapshot{At: rollupBase, CPU: 10, TempC: 40})
	rolluper.Add(metrics.Snapshot{At: rollupBase.Add(5 * time.Second), CPU: 20, TempC: 50})

	// Десятисекундный бакет закрывается штатно, остальные ещё открыты.
	if samples, ok := rolluper.Flush(rollupBase.Add(10 * time.Second)); !ok || len(samples) != 1 {
		t.Fatalf("Flush(+10s) = %+v, %v, want the 10s bucket", samples, ok)
	}

	// Откат часов: открытые бакеты закрываются сразу и не смешиваются с
	// замером из прошлого.
	closed := rolluper.Add(metrics.Snapshot{At: rollupBase.Add(-time.Minute), CPU: 1})
	if len(closed) != 3 {
		t.Fatalf("Add(backwards) closed %d buckets, want 3 (1m, 10m, 1h)", len(closed))
	}
	for _, sample := range closed {
		if sample.CPUAvg != 15 || sample.TempAvg != 45 {
			t.Errorf("bucket res=%d = cpu %v temp %v, want averages 15/45",
				sample.Res, sample.CPUAvg, sample.TempAvg)
		}
	}
}

func TestRolluperStepBackIntoSameWindow(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewRolluper()
	rolluper.Add(metrics.Snapshot{At: rollupBase.Add(3 * time.Second), CPU: 10, TempC: 40})
	rolluper.Add(metrics.Snapshot{At: rollupBase.Add(7 * time.Second), CPU: 20, TempC: 50})

	// Шаг назад внутри того же десятисекундного окна: бакет не закрывается
	// досрочно, иначе повторный (res, ts) проигнорируется хранилищем и свежие
	// данные потеряются.
	closed := rolluper.Add(metrics.Snapshot{At: rollupBase.Add(2 * time.Second), CPU: 30, TempC: 60})
	for _, sample := range closed {
		if sample.Res == metrics.Res10s {
			t.Fatalf("10s bucket closed on same-window step back: %+v", sample)
		}
	}

	samples, ok := rolluper.Flush(rollupBase.Add(10 * time.Second))
	if !ok {
		t.Fatal("Flush(+10s) = none, want the 10s bucket")
	}
	var ten *metrics.Sample
	for index := range samples {
		if samples[index].Res == metrics.Res10s {
			ten = &samples[index]
		}
	}
	if ten == nil {
		t.Fatal("10s bucket missing after flush")
	}
	if ten.CPUAvg != 20 || ten.TempAvg != 50 {
		t.Errorf("10s bucket = cpu %v temp %v, want averages of 10/20/30 and 40/50/60", ten.CPUAvg, ten.TempAvg)
	}
}
