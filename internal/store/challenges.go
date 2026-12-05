package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"bellhop/internal/errs"
)

// SaveChallenge сохраняет состояние WebAuthn-церемонии с абсолютным сроком.
// Церемонии живут отдельно от настроек: публичный login/begin создаёт их
// пачками, а чистка идёт по индексу expires_at, без скана всей таблицы.
func (st *Store) SaveChallenge(ctx context.Context, key, value string, expires time.Time) error {
	if key == "" || value == "" {
		return fmt.Errorf("challenge: %w", errs.ErrInvalid)
	}
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO webauthn_challenges (key, value, expires_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, expires_at = excluded.expires_at`,
		key, value, expires.UTC().Unix()); err != nil {
		return fmt.Errorf("save challenge: %w", err)
	}

	return nil
}

// TakeChallenge атомарно читает и удаляет состояние церемонии: повторный
// finish невозможен, истёкшая запись не возвращается. Возвращённое значение
// принадлежит вызывающему.
func (st *Store) TakeChallenge(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := st.db.QueryRowContext(ctx,
		`DELETE FROM webauthn_challenges WHERE key = ? AND expires_at > ?
		 RETURNING value`, key, time.Now().UTC().Unix()).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		// Ключа нет или срок истёк: просроченную строку убираем отдельно,
		// иначе она провисит до суточной чистки.
		if _, delErr := st.db.ExecContext(ctx,
			`DELETE FROM webauthn_challenges WHERE key = ?`, key); delErr != nil {
			return "", false, fmt.Errorf("delete expired challenge: %w", delErr)
		}

		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("take challenge: %w", err)
	}

	return value, true, nil
}

// PruneExpiredChallenges удаляет истёкшие церемонии и возвращает их число.
func (st *Store) PruneExpiredChallenges(ctx context.Context, now time.Time) (int64, error) {
	res, err := st.db.ExecContext(ctx,
		`DELETE FROM webauthn_challenges WHERE expires_at <= ?`, now.UTC().Unix())
	if err != nil {
		return 0, fmt.Errorf("prune challenges: %w", err)
	}
	removed, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune challenges affected: %w", err)
	}

	return removed, nil
}
