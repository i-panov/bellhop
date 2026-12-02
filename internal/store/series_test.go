package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/metrics"
	"bellhop/internal/store/storetest"
)

// seriesBase — начало часа, чтобы бакеты были предсказуемыми.
var seriesBase = time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC).Unix()

// seriesRows строит агрегаты серии с заданным разрешением и метками.
func seriesRows(series string, res, base, step int64, values ...float64) []metrics.SeriesSample {
	rows := make([]metrics.SeriesSample, len(values))
	for index, value := range values {
		rows[index] = metrics.SeriesSample{
			Series: series,
			Res:    res,
			Ts:     base + int64(index)*step,
			Avg:    value,
			Max:    value,
		}
	}

	return rows
}

func TestInsertSeriesCountsDuplicates(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "series.db"))
	rows := seriesRows("temp.cpu.package", metrics.SeriesRes1m, seriesBase, 60, 40, 42)

	duplicates, err := st.InsertSeries(t.Context(), rows)
	if err != nil {
		t.Fatalf("InsertSeries: %v", err)
	}
	if duplicates != 0 {
		t.Errorf("duplicates = %d, want 0", duplicates)
	}

	duplicates, err = st.InsertSeries(t.Context(), rows)
	if err != nil {
		t.Fatalf("reinsert series: %v", err)
	}
	if duplicates != int64(len(rows)) {
		t.Errorf("duplicates = %d, want %d", duplicates, len(rows))
	}

	names, err := st.SeriesNames(t.Context())
	if err != nil {
		t.Fatalf("SeriesNames: %v", err)
	}
	if len(names) != 1 || names[0] != "temp.cpu.package" {
		t.Errorf("names = %v, want one series", names)
	}
}

func TestInsertSeriesRejectsEmptySeries(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "series.db"))
	_, err := st.InsertSeries(t.Context(), []metrics.SeriesSample{{Res: metrics.SeriesRes1m, Ts: seriesBase}})
	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("InsertSeries error = %v, want errs.ErrInvalid", err)
	}
}

func TestSeriesHistoryBucketsValues(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "series.db"))
	rows := seriesRows("net.eth0.rx_bps", metrics.SeriesRes1m, seriesBase, 60, 10, 20, 30)
	if _, err := st.InsertSeries(t.Context(), rows); err != nil {
		t.Fatalf("InsertSeries: %v", err)
	}

	points, err := st.SeriesHistory(t.Context(), "net.eth0.rx_bps", int(metrics.SeriesRes1m),
		seriesBase, seriesBase+180, 120)
	if err != nil {
		t.Fatalf("SeriesHistory: %v", err)
	}
	if len(points) != 2 {
		t.Fatalf("points = %+v, want two buckets", points)
	}
	if points[0].At.Unix() != seriesBase || points[0].Value != 15 {
		t.Errorf("points[0] = %+v, want base with average 15", points[0])
	}
	if points[1].At.Unix() != seriesBase+120 || points[1].Value != 30 {
		t.Errorf("points[1] = %+v, want base+120 with value 30", points[1])
	}
}

func TestSeriesHistoryIsScopedBySeries(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "series.db"))
	if _, err := st.InsertSeries(t.Context(), seriesRows("temp.a", metrics.SeriesRes1m, seriesBase, 60, 1, 2)); err != nil {
		t.Fatalf("InsertSeries a: %v", err)
	}
	if _, err := st.InsertSeries(t.Context(), seriesRows("temp.b", metrics.SeriesRes1m, seriesBase, 60, 100)); err != nil {
		t.Fatalf("InsertSeries b: %v", err)
	}

	points, err := st.SeriesHistory(t.Context(), "temp.a", int(metrics.SeriesRes1m),
		seriesBase, seriesBase+120, int(metrics.SeriesRes1m))
	if err != nil {
		t.Fatalf("SeriesHistory: %v", err)
	}
	if len(points) != 2 || points[0].Value != 1 || points[1].Value != 2 {
		t.Errorf("points = %+v, want only series temp.a", points)
	}
}

func TestPruneSeriesIsScopedByResolution(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "series.db"))
	minute := seriesRows("temp.cpu.package", metrics.SeriesRes1m, seriesBase, 60, 1, 2)
	tenMinute := seriesRows("temp.cpu.package", metrics.SeriesRes10m, seriesBase, 600, 1, 2)
	rows := append(append([]metrics.SeriesSample{}, minute...), tenMinute...)
	if _, err := st.InsertSeries(t.Context(), rows); err != nil {
		t.Fatalf("InsertSeries: %v", err)
	}

	removed, err := st.PruneSeries(t.Context(), int(metrics.SeriesRes1m), seriesBase+60)
	if err != nil {
		t.Fatalf("PruneSeries: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want the single old minute row", removed)
	}

	points, err := st.SeriesHistory(t.Context(), "temp.cpu.package", int(metrics.SeriesRes10m),
		seriesBase, seriesBase+1200, int(metrics.SeriesRes10m))
	if err != nil {
		t.Fatalf("SeriesHistory: %v", err)
	}
	if len(points) != 2 {
		t.Errorf("ten-minute points = %+v, want both rows intact", points)
	}
}

func TestSeriesNamesReturnsSortedUniqueNames(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "series.db"))
	rows := append(
		seriesRows("temp.z", metrics.SeriesRes1m, seriesBase, 60, 1),
		seriesRows("temp.a", metrics.SeriesRes1m, seriesBase, 60, 1)...,
	)
	rows = append(rows, seriesRows("temp.z", metrics.SeriesRes1m, seriesBase+60, 60, 2)...)
	if _, err := st.InsertSeries(t.Context(), rows); err != nil {
		t.Fatalf("InsertSeries: %v", err)
	}

	names, err := st.SeriesNames(context.Background())
	if err != nil {
		t.Fatalf("SeriesNames: %v", err)
	}
	if len(names) != 2 || names[0] != "temp.a" || names[1] != "temp.z" {
		t.Errorf("names = %v, want sorted unique [temp.a temp.z]", names)
	}
}
