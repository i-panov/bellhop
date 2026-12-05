package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"bellhop/internal/errs"
)

const (
	// stepUpChallengePrefix — ключ церемонии подтверждения устройства:
	// идентификатор в ключе, устройство берётся из сессии.
	stepUpChallengePrefix = "webauthn_stepup:"
)

// HasStepUp сообщает, открыто ли окно опасных действий для сессии.
func (m *Manager) HasStepUp(sess *Session) bool {
	return sess != nil && sess.StepUpUntil.After(time.Now())
}

// RequireStepUp проверяет свежее подтверждение passkey. Закрытое окно даёт
// errs.ErrForbidden вместе с ErrStepUpRequired: HTTP-слой отвечает на него
// 403 step_up_required, а не общим запретом.
func (m *Manager) RequireStepUp(sess *Session) error {
	if m.HasStepUp(sess) {
		return nil
	}

	return fmt.Errorf("%w: %w: dangerous action needs a fresh passkey assertion",
		errs.ErrForbidden, ErrStepUpRequired)
}

// GrantStepUp открывает окно опасных действий на StepUpTTL после успешной
// проверки passkey. Неизвестная сессия даёт errs.ErrUnauthorized.
func (m *Manager) GrantStepUp(ctx context.Context, sessionToken string) error {
	if sessionToken == "" {
		return fmt.Errorf("%w: session token is empty", errs.ErrInvalid)
	}
	until := time.Now().Add(m.cfg.StepUpTTL)
	if err := m.store.SetStepUp(ctx, hashToken(sessionToken), until); err != nil {
		return fmt.Errorf("grant step-up: %w", err)
	}

	return nil
}

// BeginStepUp начинает подтверждение текущего устройства. Ассерт проверяется
// по креденшелам этого устройства, поэтому allow-list не пуст: чужой passkey
// подтвердить действие не сможет.
func (m *Manager) BeginStepUp(ctx context.Context, sess *Session) (*protocol.CredentialAssertion, string, error) {
	if sess == nil {
		return nil, "", fmt.Errorf("%w: session is nil", errs.ErrInvalid)
	}
	if err := m.requireWebAuthn(); err != nil {
		return nil, "", err
	}
	user, err := m.requireUser(ctx, sess.DeviceID)
	if err != nil {
		return nil, "", err
	}
	options, session, err := m.web.BeginLogin(user,
		webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", fmt.Errorf("begin step-up: %w", err)
	}
	value, challengeID, err := encodeChallenge(session, m.cfg.StepUpTTL)
	if err != nil {
		return nil, "", err
	}
	if err := m.store.SaveChallenge(ctx, stepUpChallengePrefix+challengeID, value, session.Expires); err != nil {
		return nil, "", fmt.Errorf("store step-up challenge: %w", err)
	}

	return options, challengeID, nil
}

// FinishStepUp проверяет ассерт устройства. Окно открывает вызывающий слой
// через GrantStepUp: для этого ему нужен токен сессии, которого у менеджера нет.
func (m *Manager) FinishStepUp(ctx context.Context, sess *Session, challengeID string, body []byte) error {
	if sess == nil {
		return fmt.Errorf("%w: session is nil", errs.ErrInvalid)
	}
	if err := m.requireWebAuthn(); err != nil {
		return err
	}
	if challengeID == "" {
		return fmt.Errorf("%w: challenge id is empty", ErrBadCredential)
	}
	user, err := m.requireUser(ctx, sess.DeviceID)
	if err != nil {
		return err
	}
	session, err := m.consumeChallenge(ctx, stepUpChallengePrefix+challengeID, challengeID)
	if err != nil {
		return err
	}
	verified, err := m.web.FinishLogin(user, session, body)
	if err != nil {
		return err
	}
	return m.store.UpdateSignCount(ctx, verified.ID, verified.Authenticator.SignCount)
}

// requireUser собирает пользователя устройства и требует хотя бы один
// passkey: подтверждать действие нечем, пока passkey не зарегистрирован.
func (m *Manager) requireUser(ctx context.Context, deviceID int64) (User, error) {
	user, err := m.deviceUser(ctx, deviceID)
	if err != nil {
		return User{}, err
	}
	if len(user.Credentials) == 0 {
		return User{}, fmt.Errorf("%w: device %d", ErrNoCredential, deviceID)
	}

	return user, nil
}
