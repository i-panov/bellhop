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

// Credential — passkey-креденшел, привязанный к устройству.
type Credential struct {
	ID             int64
	DeviceID       int64
	CredentialID   []byte
	PublicKey      []byte
	SignCount      uint32
	BackupEligible bool
	BackupState    bool
	Transports     []string
	CreatedAt      time.Time
}

const (
	// credentialColumns — список колонок webauthn_credentials для всех SELECT.
	//
	//nolint:gosec // это имена колонок, а не захардкоженный секрет.
	credentialColumns = `id, device_id, credential_id, public_key, sign_count,
		backup_eligible, backup_state, transports, created_at`
	// credentialSelect — начало выборки креденшелов.
	credentialSelect = "SELECT " + credentialColumns + " FROM webauthn_credentials "
	// credentialUniqueViolation — фрагмент ошибки SQLite о повторном credential_id.
	credentialUniqueViolation = "UNIQUE constraint failed"
	// transportSeparator разделяет список транспортов в колонке TEXT.
	transportSeparator = ","
)

// SaveCredential сохраняет новый passkey-креденшел устройства. Повторный
// credential_id даёт errs.ErrConflict: браузер пытается зарегистрировать
// аутентификатор, который уже привязан к панели.
//
//nolint:gocritic // Credential передаётся значением по контракту хранилища.
func (st *Store) SaveCredential(ctx context.Context, cred Credential) error {
	if len(cred.CredentialID) == 0 {
		return fmt.Errorf("credential id: %w", errs.ErrInvalid)
	}
	if cred.DeviceID <= 0 {
		return fmt.Errorf("credential device id %d: %w", cred.DeviceID, errs.ErrInvalid)
	}
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO webauthn_credentials
			(device_id, credential_id, public_key, sign_count, backup_eligible,
			 backup_state, transports, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		cred.DeviceID, cred.CredentialID, cred.PublicKey, cred.SignCount,
		cred.BackupEligible, cred.BackupState,
		strings.Join(cred.Transports, transportSeparator), time.Now().UTC())
	if err != nil {
		// Драйвер не отдаёт типизированный код нарушения UNIQUE, поэтому
		// повтор распознаётся по тексту ошибки SQLite.
		if strings.Contains(err.Error(), credentialUniqueViolation) {
			return fmt.Errorf("credential of device %d: %w", cred.DeviceID, errs.ErrConflict)
		}
		return fmt.Errorf("insert credential of device %d: %w", cred.DeviceID, err)
	}

	return nil
}

// CredentialsByDevice возвращает креденшелы устройства, старые первыми.
func (st *Store) CredentialsByDevice(ctx context.Context, deviceID int64) ([]Credential, error) {
	rows, err := st.db.QueryContext(ctx,
		credentialSelect+`WHERE device_id = ? ORDER BY id`, deviceID)
	if err != nil {
		return nil, fmt.Errorf("select credentials of device %d: %w", deviceID, err)
	}
	defer rows.Close() //nolint:errcheck // close of a read-only cursor reports no actionable error

	list := make([]Credential, 0)
	for rows.Next() {
		item, scanErr := scanCredential(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan credential of device %d: %w", deviceID, scanErr)
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate credentials of device %d: %w", deviceID, err)
	}

	return list, nil
}

// HasCredentials сообщает, есть ли у устройства хотя бы один passkey.
func (st *Store) HasCredentials(ctx context.Context, deviceID int64) (bool, error) {
	var count int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM webauthn_credentials WHERE device_id = ?`,
		deviceID).Scan(&count); err != nil {
		return false, fmt.Errorf("count credentials of device %d: %w", deviceID, err)
	}

	return count > 0, nil
}

// CredentialByID возвращает креденшел по его WebAuthn-ID; неизвестный ID
// даёт errs.ErrNotFound.
func (st *Store) CredentialByID(ctx context.Context, credentialID []byte) (Credential, error) {
	item, err := scanCredential(st.db.QueryRowContext(ctx,
		credentialSelect+`WHERE credential_id = ?`, credentialID))
	if errors.Is(err, sql.ErrNoRows) {
		return Credential{}, fmt.Errorf("credential: %w", errs.ErrNotFound)
	}
	if err != nil {
		return Credential{}, fmt.Errorf("scan credential: %w", err)
	}

	return item, nil
}

// UpdateSignCount записывает новый счётчик подписей креденшела. Он растёт с
// каждым ассертом, поэтому откат счётчика назад заметен при следующей проверке.
func (st *Store) UpdateSignCount(ctx context.Context, credentialID []byte, signCount uint32) error {
	res, err := st.db.ExecContext(ctx,
		`UPDATE webauthn_credentials SET sign_count = ? WHERE credential_id = ?`,
		signCount, credentialID)
	if err != nil {
		return fmt.Errorf("update sign count: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update sign count rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("credential: %w", errs.ErrNotFound)
	}

	return nil
}

// scanCredential читает одну строку webauthn_credentials.
func scanCredential(row rowScanner) (Credential, error) {
	var (
		item       Credential
		transports string
	)
	if err := row.Scan(&item.ID, &item.DeviceID, &item.CredentialID, &item.PublicKey,
		&item.SignCount, &item.BackupEligible, &item.BackupState, &transports,
		&item.CreatedAt); err != nil {
		return Credential{}, err
	}
	item.Transports = splitTransports(transports)

	return item, nil
}

// splitTransports разбирает транспорты из колонки TEXT: пустая строка даёт nil.
func splitTransports(raw string) []string {
	if raw == "" {
		return nil
	}

	return strings.Split(raw, transportSeparator)
}
