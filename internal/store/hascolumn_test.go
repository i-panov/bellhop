package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite" // драйвер без cgo, регистрирует имя "sqlite"
)

// TestHasColumnUnknownTable проверяет, что неизвестная таблица даёт false
// без ошибки: чужое имя не попадает в запрос благодаря белому списку.
func TestHasColumnUnknownTable(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "cols.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test db: %v", err)
		}
	})
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE scripts (
		id INTEGER PRIMARY KEY,
		name TEXT NOT NULL
	)`); err != nil {
		t.Fatalf("create scripts: %v", err)
	}

	cases := []struct {
		name   string
		table  string
		column string
		want   bool
	}{
		{name: "existing column", table: "scripts", column: "name", want: true},
		{name: "missing column", table: "scripts", column: "workdir", want: false},
		{name: "unknown table", table: "no_such_table", column: "id", want: false},
		{name: "injection", table: `scripts" OR "1"="1`, column: "name", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Транзакция своя у каждого подтеста: параллельные чтения не
			// делят курсор.
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatalf("begin tx: %v", err)
			}
			defer func() { _ = tx.Rollback() }()

			got, err := hasColumn(t.Context(), tx, tc.table, tc.column)
			if err != nil {
				t.Fatalf("hasColumn(%q, %q): %v", tc.table, tc.column, err)
			}
			if got != tc.want {
				t.Errorf("hasColumn(%q, %q) = %v, want %v", tc.table, tc.column, got, tc.want)
			}
		})
	}
}

// TestQuoteIdentDoublesQuotes проверяет экранирование идентификатора:
// внутренняя кавычка удваивается и не закрывает литерал.
func TestQuoteIdentDoublesQuotes(t *testing.T) {
	t.Parallel()

	if got, want := quoteIdent(`weird"name`), `"weird""name"`; got != want {
		t.Errorf("quoteIdent = %s, want %s", got, want)
	}
}
