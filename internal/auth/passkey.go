package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"bellhop/internal/errs"
	"bellhop/internal/store"
)

// WebAuthn — операции WebAuthn, нужные менеджеру (реализуется библиотекой и
// фейком в тестах).
type WebAuthn interface {
	// BeginRegistration отдаёт опции создания passkey и состояние церемонии.
	BeginRegistration(user User, opts ...webauthn.RegistrationOption) (*protocol.CredentialCreation, *webauthn.SessionData, error)
	// FinishRegistration проверяет ответ аутентификатора и отдаёт креденшел.
	FinishRegistration(user User, session webauthn.SessionData, body []byte) (*webauthn.Credential, error)
	// BeginLogin отдаёт опции ассерта. Пустой список креденшелов пользователя
	// означает discoverable-вход без allow-list.
	BeginLogin(user User, opts ...webauthn.LoginOption) (*protocol.CredentialAssertion, *webauthn.SessionData, error)
	// FinishLogin проверяет ассерт и отдаёт креденшел.
	FinishLogin(user User, session webauthn.SessionData, body []byte) (*webauthn.Credential, error)
}

// PasskeyAvailable сообщает, настроен ли WebAuthn: в LAN-режиме без https
// церемонии недоступны.
func (m *Manager) PasskeyAvailable() bool {
	return m.web != nil
}

// User — пользователь WebAuthn: одно устройство панели.
type User struct {
	ID          []byte
	Name        string
	Credentials []webauthn.Credential
}

// challengeRecord — церемония WebAuthn между begin и finish. Хранится в
// settings, поэтому рестарт сервиса не ломает начатый вход.
type challengeRecord struct {
	ID        string               `json:"id"`
	Challenge webauthn.SessionData `json:"challenge"`
	Expires   time.Time            `json:"expires"`
}

// libWebAuthn — обёртка github.com/go-webauthn/webauthn.
type libWebAuthn struct {
	wan *webauthn.WebAuthn
}

const (
	// challengePrefix — ключ церемонии регистрации: одна на устройство.
	challengePrefix = "webauthn_challenge:"
	// loginChallengePrefix — ключ discoverable-входа: идентификатор в ключе.
	loginChallengePrefix = "webauthn_login:"
	// challengeIDBytes — длина идентификатора церемонии в байтах.
	challengeIDBytes = 16
	// userIDPrefix — префикс user handle устройства в WebAuthn.
	userIDPrefix = "bellhop-device-"
	// deviceIDBase — основание для записи ID устройства в user handle.
	deviceIDBase = 10
)

var (
	// ErrStepUpRequired — окно подтверждения закрыто: опасное действие нужно
	// подтвердить свежим passkey-ассертом.
	ErrStepUpRequired = errors.New("step-up is required")
	// ErrPasskeyUnavailable — WebAuthn не настроен (LAN-режим без https).
	ErrPasskeyUnavailable = errors.New("passkey is unavailable")
	// ErrBadCredential — ответ аутентификатора не прошёл проверку.
	ErrBadCredential = errors.New("bad credential")
	// ErrNoCredential — у устройства нет зарегистрированного passkey.
	ErrNoCredential = errors.New("no passkey is registered")
)

// WebAuthnID реализует интерфейс webauthn.User.
func (u User) WebAuthnID() []byte { return u.ID }

// WebAuthnName реализует интерфейс webauthn.User.
func (u User) WebAuthnName() string { return u.Name }

// WebAuthnDisplayName реализует интерфейс webauthn.User.
func (u User) WebAuthnDisplayName() string { return u.Name }

// WebAuthnCredentials реализует интерфейс webauthn.User.
func (u User) WebAuthnCredentials() []webauthn.Credential { return u.Credentials }

// NewWebAuthn создаёт обёртку библиотеки для домена панели: rpID — хост
// публичного адреса, rpOrigin — его origin без хвостового слэша.
//
//nolint:ireturn // интерфейс возвращается намеренно: тесты подменяют библиотеку фейком.
func NewWebAuthn(rpID, rpOrigin, rpName string) (WebAuthn, error) {
	wan, err := webauthn.New(&webauthn.Config{
		RPDisplayName: rpName,
		RPID:          rpID,
		RPOrigins:     []string{rpOrigin},
	})
	if err != nil {
		return nil, fmt.Errorf("webauthn %q: %w", rpID, err)
	}

	return libWebAuthn{wan: wan}, nil
}

