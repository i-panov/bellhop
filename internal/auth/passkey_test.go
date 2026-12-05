package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"bellhop/internal/config"
	"bellhop/internal/errs"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

const (
	// testRPID — домен панели в тестах.
	testRPID = "bellhop.test"
	// testCredentialID — ID креденшела, который выдаёт фейк.
	testCredentialID = "credential-1"
)

// fakeWebAuthn — WebAuthn без браузера: begin отдаёт минимальные опции, finish
// возвращает заданный креденшел. Криптографию проверяет библиотека, поэтому
// тесты сосредоточены на логике менеджера.
type fakeWebAuthn struct {
	credential webauthn.Credential
	beginErr   error
	finishErr  error
	begins     int
}

// BeginRegistration реализует WebAuthn.
func (f *fakeWebAuthn) BeginRegistration(user User, _ ...webauthn.RegistrationOption) (*protocol.CredentialCreation, *webauthn.SessionData, error) {
	f.begins++
	if f.beginErr != nil {
		return nil, nil, f.beginErr
	}
	challenge := protocol.URLEncodedBase64("registration-challenge-0001")

	return &protocol.CredentialCreation{Response: protocol.PublicKeyCredentialCreationOptions{
		RelyingParty: protocol.RelyingPartyEntity{ID: testRPID, Name: "Bellhop"},
		User:         protocol.UserEntity{ID: user.ID, Name: user.Name, DisplayName: user.Name},
		Challenge:    challenge,
	}}, &webauthn.SessionData{Challenge: challenge.String(), UserID: user.ID, RelyingPartyID: testRPID}, nil
}

// FinishRegistration реализует WebAuthn.
func (f *fakeWebAuthn) FinishRegistration(User, webauthn.SessionData, []byte) (*webauthn.Credential, error) {
	if f.finishErr != nil {
		return nil, f.finishErr
	}

	return &f.credential, nil
}

// BeginLogin реализует WebAuthn: пустой список креденшелов означает
// discoverable-вход, поэтому сессия остаётся без UserID.
func (f *fakeWebAuthn) BeginLogin(user User, _ ...webauthn.LoginOption) (*protocol.CredentialAssertion, *webauthn.SessionData, error) {
	f.begins++
	if f.beginErr != nil {
		return nil, nil, f.beginErr
	}
	challenge := protocol.URLEncodedBase64("login-challenge-0001")

	return &protocol.CredentialAssertion{Response: protocol.PublicKeyCredentialRequestOptions{
			Challenge:      challenge,
			RelyingPartyID: testRPID,
		}}, &webauthn.SessionData{
			Challenge:      challenge.String(),
			UserID:         user.ID,
			RelyingPartyID: testRPID,
		}, nil
}

// FinishLogin реализует WebAuthn.
func (f *fakeWebAuthn) FinishLogin(User, webauthn.SessionData, []byte) (*webauthn.Credential, error) {
	if f.finishErr != nil {
		return nil, f.finishErr
	}

	return &f.credential, nil
}

// newFakeWebAuthn возвращает фейк с одним креденшелом и ненулевым счётчиком.
func newFakeWebAuthn() *fakeWebAuthn {
	return &fakeWebAuthn{credential: webauthn.Credential{
		ID:        []byte(testCredentialID),
		PublicKey: []byte("public-key"),
		Transport: []protocol.AuthenticatorTransport{protocol.USB, protocol.Internal},
		Flags: webauthn.CredentialFlags{
			BackupEligible: true,
			BackupState:    true,
		},
		Authenticator: webauthn.Authenticator{
			SignCount: 7,
		},
	}}
}

// newFakeManager открывает временную базу и создаёт менеджер с фейком WebAuthn.
func newFakeManager(t *testing.T) (*Manager, *store.Store, *fakeWebAuthn) {
	t.Helper()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "passkey.db"))
	web := newFakeWebAuthn()
	cfg := config.Config{PairTTL: 10 * time.Minute, SessionTTL: testSessionTTL, StepUpTTL: testStepUpTTL}

	return NewManager(st, cfg, web), st, web
}

