package store_test

import (
	"errors"
	"path/filepath"
	"testing"

	"bellhop/internal/errs"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// TestMetricsIntervalPersistsAcrossReopen проверяет, что выбранный период
// опроса переживает закрытие и повторное открытие базы.
func TestMetricsIntervalPersistsAcrossReopen(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "settings.db")
	first, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, found, readErr := first.MetricsInterval(t.Context()); readErr != nil || found {
		t.Fatalf("MetricsInterval() before save = (_, %v, %v), want missing", found, readErr)
	}
	if err := first.SetMetricsInterval(t.Context(), 10); err != nil {
		t.Fatalf("SetMetricsInterval() error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reopened := storetest.Open(t, path)
	seconds, found, err := reopened.MetricsInterval(t.Context())
	if err != nil {
		t.Fatalf("MetricsInterval() error = %v", err)
	}
	if !found || seconds != 10 {
		t.Errorf("MetricsInterval() = (%d, %v), want (10, true)", seconds, found)
	}
}

// TestMetricsIntervalIgnoresCorruptValue проверяет, что испорченное значение
// считается отсутствующим: панель возьмёт период из конфига.
func TestMetricsIntervalIgnoresCorruptValue(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "settings.db"))
	if err := st.SetSetting(t.Context(), "metrics_interval_sec", "ten seconds"); err != nil {
		t.Fatalf("SetSetting() error = %v", err)
	}
	seconds, found, err := st.MetricsInterval(t.Context())
	if err != nil {
		t.Fatalf("MetricsInterval() error = %v", err)
	}
	if found || seconds != 0 {
		t.Errorf("MetricsInterval() = (%d, %v), want (0, false)", seconds, found)
	}
}

// TestSetMetricsIntervalRejectsNonPositive проверяет отказ на неположительный
// период: такая запись бессмысленна.
func TestSetMetricsIntervalRejectsNonPositive(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "settings.db"))
	if err := st.SetMetricsInterval(t.Context(), 0); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("SetMetricsInterval(0) error = %v, want errs.ErrInvalid", err)
	}
}