// BeginRegistration реализует WebAuthn. Регистрация требует resident key и
// проверку пользователя: без них passkey не станет discoverable и не заменит
// пароль при входе.
func (l libWebAuthn) BeginRegistration(user User, opts ...webauthn.RegistrationOption) (*protocol.CredentialCreation, *webauthn.SessionData, error) {
	options := make([]webauthn.RegistrationOption, 0, len(opts)+1)
	options = append(options, opts...)
	options = append(options, webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
		ResidentKey:      protocol.ResidentKeyRequirementRequired,
		UserVerification: protocol.VerificationRequired,
	}))
	creation, session, err := l.wan.BeginRegistration(user, options...)
	if err != nil {
		return nil, nil, fmt.Errorf("begin registration: %w", err)
	}

	return creation, session, nil
}

// FinishRegistration реализует WebAuthn.
//
//nolint:gocritic // SessionData передаётся значением: так подписана библиотека и интерфейс WebAuthn.
func (l libWebAuthn) FinishRegistration(user User, session webauthn.SessionData, body []byte) (*webauthn.Credential, error) {
	parsed, err := protocol.ParseCredentialCreationResponseBody(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: parse registration: %w", ErrBadCredential, err)
	}
	credential, err := l.wan.CreateCredential(user, session, parsed)
	if err != nil {
		return nil, fmt.Errorf("%w: create credential: %w", ErrBadCredential, err)
	}

	return credential, nil
}

// BeginLogin реализует WebAuthn. Пользователь без креденшелов означает
// discoverable-вход: сервер ещё не знает, какое устройство придёт.
func (l libWebAuthn) BeginLogin(user User, opts ...webauthn.LoginOption) (*protocol.CredentialAssertion, *webauthn.SessionData, error) {
	if len(user.Credentials) == 0 {
		assertion, session, err := l.wan.BeginDiscoverableLogin(opts...)
		if err != nil {
			return nil, nil, fmt.Errorf("begin discoverable login: %w", err)
		}

		return assertion, session, nil
	}
	assertion, session, err := l.wan.BeginLogin(user, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("begin login: %w", err)
	}

	return assertion, session, nil
}

// FinishLogin реализует WebAuthn. Церемония без UserID — discoverable-вход:
// пользователя уже нашёл менеджер по credential id, а библиотека проверяет
// подпись ассерта по его креденшелам.
//
//nolint:gocritic // SessionData передаётся значением: так подписана библиотека и интерфейс WebAuthn.
func (l libWebAuthn) FinishLogin(user User, session webauthn.SessionData, body []byte) (*webauthn.Credential, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: parse assertion: %w", ErrBadCredential, err)
	}
	if len(session.UserID) == 0 {
		_, credential, loginErr := l.wan.ValidatePasskeyLogin(
			func([]byte, []byte) (webauthn.User, error) { return user, nil }, session, parsed)
		if loginErr != nil {
			return nil, fmt.Errorf("%w: validate passkey login: %w", ErrBadCredential, loginErr)
		}

		return credential, nil
	}
	credential, err := l.wan.ValidateLogin(user, session, parsed)
	if err != nil {
		return nil, fmt.Errorf("%w: validate login: %w", ErrBadCredential, err)
	}

	return credential, nil
}

// BeginPasskeyRegistration начинает регистрацию passkey для устройства.
// Возвращённые опции уходят браузеру как есть, challengeID приходит обратно
// в finish и подтверждает, что церемония начата этим же устройством.
func (m *Manager) BeginPasskeyRegistration(ctx context.Context, sess *Session) (*protocol.CredentialCreation, string, error) {
	if sess == nil {
		return nil, "", fmt.Errorf("%w: session is nil", errs.ErrInvalid)
	}
	if err := m.requireWebAuthn(); err != nil {
		return nil, "", err
	}
	user, err := m.deviceUser(ctx, sess.DeviceID)
	if err != nil {
		return nil, "", err
	}
	options, session, err := m.web.BeginRegistration(user, webauthn.WithExclusions(exclusions(user)))
	if err != nil {
		return nil, "", fmt.Errorf("begin passkey registration: %w", err)
	}
	value, challengeID, err := encodeChallenge(session, m.cfg.StepUpTTL)
	if err != nil {
		return nil, "", err
	}
	if err := m.store.SaveChallenge(ctx, challengePrefix+deviceKey(sess.DeviceID), value, session.Expires); err != nil {
		return nil, "", fmt.Errorf("store registration challenge: %w", err)
	}

	return options, challengeID, nil
}

