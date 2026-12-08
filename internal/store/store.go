// Package store хранит состояние Bellhop в SQLite.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // драйвер без cgo

	"bellhop/internal/errs"
)

// Store — обёртка над SQLite с миграциями.
type Store struct {
	db *sql.DB
}

// rowScanner — общий интерфейс *sql.Row и *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// schemaStatements — идемпотентные DDL-операторы схемы.
var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS scripts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL,
		path TEXT NOT NULL DEFAULT '',
		args TEXT NOT NULL DEFAULT '[]',
		timeout_sec INTEGER NOT NULL DEFAULT 300,
		require_confirm INTEGER NOT NULL DEFAULT 0,
		dangerous INTEGER NOT NULL DEFAULT 0,
		notify INTEGER NOT NULL DEFAULT 0,
		grp TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE TABLE IF NOT EXISTS runs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		script_id INTEGER NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
		status TEXT NOT NULL,
		exit_code INTEGER,
		started_at TIMESTAMP NOT NULL,
		finished_at TIMESTAMP,
		device TEXT NOT NULL DEFAULT '',
		ip TEXT NOT NULL DEFAULT '',
		log_path TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS runs_by_script ON runs(script_id, id DESC)`,
	`CREATE TABLE IF NOT EXISTS devices (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		last_seen TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		revoked INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE IF NOT EXISTS sessions (
		token_hash TEXT PRIMARY KEY,
		device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
		expires_at TIMESTAMP NOT NULL,
		stepup_until TIMESTAMP
	)`,
	`CREATE INDEX IF NOT EXISTS sessions_by_device ON sessions(device_id)`,
	`CREATE TABLE IF NOT EXISTS pair_tokens (
		token_hash TEXT PRIMARY KEY,
		expires_at TIMESTAMP NOT NULL,
		used INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE IF NOT EXISTS webauthn_credentials (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
		credential_id BLOB NOT NULL UNIQUE,
		public_key BLOB NOT NULL,
		sign_count INTEGER NOT NULL DEFAULT 0,
		backup_eligible INTEGER NOT NULL DEFAULT 0,
		backup_state INTEGER NOT NULL DEFAULT 0,
		transports TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE INDEX IF NOT EXISTS webauthn_credentials_by_device ON webauthn_credentials(device_id)`,
	`CREATE TABLE IF NOT EXISTS push_subscriptions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
		endpoint TEXT NOT NULL UNIQUE,
		p256dh TEXT NOT NULL,
		auth TEXT NOT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE INDEX IF NOT EXISTS push_subscriptions_by_device ON push_subscriptions(device_id)`,
	`CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS webauthn_challenges (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		expires_at INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS webauthn_challenges_by_expiry
		ON webauthn_challenges(expires_at)`,
	`CREATE TABLE IF NOT EXISTS metric_samples (
		res INTEGER NOT NULL,
		ts INTEGER NOT NULL,
		cpu_avg REAL NOT NULL,
		cpu_max REAL NOT NULL,
		mem_used INTEGER NOT NULL,
		mem_total INTEGER NOT NULL,
		swap_used INTEGER NOT NULL,
		temp_avg REAL NOT NULL,
		temp_max REAL NOT NULL,
		disk_used INTEGER NOT NULL,
		disk_total INTEGER NOT NULL,
		load1 REAL NOT NULL,
		load5 REAL NOT NULL,
		load15 REAL NOT NULL,
		uptime_sec REAL NOT NULL,
		PRIMARY KEY (res, ts)
	) WITHOUT ROWID`,
	`CREATE TABLE IF NOT EXISTS series_samples (
		series TEXT NOT NULL,
		res INTEGER NOT NULL,
		ts INTEGER NOT NULL,
		avg REAL NOT NULL,
		max REAL NOT NULL,
		PRIMARY KEY (series, res, ts)
	) WITHOUT ROWID`,
}

// schemaVersion — текущая версия схемы в PRAGMA user_version. Изменение схемы
// поднимает версию и добавляет отдельный шаг миграции: CREATE TABLE IF NOT EXISTS
// сам по себе не умеет добавлять колонки в существующие таблицы.
const schemaVersion = 5

// columnMigrations — идемпотентные ALTER TABLE для баз, созданных до появления
// новых колонок. CREATE TABLE IF NOT EXISTS их не добавляет.
var columnMigrations = []struct {
	table     string
	column    string
	statement string
}{
	{
		table:  "webauthn_credentials", //nolint:goconst // см. knownTables ниже
		column: "backup_eligible",
		statement: `ALTER TABLE webauthn_credentials
			ADD COLUMN backup_eligible INTEGER NOT NULL DEFAULT 0`,
	},
	{
		table:  "webauthn_credentials",
		column: "backup_state",
		statement: `ALTER TABLE webauthn_credentials
			ADD COLUMN backup_state INTEGER NOT NULL DEFAULT 0`,
	},
}

// droppedColumns — колонки, удалённые из модели: per-script workdir, env_file
// и inline-команда (решение B2: inline-скрипты удалены, а не чинены).
var droppedColumns = []struct {
	table     string
	column    string
	statement string
}{
	{table: "scripts", column: "workdir", statement: `ALTER TABLE scripts DROP COLUMN workdir`}, //nolint:goconst // см. knownTables ниже
	{table: "scripts", column: "env_file", statement: `ALTER TABLE scripts DROP COLUMN env_file`},
	{table: "scripts", column: "inline", statement: `ALTER TABLE scripts DROP COLUMN inline`},
}

// Open открывает базу по абсолютному пути path и применяет миграции.
// Относительный путь отклоняется с errs.ErrInvalid.
func Open(ctx context.Context, path string) (*Store, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: store path %q must be absolute", errs.ErrInvalid, path)
	}
	// synchronous(NORMAL) в WAL теряет не больше последнего коммита при
	// отключении питания — для метрик это верный компромисс.
	dsn := (&url.URL{Scheme: "file", Path: path}).String() +
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)" +
		"&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// WAL: один писатель и несколько читателей; 4 соединений хватает, а
	// бессрочные соединения не пересоздают pragmas из DSN.
	db.SetMaxOpenConns(4)
	db.SetConnMaxLifetime(0)

	st := &Store{db: db}
	if err := st.migrate(ctx); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	if err := secureDatabaseFiles(path); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	return st, nil
}

// Close закрывает соединение с базой.
func (st *Store) Close() error {
	return st.db.Close()
}

// migrate применяет схему, добавляет недостающие колонки и фиксирует версию:
// существующие таблицы создаются IF NOT EXISTS, поэтому база прошлой версии
// обновляется на месте.
func (st *Store) migrate(ctx context.Context) error {
	version, err := st.schemaVersionOf(ctx)
	if err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("%w: database schema version %d is newer than supported %d", errs.ErrInvalid, version, schemaVersion)
	}
	if version == schemaVersion {
		return nil
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migrate tx: %w", err)
	}
	// Откат уже зафиксированной транзакции возвращает sql.ErrTxDone.
	defer func() {
		//nolint:errcheck,gosec // откат завершённой транзакции не влияет на данные
		tx.Rollback()
	}()
	for i, statement := range schemaStatements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("migrate statement %d: %w", i, err)
		}
	}
	for _, migration := range columnMigrations {
		exists, err := hasColumn(ctx, tx, migration.table, migration.column)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := tx.ExecContext(ctx, migration.statement); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", migration.table, migration.column, err)
		}
	}
	for _, drop := range droppedColumns {
		exists, err := hasColumn(ctx, tx, drop.table, drop.column)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if _, err := tx.ExecContext(ctx, drop.statement); err != nil {
			return fmt.Errorf("drop %s.%s: %w", drop.table, drop.column, err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return fmt.Errorf("set schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrate: %w", err)
	}

	return nil
}

// schemaVersionOf читает версию схемы из заголовка базы.
func (st *Store) schemaVersionOf(ctx context.Context) (int, error) {
	var version int
	if err := st.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}

	return version, nil
}

// secureDatabaseFiles приводит файлы SQLite к 0600: каталог данных мог быть
// предсоздан с широкими правами, а в базе лежат сессии, passkey и ключи push.
func secureDatabaseFiles(path string) error {
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(name, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("secure database file %q: %w", name, err)
		}
	}

	return nil
}

// knownTables — таблицы схемы Bellhop, которые вправе опрашивать hasColumn.
// Вызывающие передают только константы из columnMigrations и droppedColumns,
// но bind-параметр в table-valued pragma хрупок (не все версии SQLite его
// разрешают), а интерполяция чужого имени — инъекция. Поэтому имя сверяется
// с белым списком, а неизвестная таблица считается отсутствующей: PRAGMA
// table_info по несуществующей таблице и так возвращает пустой набор.
var knownTables = map[string]struct{}{
	"scripts":              {},
	"runs":                 {},
	"devices":              {},
	"sessions":             {},
	"pair_tokens":          {},
	"webauthn_credentials": {},
	"push_subscriptions":   {},
	"settings":             {},
	"webauthn_challenges":  {},
	"metric_samples":       {},
	"series_samples":       {},
}

// hasColumn сообщает, есть ли колонка у таблицы.
func hasColumn(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	if _, ok := knownTables[table]; !ok {
		return false, nil
	}
	// Имя уже проверено по белому списку, кавычки с удвоением — второй
	// рубеж: идентификатор не может вырваться из литерала.
	query := fmt.Sprintf(`SELECT name FROM pragma_table_info(%s)`, quoteIdent(table)) //nolint:gosec // имя из knownTables, quoteIdent экранирует
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return false, fmt.Errorf("read columns of %s: %w", table, err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, fmt.Errorf("scan column of %s: %w", table, err)
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate columns of %s: %w", table, err)
	}

	return false, nil
}

// quoteIdent оформляет идентификатор двойными кавычками с удвоением
// внутренних кавычек — стандартное экранирование SQLite.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