// finishRegistration доводит регистрацию до сохранения креденшела.
func finishRegistration(t *testing.T, mgr *Manager, sess *Session) {
	t.Helper()

	_, challengeID, err := mgr.BeginPasskeyRegistration(t.Context(), sess)
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration() error = %v", err)
	}
	if err := mgr.FinishPasskeyRegistration(t.Context(), sess, challengeID, []byte(`{"id":"credential-1"}`)); err != nil {
		t.Fatalf("FinishPasskeyRegistration() error = %v", err)
	}
}

// assertionBody собирает ответ аутентификатора: фейк не проверяет подпись, но
// менеджер разбирает тело, чтобы найти credential id.
func assertionBody(t *testing.T, credentialID []byte) []byte {
	t.Helper()

	encode := base64.RawURLEncoding.EncodeToString
	clientData := []byte(`{"type":"webauthn.get","challenge":"login-challenge-0001","origin":"https://bellhop.test"}`)
	body, err := json.Marshal(map[string]any{
		"id":    encode(credentialID),
		"rawId": encode(credentialID),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    encode(clientData),
			"authenticatorData": encode(make([]byte, 37)),
			"signature":         encode([]byte("signature")),
			"userHandle":        encode([]byte("bellhop-device-1")),
		},
	})
	if err != nil {
		t.Fatalf("marshal assertion: %v", err)
	}

	return body
}

func TestPasskeyRegistrationStoresCredential(t *testing.T) {
	t.Parallel()

	mgr, st, _ := newFakeManager(t)
	_, sess := pairDevice(t, mgr, "iPhone")

	before, err := st.CredentialsByDevice(t.Context(), sess.DeviceID)
	if err != nil {
		t.Fatalf("CredentialsByDevice() error = %v", err)
	}
	if len(before) != 0 {
		t.Fatalf("credentials before registration = %+v, want empty", before)
	}

	finishRegistration(t, mgr, sess)

	after, err := st.CredentialsByDevice(t.Context(), sess.DeviceID)
	if err != nil {
		t.Fatalf("CredentialsByDevice() error = %v", err)
	}
	if len(after) != 1 {
		t.Fatalf("credentials after registration = %+v, want one", after)
	}
	credential := after[0]
	if string(credential.CredentialID) != testCredentialID {
		t.Errorf("CredentialID = %q, want %q", credential.CredentialID, testCredentialID)
	}
	if string(credential.PublicKey) != "public-key" {
		t.Errorf("PublicKey = %q, want the fake key", credential.PublicKey)
	}
	if credential.SignCount != 7 {
		t.Errorf("SignCount = %d, want 7", credential.SignCount)
	}
	if len(credential.Transports) != 2 || credential.Transports[0] != string(protocol.USB) {
		t.Errorf("Transports = %v, want usb and internal", credential.Transports)
	}
	if !credential.BackupEligible || !credential.BackupState {
		t.Errorf("Backup flags = (%v, %v), want (true, true)",
			credential.BackupEligible, credential.BackupState)
	}
}

func TestPasskeyRegistrationIsSingleUse(t *testing.T) {
	t.Parallel()

	mgr, _, _ := newFakeManager(t)
	_, sess := pairDevice(t, mgr, "iPhone")
	ctx := t.Context()

	_, first, err := mgr.BeginPasskeyRegistration(ctx, sess)
	if err != nil {
		t.Fatalf("first BeginPasskeyRegistration() error = %v", err)
	}
	if _, second, err := mgr.BeginPasskeyRegistration(ctx, sess); err != nil {
		t.Fatalf("second BeginPasskeyRegistration() error = %v", err)
	} else if second == first {
		t.Fatal("second challenge id equals the first, want a new one")
	}
	err = mgr.FinishPasskeyRegistration(ctx, sess, first, []byte(`{"id":"credential-1"}`))
	if !errors.Is(err, ErrBadCredential) {
		t.Fatalf("FinishPasskeyRegistration(stale) error = %v, want ErrBadCredential", err)
	}
}