// FinishPasskeyRegistration проверяет ответ аутентификатора и сохраняет
// креденшел за устройством. Церемония одноразовая: повторный finish той же
// challengeID получает ErrBadCredential.
func (m *Manager) FinishPasskeyRegistration(ctx context.Context, sess *Session, challengeID string, body []byte) error {
	if sess == nil {
		return fmt.Errorf("%w: session is nil", errs.ErrInvalid)
	}
	if err := m.requireWebAuthn(); err != nil {
		return err
	}
	user, err := m.deviceUser(ctx, sess.DeviceID)
	if err != nil {
		return err
	}
	session, err := m.consumeChallenge(ctx, challengePrefix+deviceKey(sess.DeviceID), challengeID)
	if err != nil {
		return err
	}
	credential, err := m.web.FinishRegistration(user, session, body)
	if err != nil {
		return err
	}
	if credential == nil || len(credential.ID) == 0 {
		return fmt.Errorf("%w: registration returned no credential", ErrBadCredential)
	}
	saved := store.Credential{
		DeviceID:       sess.DeviceID,
		CredentialID:   credential.ID,
		PublicKey:      credential.PublicKey,
		SignCount:      credential.Authenticator.SignCount,
		BackupEligible: credential.Flags.BackupEligible,
		BackupState:    credential.Flags.BackupState,
		Transports:     transportStrings(credential.Transport),
	}
	return m.store.SaveCredential(ctx, saved)
}

// BeginPasskeyLogin начинает вход по discoverable-креденшелу: allow-list
// пуст, устройство сервер узнаёт только из ответа аутентификатора.
func (m *Manager) BeginPasskeyLogin(ctx context.Context) (*protocol.CredentialAssertion, string, error) {
	if err := m.requireWebAuthn(); err != nil {
		return nil, "", err
	}
	options, session, err := m.web.BeginLogin(User{},
		webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", fmt.Errorf("begin passkey login: %w", err)
	}
	value, challengeID, err := encodeChallenge(session, m.cfg.StepUpTTL)
	if err != nil {
		return nil, "", err
	}
	if err := m.store.SaveChallenge(ctx, loginChallengePrefix+challengeID, value, session.Expires); err != nil {
		return nil, "", fmt.Errorf("store login challenge: %w", err)
	}

	return options, challengeID, nil
}

// FinishPasskeyLogin проверяет ассерт, находит устройство по креденшелу и
// выдаёт новую сессию. Возвращаются токен сессии и имя устройства.
func (m *Manager) FinishPasskeyLogin(ctx context.Context, challengeID string, body []byte) (string, string, error) {
	if err := m.requireWebAuthn(); err != nil {
		return "", "", err
	}
	if challengeID == "" {
		return "", "", fmt.Errorf("%w: challenge id is empty", ErrBadCredential)
	}
	session, err := m.consumeChallenge(ctx, loginChallengePrefix+challengeID, challengeID)
	if err != nil {
		return "", "", err
	}
	credentialID, err := assertionCredentialID(body)
	if err != nil {
		return "", "", err
	}
	saved, err := m.store.CredentialByID(ctx, credentialID)
	if err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			return "", "", fmt.Errorf("%w: credential is unknown", errs.ErrUnauthorized)
		}

		return "", "", fmt.Errorf("load credential: %w", err)
	}
	user, device, err := m.credentialUser(ctx, saved.DeviceID)
	if err != nil {
		return "", "", err
	}
	if device.Revoked {
		return "", "", fmt.Errorf("%w: device %d is revoked", errs.ErrUnauthorized, device.ID)
	}
	verified, err := m.web.FinishLogin(user, session, body)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", errs.ErrUnauthorized, err)
	}
	if err := m.store.UpdateSignCount(ctx, credentialID, verified.Authenticator.SignCount); err != nil {
		return "", "", err
	}
	token, err := m.startSession(ctx, device.ID)
	if err != nil {
		return "", "", err
	}

	return token, device.Name, nil
}

// requireWebAuthn проверяет, что passkey настроен.
func (m *Manager) requireWebAuthn() error {
	if m.web == nil {
		return fmt.Errorf("%w: public url has no webauthn domain", ErrPasskeyUnavailable)
	}

	return nil
}

// deviceUser собирает пользователя WebAuthn по устройству панели.
func (m *Manager) deviceUser(ctx context.Context, deviceID int64) (User, error) {
	user, _, err := m.credentialUser(ctx, deviceID)

	return user, err
}

// credentialUser возвращает пользователя WebAuthn вместе с устройством.
func (m *Manager) credentialUser(ctx context.Context, deviceID int64) (User, store.Device, error) {
	device, err := m.store.DeviceByID(ctx, deviceID)
	if err != nil {
		return User{}, store.Device{}, fmt.Errorf("load device %d: %w", deviceID, err)
	}
	credentials, err := m.store.CredentialsByDevice(ctx, deviceID)
	if err != nil {
		return User{}, store.Device{}, err
	}

	return User{
		ID:          userHandle(deviceID),
		Name:        device.Name,
		Credentials: webAuthnCredentials(credentials),
	}, device, nil
}

