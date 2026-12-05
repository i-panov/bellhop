package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"bellhop/internal/errs"
)

// Device — устройство, подключённое к панели.
type Device struct {
	ID        int64
	Name      string
	CreatedAt time.Time
	LastSeen  time.Time
	Revoked   bool
}

// SessionRow — строка сессии вместе с устройством, которому она выдана.
type SessionRow struct {
	DeviceID    int64
	DeviceName  string
	ExpiresAt   time.Time
	StepUpUntil sql.NullTime
	Revoked     bool
}

const (
	// deviceColumns — список колонок devices для всех SELECT.
	deviceColumns = `id, name, created_at, last_seen, revoked`
	// deviceSelect — начало выборки устройств.
	deviceSelect = "SELECT " + deviceColumns + " FROM devices "
	// activeDevicesQuery — только неотозванные устройства, свежие сверху.
	activeDevicesQuery = deviceSelect + `WHERE revoked = 0 ORDER BY last_seen DESC, id DESC`
	// sessionSelect — сессия с присоединённым устройством по хешу токена.
	sessionSelect = `SELECT s.device_id, d.name, s.expires_at, s.stepup_until, d.revoked
		FROM sessions s JOIN devices d ON d.id = s.device_id
		WHERE s.token_hash = ?`
	// lastSeenWriteInterval — как часто last_seen пишется в базу: запись на
	// каждый запрос раздувала бы WAL и конкурировала с сэмплером метрик.
	lastSeenWriteInterval = 5 * time.Minute
)

// CreatePairToken сохраняет хеш одноразового токена пейринга.
func (st *Store) CreatePairToken(ctx context.Context, tokenHash string, expires time.Time) error {
	if tokenHash == "" {
		return fmt.Errorf("pair token: %w", errs.ErrInvalid)
	}
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO pair_tokens (token_hash, expires_at) VALUES (?, ?)`,
		tokenHash, expires.UTC())
	if err != nil {
		return fmt.Errorf("insert pair token: %w", err)
	}

	return nil
}

// ConsumePairToken атомарно помечает токен использованным. Он возвращает
// false, если токен неизвестен, уже использован или истёк: условие WHERE
// проверяет всё это одной операцией, поэтому гонка двух обменов невозможна.
func (st *Store) ConsumePairToken(ctx context.Context, tokenHash string, now time.Time) (bool, error) {
	res, err := st.db.ExecContext(ctx,
		`UPDATE pair_tokens SET used = 1 WHERE token_hash = ? AND used = 0 AND expires_at > ?`,
		tokenHash, now.UTC())
	if err != nil {
		return false, fmt.Errorf("consume pair token: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("consume pair token rows affected: %w", err)
	}

	return affected == 1, nil
}

// CreateDevice регистрирует устройство и возвращает его ID. Адрес устройства
// в схеме не хранится: он виден в логах запросов.
func (st *Store) CreateDevice(ctx context.Context, name string) (int64, error) {
	if name == "" {
		return 0, fmt.Errorf("device name: %w", errs.ErrInvalid)
	}
	now := time.Now().UTC()
	res, err := st.db.ExecContext(ctx,
		`INSERT INTO devices (name, created_at, last_seen) VALUES (?, ?, ?)`,
		name, now, now)
	if err != nil {
		return 0, fmt.Errorf("insert device: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("device id: %w", err)
	}

	return id, nil
}

// CreateSession сохраняет хеш токена сессии для устройства.
func (st *Store) CreateSession(ctx context.Context, tokenHash string, deviceID int64, expires time.Time) error {
	if tokenHash == "" {
		return fmt.Errorf("session token: %w", errs.ErrInvalid)
	}
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, device_id, expires_at) VALUES (?, ?, ?)`,
		tokenHash, deviceID, expires.UTC())
	if err != nil {
		return fmt.Errorf("insert session of device %d: %w", deviceID, err)
	}

	return nil
}