func TestPasskeyRegistrationRejectsExpiredChallenge(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "expired.db"))
	web := newFakeWebAuthn()
	// Церемонии живут StepUpTTL: миллисекунда гарантирует истечение без сна
	// на минуты. Проверяются и срок в базе, и Expires в JSON.
	mgr := NewManager(st, config.Config{
		PairTTL: 10 * time.Minute, SessionTTL: testSessionTTL, StepUpTTL: time.Millisecond,
	}, web)
	_, sess := pairDevice(t, mgr, "iPhone")
	ctx := t.Context()

	_, challengeID, err := mgr.BeginPasskeyRegistration(ctx, sess)
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration() error = %v", err)
	}
	time.Sleep(20 * time.Millisecond)

	err = mgr.FinishPasskeyRegistration(ctx, sess, challengeID, []byte(`{"id":"credential-1"}`))
	if !errors.Is(err, ErrBadCredential) {
		t.Fatalf("FinishPasskeyRegistration(expired) error = %v, want ErrBadCredential", err)
	}
}
func TestPasskeyLoginIssuesSession(t *testing.T) {
	t.Parallel()

	mgr, _, _ := newFakeManager(t)
	sessionToken, sess := pairDevice(t, mgr, "iPhone")
	finishRegistration(t, mgr, sess)
	ctx := t.Context()

	options, challengeID, err := mgr.BeginPasskeyLogin(ctx)
	if err != nil {
		t.Fatalf("BeginPasskeyLogin() error = %v", err)
	}
	if len(options.Response.AllowedCredentials) != 0 {
		t.Errorf("AllowedCredentials = %+v, want an empty allow-list", options.Response.AllowedCredentials)
	}
	token, name, err := mgr.FinishPasskeyLogin(ctx, challengeID, assertionBody(t, []byte(testCredentialID)))
	if err != nil {
		t.Fatalf("FinishPasskeyLogin() error = %v", err)
	}
	if name != "iPhone" {
		t.Errorf("DeviceName = %q, want iPhone", name)
	}
	if token == "" || token == sessionToken {
		t.Errorf("login token = %q, want a new session token", token)
	}
	restored, err := mgr.Authenticate(ctx, token)
	if err != nil {
		t.Fatalf("Authenticate(login token) error = %v", err)
	}
	if restored.DeviceID != sess.DeviceID {
		t.Errorf("login session device = %d, want %d", restored.DeviceID, sess.DeviceID)
	}

	// Церемония одноразовая: повторный finish той же challengeID отклоняется.
	if _, _, err := mgr.FinishPasskeyLogin(ctx, challengeID, assertionBody(t, []byte(testCredentialID))); err == nil {
		t.Fatal("second FinishPasskeyLogin() error = nil, want rejection")
	}
}

func TestPasskeyLoginRejectsUnknownCredential(t *testing.T) {
	t.Parallel()

	mgr, _, _ := newFakeManager(t)
	_, sess := pairDevice(t, mgr, "iPhone")
	finishRegistration(t, mgr, sess)
	ctx := t.Context()

	_, challengeID, err := mgr.BeginPasskeyLogin(ctx)
	if err != nil {
		t.Fatalf("BeginPasskeyLogin() error = %v", err)
	}
	_, _, err = mgr.FinishPasskeyLogin(ctx, challengeID, assertionBody(t, []byte("unknown-credential")))
	if !errors.Is(err, errs.ErrUnauthorized) {
		t.Fatalf("FinishPasskeyLogin(unknown) error = %v, want errs.ErrUnauthorized", err)
	}
}

func TestPasskeyLoginRejectsUnknownChallenge(t *testing.T) {
	t.Parallel()

	mgr, _, _ := newFakeManager(t)
	_, _, err := mgr.FinishPasskeyLogin(t.Context(), "missing-challenge", assertionBody(t, []byte(testCredentialID)))
	if !errors.Is(err, ErrBadCredential) {
		t.Fatalf("FinishPasskeyLogin() error = %v, want ErrBadCredential", err)
	}
}