// consumeChallenge читает и сразу удаляет церемонию: повторный finish
// невозможен, а истёкшая или чужая challengeID даёт ErrBadCredential.
func (m *Manager) consumeChallenge(ctx context.Context, key, challengeID string) (webauthn.SessionData, error) {
	value, found, err := m.store.TakeChallenge(ctx, key)
	if err != nil {
		return webauthn.SessionData{}, fmt.Errorf("read challenge: %w", err)
	}
	if !found {
		return webauthn.SessionData{}, fmt.Errorf("%w: challenge is unknown or already used", ErrBadCredential)
	}
	var record challengeRecord
	if err := json.Unmarshal([]byte(value), &record); err != nil {
		return webauthn.SessionData{}, fmt.Errorf("%w: decode challenge: %w", ErrBadCredential, err)
	}
	if record.ID != challengeID {
		return webauthn.SessionData{}, fmt.Errorf("%w: challenge id does not match", ErrBadCredential)
	}
	if !record.Expires.After(time.Now()) {
		return webauthn.SessionData{}, fmt.Errorf("%w: challenge is expired", ErrBadCredential)
	}

	return record.Challenge, nil
}

// encodeChallenge собирает запись церемонии с новым идентификатором и сроком
// ttl. Возвращаются JSON для settings и сам идентификатор.
func encodeChallenge(session *webauthn.SessionData, ttl time.Duration) (string, string, error) {
	challengeID, err := randomChallengeID()
	if err != nil {
		return "", "", err
	}
	session.Expires = time.Now().Add(ttl)
	raw, err := json.Marshal(challengeRecord{ID: challengeID, Challenge: *session, Expires: session.Expires})
	if err != nil {
		return "", "", fmt.Errorf("encode challenge: %w", err)
	}

	return string(raw), challengeID, nil
}

// assertionCredentialID достаёт credential id из ответа аутентификатора: при
// discoverable-входе сервер узнаёт устройство только из самого ответа.
func assertionCredentialID(body []byte) ([]byte, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: parse assertion: %w", ErrBadCredential, err)
	}

	return parsed.RawID, nil
}

// randomChallengeID возвращает случайный идентификатор церемонии в base64url.
func randomChallengeID() (string, error) {
	raw := make([]byte, challengeIDBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("random challenge id: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// userHandle возвращает стабильный user handle устройства.
func userHandle(deviceID int64) []byte {
	return []byte(userIDPrefix + strconv.FormatInt(deviceID, deviceIDBase))
}

// deviceKey возвращает ID устройства как часть ключа настройки.
func deviceKey(deviceID int64) string {
	return strconv.FormatInt(deviceID, deviceIDBase)
}

// exclusions перечисляет уже зарегистрированные креденшелы: браузер не
// предложит создать второй passkey на том же аутентификаторе.
func exclusions(user User) []protocol.CredentialDescriptor {
	list := make([]protocol.CredentialDescriptor, 0, len(user.Credentials))
	for i := range user.Credentials {
		list = append(list, user.Credentials[i].Descriptor())
	}

	return list
}

// webAuthnCredentials переводит сохранённые креденшелы в формат библиотеки.
func webAuthnCredentials(saved []store.Credential) []webauthn.Credential {
	list := make([]webauthn.Credential, 0, len(saved))
	for _, item := range saved {
		list = append(list, webauthn.Credential{
			ID:        item.CredentialID,
			PublicKey: item.PublicKey,
			Transport: authenticatorTransports(item.Transports),
			Flags: webauthn.CredentialFlags{
				BackupEligible: item.BackupEligible,
				BackupState:    item.BackupState,
			},
			Authenticator: webauthn.Authenticator{
				SignCount: item.SignCount,
			},
		})
	}

	return list
}

// authenticatorTransports переводит сохранённые транспорты в тип библиотеки.
func authenticatorTransports(saved []string) []protocol.AuthenticatorTransport {
	list := make([]protocol.AuthenticatorTransport, 0, len(saved))
	for _, item := range saved {
		list = append(list, protocol.AuthenticatorTransport(strings.TrimSpace(item)))
	}

	return list
}

// transportStrings переводит транспорты библиотеки в строки для хранилища.
func transportStrings(transports []protocol.AuthenticatorTransport) []string {
	list := make([]string, 0, len(transports))
	for _, transport := range transports {
		list = append(list, string(transport))
	}

	return list
}