// SessionByHash возвращает сессию по хешу токена. Неизвестный хеш даёт
// errs.ErrUnauthorized: для вызывающего это тот же отказ, что и истёкшая сессия.
func (st *Store) SessionByHash(ctx context.Context, tokenHash string) (SessionRow, error) {
	var item SessionRow
	err := st.db.QueryRowContext(ctx, sessionSelect, tokenHash).Scan(
		&item.DeviceID, &item.DeviceName, &item.ExpiresAt, &item.StepUpUntil, &item.Revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionRow{}, fmt.Errorf("session: %w", errs.ErrUnauthorized)
	}
	if err != nil {
		return SessionRow{}, fmt.Errorf("scan session: %w", err)
	}

	return item, nil
}

// TouchSession обновляет last_seen устройства, которому принадлежит сессия.
// Запись троттлится: HTTP-слой зовёт её на каждый аутентифицированный запрос.
func (st *Store) TouchSession(ctx context.Context, tokenHash string) error {
	now := time.Now().UTC()
	_, err := st.db.ExecContext(ctx,
		`UPDATE devices SET last_seen = ?
		 WHERE id = (SELECT device_id FROM sessions WHERE token_hash = ?)
		   AND last_seen < ?`,
		now, tokenHash, now.Add(-lastSeenWriteInterval))
	if err != nil {
		return fmt.Errorf("touch session: %w", err)
	}

	return nil
}

// PruneExpiredAuth удаляет истёкшие сессии и токены пейринга: без чистки
// таблицы растут от каждого входа и каждой команды pair.
func (st *Store) PruneExpiredAuth(ctx context.Context, now time.Time) (int64, int64, error) {
	sessionsRes, err := st.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE expires_at < ?`, now.UTC())
	if err != nil {
		return 0, 0, fmt.Errorf("prune sessions: %w", err)
	}
	tokensRes, err := st.db.ExecContext(ctx,
		`DELETE FROM pair_tokens WHERE expires_at < ? OR used = 1`, now.UTC())
	if err != nil {
		return 0, 0, fmt.Errorf("prune pair tokens: %w", err)
	}
	sessions, err := sessionsRes.RowsAffected()
	if err != nil {
		return 0, 0, fmt.Errorf("prune sessions affected: %w", err)
	}
	tokens, err := tokensRes.RowsAffected()
	if err != nil {
		return 0, 0, fmt.Errorf("prune pair tokens affected: %w", err)
	}

	return sessions, tokens, nil
}

// SetStepUp продлевает окно подтверждения сессии до until. Отсутствующая
// сессия даёт errs.ErrUnauthorized.
func (st *Store) SetStepUp(ctx context.Context, tokenHash string, until time.Time) error {
	res, err := st.db.ExecContext(ctx,
		`UPDATE sessions SET stepup_until = ? WHERE token_hash = ?`,
		until.UTC(), tokenHash)
	if err != nil {
		return fmt.Errorf("set step-up: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set step-up rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("session: %w", errs.ErrUnauthorized)
	}

	return nil
}

// DeleteSession удаляет сессию по хешу токена. Повторный выход не считается
// ошибкой: сессии уже нет, и цель вызывающего достигнута.
func (st *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	if _, err := st.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE token_hash = ?`, tokenHash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}

	return nil
}

// DeviceByID возвращает устройство по ID, включая отозванные: отзыв
// проверяет вызывающий слой. Неизвестный ID даёт errs.ErrNotFound.
func (st *Store) DeviceByID(ctx context.Context, id int64) (Device, error) {
	var device Device
	err := st.db.QueryRowContext(ctx, deviceSelect+`WHERE id = ?`, id).Scan(
		&device.ID, &device.Name, &device.CreatedAt, &device.LastSeen, &device.Revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, fmt.Errorf("device %d: %w", id, errs.ErrNotFound)
	}
	if err != nil {
		return Device{}, fmt.Errorf("scan device %d: %w", id, err)
	}

	return device, nil
}