func TestStepUpRequiresFreshAssertion(t *testing.T) {
	t.Parallel()

	mgr, _, _ := newFakeManager(t)
	sessionToken, sess := pairDevice(t, mgr, "iPhone")
	finishRegistration(t, mgr, sess)
	ctx := t.Context()

	current, err := mgr.Authenticate(ctx, sessionToken)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if mgr.HasStepUp(current) {
		t.Fatal("HasStepUp() = true before the assertion")
	}
	if err := mgr.RequireStepUp(current); !errors.Is(err, ErrStepUpRequired) {
		t.Fatalf("RequireStepUp() error = %v, want ErrStepUpRequired", err)
	} else if !errors.Is(err, errs.ErrForbidden) {
		t.Fatalf("RequireStepUp() error = %v, want errs.ErrForbidden", err)
	}

	_, challengeID, err := mgr.BeginStepUp(ctx, sess)
	if err != nil {
		t.Fatalf("BeginStepUp() error = %v", err)
	}
	if err := mgr.FinishStepUp(ctx, sess, challengeID, assertionBody(t, []byte(testCredentialID))); err != nil {
		t.Fatalf("FinishStepUp() error = %v", err)
	}
	if err := mgr.GrantStepUp(ctx, sessionToken); err != nil {
		t.Fatalf("GrantStepUp() error = %v", err)
	}

	current, err = mgr.Authenticate(ctx, sessionToken)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if !mgr.HasStepUp(current) {
		t.Fatal("HasStepUp() = false after GrantStepUp()")
	}
	if err := mgr.RequireStepUp(current); err != nil {
		t.Fatalf("RequireStepUp() error = %v, want nil", err)
	}
	window := time.Until(current.StepUpUntil)
	if window < 4*time.Minute || window > testStepUpTTL {
		t.Errorf("step-up window = %v, want about %v", window, testStepUpTTL)
	}
}

func TestStepUpRequiresRegisteredPasskey(t *testing.T) {
	t.Parallel()

	mgr, _, _ := newFakeManager(t)
	_, sess := pairDevice(t, mgr, "iPhone")
	_, _, err := mgr.BeginStepUp(t.Context(), sess)
	if !errors.Is(err, ErrNoCredential) {
		t.Fatalf("BeginStepUp() error = %v, want ErrNoCredential", err)
	}
}

func TestPasskeyUnavailableWithoutWebAuthn(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	_, sess := pairDevice(t, mgr, "iPhone")
	ctx := t.Context()

	if _, _, err := mgr.BeginPasskeyRegistration(ctx, sess); !errors.Is(err, ErrPasskeyUnavailable) {
		t.Errorf("BeginPasskeyRegistration() error = %v, want ErrPasskeyUnavailable", err)
	}
	if _, _, err := mgr.BeginPasskeyLogin(ctx); !errors.Is(err, ErrPasskeyUnavailable) {
		t.Errorf("BeginPasskeyLogin() error = %v, want ErrPasskeyUnavailable", err)
	}
	if _, _, err := mgr.BeginStepUp(ctx, sess); !errors.Is(err, ErrPasskeyUnavailable) {
		t.Errorf("BeginStepUp() error = %v, want ErrPasskeyUnavailable", err)
	}
	if _, _, err := mgr.FinishPasskeyLogin(ctx, "id", []byte(`{}`)); !errors.Is(err, ErrPasskeyUnavailable) {
		t.Errorf("FinishPasskeyLogin() error = %v, want ErrPasskeyUnavailable", err)
	}
	// Окно step-up без WebAuthn не открывается, поэтому опасные действия
	// недоступны: RequireStepUp отвечает ErrStepUpRequired.
	if err := mgr.RequireStepUp(sess); !errors.Is(err, ErrStepUpRequired) {
		t.Errorf("RequireStepUp() error = %v, want ErrStepUpRequired", err)
	}
}
