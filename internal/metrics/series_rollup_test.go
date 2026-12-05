package metrics_test

import (
	"testing"
	"time"

	"bellhop/internal/metrics"
)

// seriesBase — начало минутного и десятиминутного бакета одновременно.
var seriesBase = time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

// sampleKey — ключ агрегата для сравнения без учёта порядка.
type sampleKey struct {
	series string
	res    int64
	ts     int64
}

func TestSeriesRolluperFlushesOneBucketPerTier(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewSeriesRolluper()
	observations := []metrics.Observation{
		{Series: "temp.cpu.package", Value: 10},
		{Series: "temp.cpu.package", Value: 20},
	}
	if closed := rolluper.Add(seriesBase.Add(5*time.Second), observations); len(closed) != 0 {
		t.Fatalf("Add returned %d closed samples, want 0", len(closed))
	}
	if closed := rolluper.Add(seriesBase.Add(35*time.Second), observations); len(closed) != 0 {
		t.Fatalf("Add returned %d closed samples, want 0", len(closed))
	}

	samples := rolluper.FlushAll()
	if len(samples) != 2 {
		t.Fatalf("samples = %+v, want one row per tier", samples)
	}
	for _, sample := range samples {
		if sample.Series != "temp.cpu.package" || sample.Avg != 15 || sample.Max != 20 {
			t.Errorf("sample = %+v, want avg 15 max 20", sample)
		}
		if sample.Ts != seriesBase.Unix() {
			t.Errorf("ts = %d, want %d", sample.Ts, seriesBase.Unix())
		}
	}
	if samples := rolluper.FlushAll(); len(samples) != 0 {
		t.Errorf("second FlushAll returned %d buckets, want none", len(samples))
	}
}

func TestSeriesRolluperClosesBucketOnBoundary(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewSeriesRolluper()
	rolluper.Add(seriesBase.Add(58*time.Second), []metrics.Observation{
		{Series: "net.eth0.rx_bps", Value: 1},
	})
	closed := rolluper.Add(seriesBase.Add(62*time.Second), []metrics.Observation{
		{Series: "net.eth0.rx_bps", Value: 3},
	})
	if len(closed) != 1 {
		t.Fatalf("closed = %+v, want only the 60s bucket", closed)
	}
	if closed[0].Res != metrics.SeriesRes1m || closed[0].Avg != 1 || closed[0].Ts != seriesBase.Unix() {
		t.Errorf("closed[0] = %+v, want 60s bucket with value 1", closed[0])
	}
	tail := rolluper.FlushAll()
	if len(tail) != 2 {
		t.Fatalf("tail = %+v, want 60s and 600s buckets", tail)
	}
	for _, sample := range tail {
		switch sample.Res {
		case metrics.SeriesRes1m:
			if sample.Ts != seriesBase.Add(60*time.Second).Unix() || sample.Avg != 3 || sample.Max != 3 {
				t.Errorf("minute tail = %+v, want the new bucket with value 3", sample)
			}
		case metrics.SeriesRes10m:
			if sample.Ts != seriesBase.Unix() || sample.Avg != 2 || sample.Max != 3 {
				t.Errorf("ten-minute tail = %+v, want avg 2 max 3", sample)
			}
		}
	}
}

func TestSeriesRolluperNoDuplicateRows(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewSeriesRolluper()
	rolluper.Add(seriesBase.Add(time.Second), []metrics.Observation{
		{Series: "disk./.used_bytes", Value: 5},
		{Series: "disk./.used_bytes", Value: 7},
	})
	first := rolluper.FlushAll()
	second := rolluper.FlushAll()
	if len(first) != 2 {
		t.Fatalf("first flush = %+v, want two tiers", first)
	}
	if len(second) != 0 {
		t.Fatalf("second flush = %+v, want no rows", second)
	}
	seen := make(map[sampleKey]bool, len(first))
	for _, sample := range first {
		key := sampleKey{series: sample.Series, res: sample.Res, ts: sample.Ts}
		if seen[key] {
			t.Errorf("duplicate row %+v", key)
		}
		seen[key] = true
	}
}

func TestSeriesRolluperBackwardClockFlushesOpenBuckets(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewSeriesRolluper()
	rolluper.Add(seriesBase.Add(10*time.Second), []metrics.Observation{
		{Series: "pi.throttled", Value: 1},
	})

	closed := rolluper.Add(seriesBase.Add(-10*time.Second), []metrics.Observation{
		{Series: "pi.throttled", Value: 2},
	})
	if len(closed) != 2 {
		t.Fatalf("closed = %+v, want both tiers flushed on a backward step", closed)
	}
	for _, sample := range closed {
		if sample.Avg != 1 {
			t.Errorf("closed sample = %+v, want the pre-step value 1", sample)
		}
	}

	// Новый бакет начинается с текущего момента и не смешивается со старым.
	tail := rolluper.FlushAll()
	if len(tail) != 2 {
		t.Fatalf("tail = %+v, want two tiers", tail)
	}
	for _, sample := range tail {
		if sample.Avg != 2 {
			t.Errorf("tail sample = %+v, want the post-step value 2", sample)
		}
		if sample.Ts > seriesBase.Add(-10*time.Second).Unix() {
			t.Errorf("tail ts = %d, want a bucket at or before the stepped-back time", sample.Ts)
		}
	}
}

func TestSeriesRolluperSortsSamples(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewSeriesRolluper()
	rolluper.Add(seriesBase, []metrics.Observation{
		{Series: "temp.b", Value: 1},
		{Series: "temp.a", Value: 2},
	})
	samples := rolluper.FlushAll()
	if len(samples) != 4 {
		t.Fatalf("samples = %+v, want four rows", samples)
	}
	if samples[0].Series != "temp.a" || samples[1].Series != "temp.b" {
		t.Errorf("samples are not sorted by series: %+v", samples)
	}
}

func TestSeriesRolluperUsesObservationTime(t *testing.T) {
	t.Parallel()

	rolluper := metrics.NewSeriesRolluper()
	measured := time.Date(2026, time.January, 2, 3, 0, 30, 0, time.UTC)
	// Наблюдение измерено в 3:00:30, а до свёртки дошло на тике 3:01:05:
	// бакет должен строиться по времени измерения.
	rolluper.Add(measured.Add(35*time.Second), []metrics.Observation{
		{Series: "ping.1.1.1.1.loss", Value: 1, At: measured},
	})

	want := measured.Truncate(time.Minute).Unix()
	closed := rolluper.FlushAll()
	if len(closed) != 2 {
		t.Fatalf("closed = %+v, want both tiers", closed)
	}
	for _, sample := range closed {
		if sample.Ts != want {
			t.Errorf("sample res=%d ts=%d, want %d", sample.Res, sample.Ts, want)
		}
	}
}