// ListDevices возвращает неотозванные устройства, свежие сверху.
func (st *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := st.db.QueryContext(ctx, activeDevicesQuery)
	if err != nil {
		return nil, fmt.Errorf("select devices: %w", err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	list := make([]Device, 0)
	for rows.Next() {
		var device Device
		if err := rows.Scan(&device.ID, &device.Name, &device.CreatedAt,
			&device.LastSeen, &device.Revoked); err != nil {
			return nil, fmt.Errorf("scan device: %w", err)
		}
		list = append(list, device)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate devices: %w", err)
	}

	return list, nil
}

// RenameDevice переименовывает активное устройство. Имя обрезается по краям:
// пробелы вокруг не входят в сохранённое значение. Неизвестный или уже
// отозванный ID даёт errs.ErrNotFound.
func (st *Store) RenameDevice(ctx context.Context, id int64, name string) error {
	name = strings.TrimSpace(name)
	if id <= 0 || name == "" {
		return fmt.Errorf("rename device %d: %w", id, errs.ErrInvalid)
	}
	res, err := st.db.ExecContext(ctx,
		`UPDATE devices SET name = ? WHERE id = ? AND revoked = 0`, name, id)
	if err != nil {
		return fmt.Errorf("rename device %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rename device rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("device %d: %w", id, errs.ErrNotFound)
	}

	return nil
}

// RevokeOthers отзывает все активные устройства, кроме keepID, и удаляет их
// сессии, passkey-креденшелы и push-подписки в одной транзакции. Возвращает
// число только что отозванных устройств; повторный вызов даёт 0.
func (st *Store) RevokeOthers(ctx context.Context, keepID int64) (int64, error) {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin revoke others tx: %w", err)
	}
	// Откат уже зафиксированной транзакции возвращает sql.ErrTxDone и на
	// данные не влияет.
	defer func() {
		//nolint:errcheck,gosec // откат завершённой транзакции возвращает sql.ErrTxDone и не влияет на данные
		tx.Rollback()
	}()

	res, err := tx.ExecContext(ctx,
		`UPDATE devices SET revoked = 1 WHERE revoked = 0 AND id <> ?`, keepID)
	if err != nil {
		return 0, fmt.Errorf("revoke other devices: %w", err)
	}
	revoked, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("revoke other devices rows affected: %w", err)
	}
	if err := deleteOtherDeviceChildren(ctx, tx, keepID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit revoke other devices: %w", err)
	}

	return revoked, nil
}

// RevokeDevice отзывает устройство и удаляет всё выданное ему: сессии,
// passkey-креденшелы и push-подписки. Повторный отзыв и неизвестный ID дают
// errs.ErrNotFound.
func (st *Store) RevokeDevice(ctx context.Context, id int64) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin revoke tx: %w", err)
	}
	// Откат уже зафиксированной транзакции возвращает sql.ErrTxDone и на
	// данные не влияет.
	defer func() {
		//nolint:errcheck,gosec // откат завершённой транзакции возвращает sql.ErrTxDone и не влияет на данные
		tx.Rollback()
	}()

	res, err := tx.ExecContext(ctx, `UPDATE devices SET revoked = 1 WHERE id = ? AND revoked = 0`, id)
	if err != nil {
		return fmt.Errorf("revoke device %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke device rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("device %d: %w", id, errs.ErrNotFound)
	}
	if err := deleteDeviceChildren(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revoke device %d: %w", id, err)
	}

	return nil
}

// deleteDeviceChildren удаляет строки, привязанные к устройству, внутри tx.
// Каскад схемы сработал бы только при удалении строки devices, а отзыв её
// сохраняет для истории.
func deleteDeviceChildren(ctx context.Context, tx *sql.Tx, id int64) error {
	statements := [...]string{
		`DELETE FROM sessions WHERE device_id = ?`,
		`DELETE FROM webauthn_credentials WHERE device_id = ?`,
		`DELETE FROM push_subscriptions WHERE device_id = ?`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement, id); err != nil {
			return fmt.Errorf("delete children of device %d: %w", id, err)
		}
	}

	return nil
}

// deleteOtherDeviceChildren удаляет строки всех устройств, кроме keepID,
// внутри tx. Отозванные устройства остаются в devices для истории, поэтому
// каскад схемы сам по себе их дочерние строки не убирает.
func deleteOtherDeviceChildren(ctx context.Context, tx *sql.Tx, keepID int64) error {
	statements := [...]string{
		`DELETE FROM sessions WHERE device_id <> ?`,
		`DELETE FROM webauthn_credentials WHERE device_id <> ?`,
		`DELETE FROM push_subscriptions WHERE device_id <> ?`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement, keepID); err != nil {
			return fmt.Errorf("delete children of other devices: %w", err)
		}
	}

	return nil
}
