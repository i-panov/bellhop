// Package storetest содержит тестовые хелперы хранилища.
package storetest

import (
	"testing"

	"bellhop/internal/store"
)

// Open открывает временную базу и закрывает её после теста.
func Open(tb testing.TB, path string) *store.Store {
	tb.Helper()

	st, err := store.Open(tb.Context(), path)
	if err != nil {
		tb.Fatalf("open store %q: %v", path, err)
	}
	tb.Cleanup(func() {
		if err := st.Close(); err != nil {
			tb.Errorf("close store %q: %v", path, err)
		}
	})
	return st
}
