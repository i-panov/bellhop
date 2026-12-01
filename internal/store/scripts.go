package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
)

const (
	// scriptColumns — список колонок scripts для всех SELECT.
	scriptColumns = `id, name, description, kind, path, inline, args, workdir, env_file,
		timeout_sec, require_confirm, dangerous, notify, grp, enabled, created_at`
	// scriptSelect — начало выборки скрипта.
	scriptSelect = "SELECT " + scriptColumns + " FROM scripts "
)

// CreateScript сохраняет новый скрипт и возвращает запись с ID и CreatedAt.
// Входная запись не изменяется, а возвращённая владеет собственной копией Args.
// Вызывающий обязан явно задать Enabled: DEFAULT 1 в схеме срабатывает только
// при вставке без этой колонки, а здесь она записывается всегда.
func (st *Store) CreateScript(ctx context.Context, input *scripts.Script) (scripts.Script, error) {
	args := input.Args
	if args == nil {
		args = []string{}
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return scripts.Script{}, fmt.Errorf("marshal script args: %w", err)
	}

	createdAt := time.Now().UTC()
	res, err := st.db.ExecContext(ctx,
		`INSERT INTO scripts (name, description, kind, path, inline, args, workdir, env_file,
		 timeout_sec, require_confirm, dangerous, notify, grp, enabled, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		input.Name, input.Description, input.Kind, input.Path, input.Inline, string(rawArgs),
		input.Workdir, input.EnvFile, input.TimeoutSec, input.RequireConfirm, input.Dangerous,
		input.Notify, input.Group, input.Enabled, createdAt)
	if err != nil {
		return scripts.Script{}, fmt.Errorf("insert script: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return scripts.Script{}, fmt.Errorf("script id: %w", err)
	}

	created := *input
	created.ID = id
	created.Args = slices.Clone(args)
	created.CreatedAt = createdAt
	return created, nil
}

// UpdateScript сохраняет изменённую запись скрипта. CreatedAt не меняется:
// его ведёт база. Отсутствующий ID даёт errs.ErrNotFound.
func (st *Store) UpdateScript(ctx context.Context, input *scripts.Script) error {
	args := input.Args
	if args == nil {
		args = []string{}
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("marshal script args: %w", err)
	}

	res, err := st.db.ExecContext(ctx,
		`UPDATE scripts SET name = ?, description = ?, kind = ?, path = ?, inline = ?, args = ?,
		 workdir = ?, env_file = ?, timeout_sec = ?, require_confirm = ?, dangerous = ?,
		 notify = ?, grp = ?, enabled = ? WHERE id = ?`,
		input.Name, input.Description, input.Kind, input.Path, input.Inline, string(rawArgs),
		input.Workdir, input.EnvFile, input.TimeoutSec, input.RequireConfirm, input.Dangerous,
		input.Notify, input.Group, input.Enabled, input.ID)
	if err != nil {
		return fmt.Errorf("update script: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("script %d: %w", input.ID, errs.ErrNotFound)
	}

	return nil
}

// ListScripts возвращает все скрипты реестра.
func (st *Store) ListScripts(ctx context.Context) ([]scripts.Script, error) {
	rows, err := st.db.QueryContext(ctx, scriptSelect+`ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("select scripts: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	list := make([]scripts.Script, 0)
	for rows.Next() {
		item, err := scanScript(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scripts: %w", err)
	}
	return list, nil
}

// DeleteScript удаляет скрипт по ID.
func (st *Store) DeleteScript(ctx context.Context, id int64) error {
	res, err := st.db.ExecContext(ctx, `DELETE FROM scripts WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete script: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("script %d: %w", id, errs.ErrNotFound)
	}
	return nil
}

// GetScript возвращает скрипт по ID.
func (st *Store) GetScript(ctx context.Context, id int64) (scripts.Script, error) {
	row := st.db.QueryRowContext(ctx, scriptSelect+`WHERE id = ?`, id)

	item, err := scanScript(row)
	if errors.Is(err, sql.ErrNoRows) {
		return scripts.Script{}, fmt.Errorf("script %d: %w", id, errs.ErrNotFound)
	}
	if err != nil {
		return scripts.Script{}, err
	}
	return item, nil
}

// scanScript разбирает одну строку выборки скрипта.
func scanScript(row rowScanner) (scripts.Script, error) {
	var (
		item    scripts.Script
		rawArgs string
	)
	err := row.Scan(&item.ID, &item.Name, &item.Description, &item.Kind, &item.Path,
		&item.Inline, &rawArgs, &item.Workdir, &item.EnvFile, &item.TimeoutSec,
		&item.RequireConfirm, &item.Dangerous, &item.Notify, &item.Group,
		&item.Enabled, &item.CreatedAt)
	if err != nil {
		return scripts.Script{}, fmt.Errorf("scan script: %w", err)
	}

	if err := json.Unmarshal([]byte(rawArgs), &item.Args); err != nil {
		return scripts.Script{}, fmt.Errorf("unmarshal script args: %w", err)
	}
	return item, nil
}
