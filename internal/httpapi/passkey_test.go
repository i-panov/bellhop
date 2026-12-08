package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"bellhop/internal/auth"
	"bellhop/internal/config"
	"bellhop/internal/errs"
	"bellhop/internal/metrics"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// stubPasskeys — PasskeyAuth без базы: отдаёт заданные ответы и запоминает
// аргументы, чтобы тесты проверяли коды и проброс данных HTTP-слоя.
type stubPasskeys struct {
	creation      *protocol.CredentialCreation
	assertion     *protocol.CredentialAssertion
	challengeID   string
	token         string
	deviceName    string
	beginErr      error
	finishErr     error
	grantErr      error
	stepUpErr     error
	lastChallenge string
	granted       string
	grants        int
}

// BeginPasskeyRegistration реализует PasskeyAuth.
func (stub *stubPasskeys) BeginPasskeyRegistration(context.Context, *auth.Session) (*protocol.CredentialCreation, string, error) {
	if err := stub.options(); err != nil {
		return nil, "", err
	}

	return stub.credentialCreation(), stub.challengeID, nil
}

// FinishPasskeyRegistration реализует PasskeyAuth.
func (stub *stubPasskeys) FinishPasskeyRegistration(_ context.Context, _ *auth.Session, challengeID string, _ []byte) error {
	stub.lastChallenge = challengeID

	return stub.finishErr
}

// BeginPasskeyLogin реализует PasskeyAuth.
func (stub *stubPasskeys) BeginPasskeyLogin(context.Context) (*protocol.CredentialAssertion, string, error) {
	if err := stub.options(); err != nil {
		return nil, "", err
	}

	return stub.credentialAssertion(), stub.challengeID, nil
}

// FinishPasskeyLogin реализует PasskeyAuth.
func (stub *stubPasskeys) FinishPasskeyLogin(_ context.Context, challengeID string, _ []byte) (string, string, error) {
	stub.lastChallenge = challengeID
	if stub.finishErr != nil {
		return "", "", stub.finishErr
	}

	return stub.token, stub.deviceName, nil
}

// BeginStepUp реализует PasskeyAuth.
func (stub *stubPasskeys) BeginStepUp(context.Context, *auth.Session) (*protocol.CredentialAssertion, string, error) {
	if err := stub.options(); err != nil {
		return nil, "", err
	}

	return stub.credentialAssertion(), stub.challengeID, nil
}

// FinishStepUp реализует PasskeyAuth.
func (stub *stubPasskeys) FinishStepUp(_ context.Context, _ *auth.Session, challengeID string, _ []byte) error {
	stub.lastChallenge = challengeID

	return stub.finishErr
}

// GrantStepUp реализует PasskeyAuth.
func (stub *stubPasskeys) GrantStepUp(_ context.Context, token string) error {
	if stub.grantErr != nil {
		return stub.grantErr
	}
	stub.granted = token
	stub.grants++

	return nil
}

// RequireStepUp реализует PasskeyAuth.
func (stub *stubPasskeys) RequireStepUp(*auth.Session) error {
	return stub.stepUpErr
}

// options проверяет заданную ошибку begin.
func (stub *stubPasskeys) options() error {
	return stub.beginErr
}

// credentialCreation отдаёт опции регистрации по умолчанию.
func (stub *stubPasskeys) credentialCreation() *protocol.CredentialCreation {
	if stub.creation == nil {
		stub.creation = &protocol.CredentialCreation{Response: protocol.PublicKeyCredentialCreationOptions{
			Challenge:    protocol.URLEncodedBase64("passkey-challenge-0001"),
			RelyingParty: protocol.RelyingPartyEntity{ID: "bellhop.test", Name: "Bellhop"},
		}}
	}

	return stub.creation
}

// credentialAssertion отдаёт опции ассерта по умолчанию.
func (stub *stubPasskeys) credentialAssertion() *protocol.CredentialAssertion {
	if stub.assertion == nil {
		stub.assertion = &protocol.CredentialAssertion{Response: protocol.PublicKeyCredentialRequestOptions{
			Challenge:      protocol.URLEncodedBase64("passkey-challenge-0001"),
			RelyingPartyID: "bellhop.test",
		}}
	}

	return stub.assertion
}

// newPasskeyServer собирает сервер с фейковым PasskeyAuth и подменным
// исполнителем скриптов.
func newPasskeyServer(t *testing.T, passkeys PasskeyAuth) (*Server, *store.Store) {
	t.Helper()

	srv, st, _ := newPasskeyServerWithDir(t, passkeys)

	return srv, st
}

// newPasskeyServerWithDir возвращает ещё и папку скриптов для path-скриптов.
func newPasskeyServerWithDir(t *testing.T, passkeys PasskeyAuth) (*Server, *store.Store, string) {
	t.Helper()

	scriptsDir := t.TempDir()
	st := storetest.Open(t, filepath.Join(t.TempDir(), "passkey.db"))
	srv := New(Deps{
		Version:  "test-1",
		Broker:   NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  &fakeHistory{},
		Auth:     stubAuth{},
		Passkeys: passkeys,
		Store:    st,
		Registry: scripts.NewRegistry(scriptsDir),
		Runner:   scripts.NewRunner(&fakeExecutor{}, scripts.Config{LogDir: t.TempDir()}),
	})

	return srv, st, scriptsDir
}

// doPasskeyRequest выполняет запрос с cookie сессии.
func doPasskeyRequest(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "bellhop")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

func TestPasskeyRegisterRoutes(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1"}
	srv, _ := newPasskeyServer(t, passkeys)
	handler := srv.Handler()

	begin := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/begin", "")
	if begin.Code != http.StatusOK {
		t.Fatalf("begin status = %d, want 200: %s", begin.Code, begin.Body)
	}
	options := decodeScriptBody[struct {
		ChallengeID string `json:"challengeId"`
		PublicKey   struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}](t, begin)
	if options.ChallengeID != "challenge-1" {
		t.Errorf("challengeId = %q, want challenge-1", options.ChallengeID)
	}
	if options.PublicKey.Challenge == "" {
		t.Error("publicKey.challenge is empty, want raw WebAuthn options")
	}

	finish := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/finish",
		`{"challengeId":"challenge-1","credential":{"id":"credential-1"}}`)
	if finish.Code != http.StatusNoContent {
		t.Fatalf("finish status = %d, want 204: %s", finish.Code, finish.Body)
	}
	if passkeys.lastChallenge != "challenge-1" {
		t.Errorf("finish challenge = %q, want challenge-1", passkeys.lastChallenge)
	}
}

func TestPasskeyRegisterRejectsBadCredential(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", finishErr: auth.ErrBadCredential}
	srv, _ := newPasskeyServer(t, passkeys)

	rec := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/auth/passkey/register/finish",
		`{"challengeId":"challenge-1","credential":{"id":"credential-1"}}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body)
	}
	if body := decodeScriptBody[errorBody](t, rec); body.Code != "bad_credential" {
		t.Errorf("code = %q, want bad_credential", body.Code)
	}

	missing := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/auth/passkey/register/finish",
		`{"challengeId":"challenge-1"}`)
	if missing.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status without credential = %d, want 422", missing.Code)
	}
}

func TestPasskeyLoginSetsSessionCookie(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", token: "session-token", deviceName: "Pixel"}
	srv, _ := newPasskeyServer(t, passkeys)

	begin := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/auth/login/begin", "")
	if begin.Code != http.StatusOK {
		t.Fatalf("begin status = %d, want 200: %s", begin.Code, begin.Body)
	}
	finish := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/auth/login/finish",
		`{"challengeId":"challenge-1","credential":{"id":"credential-1"}}`)
	if finish.Code != http.StatusOK {
		t.Fatalf("finish status = %d, want 200: %s", finish.Code, finish.Body)
	}
	cookies := finish.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookieName || cookies[0].Value != "session-token" {
		t.Fatalf("cookies = %+v, want %s=session-token", cookies, sessionCookieName)
	}
	if body := decodeScriptBody[sessionBody](t, finish); body.DeviceName != "Pixel" {
		t.Errorf("deviceName = %q, want Pixel", body.DeviceName)
	}
}

func TestPasskeyLoginFailed(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", finishErr: errs.ErrUnauthorized}
	srv, _ := newPasskeyServer(t, passkeys)

	rec := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/auth/login/finish",
		`{"challengeId":"challenge-1","credential":{"id":"unknown"}}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body)
	}
	if body := decodeScriptBody[errorBody](t, rec); body.Code != "login_failed" {
		t.Errorf("code = %q, want login_failed", body.Code)
	}
}

func TestPasskeyLoginRateLimited(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1"}
	srv, _ := newPasskeyServer(t, passkeys)

	for attempt := range pairAttempts {
		rec := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/auth/login/begin", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want 200", attempt+1, rec.Code)
		}
	}
	rec := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/auth/login/begin", "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rec.Code, rec.Body)
	}
}

func TestStepUpRoutes(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1"}
	srv, _ := newPasskeyServer(t, passkeys)
	handler := srv.Handler()

	begin := doPasskeyRequest(t, handler, http.MethodPost, "/api/stepup/begin", "")
	if begin.Code != http.StatusOK {
		t.Fatalf("begin status = %d, want 200: %s", begin.Code, begin.Body)
	}
	finish := doPasskeyRequest(t, handler, http.MethodPost, "/api/stepup/finish",
		`{"challengeId":"challenge-1","credential":{"id":"credential-1"}}`)
	if finish.Code != http.StatusNoContent {
		t.Fatalf("finish status = %d, want 204: %s", finish.Code, finish.Body)
	}
	if passkeys.granted != "test" || passkeys.grants != 1 {
		t.Errorf("granted = %q (%d times), want the session cookie once", passkeys.granted, passkeys.grants)
	}
}

func TestStepUpNeedsPasskey(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", beginErr: auth.ErrNoCredential}
	srv, _ := newPasskeyServer(t, passkeys)

	rec := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/stepup/begin", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body)
	}
	if body := decodeScriptBody[errorBody](t, rec); body.Code != "no_passkey" {
		t.Errorf("code = %q, want no_passkey", body.Code)
	}
}

func TestPasskeyRoutesUnavailable(t *testing.T) {
	t.Parallel()

	srv, _ := newPasskeyServer(t, nil)
	handler := srv.Handler()

	paths := []string{
		"/api/auth/passkey/register/begin",
		"/api/auth/passkey/register/finish",
		"/api/auth/login/begin",
		"/api/auth/login/finish",
		"/api/stepup/begin",
		"/api/stepup/finish",
	}
	for _, path := range paths {
		rec := doPasskeyRequest(t, handler, http.MethodPost, path,
			`{"challengeId":"challenge-1","credential":{"id":"credential-1"}}`)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503", path, rec.Code)
		}
		if body := decodeScriptBody[errorBody](t, rec); body.Code != "passkey_unavailable" {
			t.Fatalf("%s code = %q, want passkey_unavailable", path, body.Code)
		}
	}
}

func TestDangerousRunRequiresStepUp(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", stepUpErr: auth.ErrStepUpRequired}
	srv, st := newPasskeyServer(t, passkeys)
	created, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "Danger", Kind: scripts.KindPath, Path: "/bin/true", Enabled: true, Dangerous: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	path := "/api/scripts/" + strconv.FormatInt(created.ID, 10) + "/run"

	denied := doPasskeyRequest(t, srv.Handler(), http.MethodPost, path, "")
	if denied.Code != http.StatusForbidden {
		t.Fatalf("run status = %d, want 403: %s", denied.Code, denied.Body)
	}
	if body := decodeScriptBody[errorBody](t, denied); body.Code != "step_up_required" {
		t.Errorf("code = %q, want step_up_required", body.Code)
	}

	passkeys.stepUpErr = nil
	allowed := doPasskeyRequest(t, srv.Handler(), http.MethodPost, path, "")
	if allowed.Code != http.StatusAccepted {
		t.Fatalf("run status = %d, want 202: %s", allowed.Code, allowed.Body)
	}
}

func TestDeviceRevokeRequiresStepUp(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", stepUpErr: auth.ErrStepUpRequired}
	srv, _ := newPasskeyServer(t, passkeys)
	handler := srv.Handler()

	denied := doPasskeyRequest(t, handler, http.MethodDelete, "/api/devices/2", "")
	if denied.Code != http.StatusForbidden {
		t.Fatalf("revoke status = %d, want 403: %s", denied.Code, denied.Body)
	}
	if body := decodeScriptBody[errorBody](t, denied); body.Code != "step_up_required" {
		t.Errorf("code = %q, want step_up_required", body.Code)
	}

	// Своё устройство отзывается без подтверждения: иначе потерянный доступ
	// не закрыть.
	self := doPasskeyRequest(t, handler, http.MethodDelete, "/api/devices/1", "")
	if self.Code != http.StatusNoContent {
		t.Fatalf("self revoke status = %d, want 204: %s", self.Code, self.Body)
	}

	passkeys.stepUpErr = nil
	allowed := doPasskeyRequest(t, handler, http.MethodDelete, "/api/devices/2", "")
	if allowed.Code != http.StatusNoContent {
		t.Fatalf("revoke with step-up status = %d, want 204: %s", allowed.Code, allowed.Body)
	}
}

func TestPasskeyUnavailableWithNilWebAuthn(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "lan.db"))
	cfg := config.Config{PairTTL: time.Minute, SessionTTL: time.Hour, StepUpTTL: time.Minute}
	mgr := auth.NewManager(st, cfg, nil)
	pairToken, err := mgr.NewPairToken(t.Context())
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	sessionToken, _, err := mgr.Exchange(t.Context(), pairToken, "iPhone")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	srv := New(Deps{
		Version:  "test-1",
		Broker:   NewBroker(),
		Metrics:  metrics.NewSampler(),
		Rollups:  &fakeHistory{},
		Auth:     mgr,
		Passkeys: mgr,
		Store:    st,
		Registry: scripts.NewRegistry(t.TempDir()),
		Runner:   scripts.NewRunner(&fakeExecutor{}, scripts.Config{LogDir: t.TempDir()}),
	})
	handler := srv.Handler()

	for _, path := range []string{
		"/api/auth/passkey/register/begin",
		"/api/auth/login/begin",
		"/api/stepup/begin",
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(""))
		req.Header.Set("X-Requested-With", "bellhop")
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionToken})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503: %s", path, rec.Code, rec.Body)
		}
		if body := decodeScriptBody[errorBody](t, rec); body.Code != "passkey_unavailable" {
			t.Errorf("%s code = %q, want passkey_unavailable", path, body.Code)
		}
	}

	// Опасный скрипт без возможности открыть окно step-up не запускается.
	created, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "Danger", Kind: scripts.KindPath, Path: "/bin/true", Enabled: true, Dangerous: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/scripts/"+strconv.FormatInt(created.ID, 10)+"/run", strings.NewReader(""))
	req.Header.Set("X-Requested-With", "bellhop")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionToken})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("dangerous run status = %d, want 403: %s", rec.Code, rec.Body)
	}
	if body := decodeScriptBody[errorBody](t, rec); body.Code != "step_up_required" {
		t.Errorf("code = %q, want step_up_required", body.Code)
	}
}

func TestScriptCRUDRequiresStepUp(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", stepUpErr: auth.ErrStepUpRequired}
	srv, st, scriptsDir := newPasskeyServerWithDir(t, passkeys)
	handler := srv.Handler()
	file := writeScriptFile(t, scriptsDir, "plain.sh")
	body := fmt.Sprintf(`{"name":"Plain","kind":"path","path":%q,"enabled":true}`, file)

	created := doPasskeyRequest(t, handler, http.MethodPost, "/api/scripts", body)
	if created.Code != http.StatusForbidden {
		t.Fatalf("create status = %d, want 403: %s", created.Code, created.Body)
	}

	record := createScriptRecord(t, st, scriptsDir, "existing", false)
	path := "/api/scripts/" + strconv.FormatInt(record.ID, 10)
	patched := doPasskeyRequest(t, handler, http.MethodPatch, path, `{"name":"Renamed"}`)
	if patched.Code != http.StatusForbidden {
		t.Fatalf("patch status = %d, want 403: %s", patched.Code, patched.Body)
	}
	deleted := doPasskeyRequest(t, handler, http.MethodDelete, path, "")
	if deleted.Code != http.StatusForbidden {
		t.Fatalf("delete status = %d, want 403: %s", deleted.Code, deleted.Body)
	}
}

// TestDangerousScriptCreateRequiresStepUp проверяет step-up на создание
// опасного скрипта и успешное создание после подтверждения.
func TestDangerousScriptCreateRequiresStepUp(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{stepUpErr: auth.ErrStepUpRequired}
	srv, _, scriptsDir := newPasskeyServerWithDir(t, passkeys)
	file := writeScriptFile(t, scriptsDir, "danger.sh")
	body := fmt.Sprintf(`{"name":"Danger","kind":"path","path":%q,"enabled":true,"dangerous":true}`, file)

	denied := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/scripts", body)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("create status = %d, want 403: %s", denied.Code, denied.Body)
	}
	if got := decodeScriptBody[errorBody](t, denied).Code; got != "step_up_required" {
		t.Errorf("code = %q, want step_up_required", got)
	}

	passkeys.stepUpErr = nil
	allowed := doPasskeyRequest(t, srv.Handler(), http.MethodPost, "/api/scripts", body)
	if allowed.Code != http.StatusCreated {
		t.Fatalf("create with step-up status = %d, want 201: %s", allowed.Code, allowed.Body)
	}
	var created scripts.Script
	if err := json.Unmarshal(allowed.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode script: %v", err)
	}
	if !created.Dangerous {
		t.Errorf("created dangerous = false, want true")
	}
}

// TestDangerousScriptPatchRequiresStepUp проверяет step-up и при включении
// флага dangerous, и при его выключении у уже опасного скрипта.
func TestDangerousScriptPatchRequiresStepUp(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{stepUpErr: auth.ErrStepUpRequired}
	srv, st, scriptsDir := newPasskeyServerWithDir(t, passkeys)
	dangerous := createScriptRecord(t, st, scriptsDir, "danger", true)
	plain := createScriptRecord(t, st, scriptsDir, "plain", false)
	handler := srv.Handler()

	offPath := "/api/scripts/" + strconv.FormatInt(dangerous.ID, 10)
	deniedOff := doPasskeyRequest(t, handler, http.MethodPatch, offPath, `{"dangerous":false}`)
	if deniedOff.Code != http.StatusForbidden {
		t.Fatalf("disable dangerous status = %d, want 403: %s", deniedOff.Code, deniedOff.Body)
	}
	if got := decodeScriptBody[errorBody](t, deniedOff).Code; got != "step_up_required" {
		t.Errorf("disable code = %q, want step_up_required", got)
	}

	onPath := "/api/scripts/" + strconv.FormatInt(plain.ID, 10)
	deniedOn := doPasskeyRequest(t, handler, http.MethodPatch, onPath, `{"dangerous":true}`)
	if deniedOn.Code != http.StatusForbidden {
		t.Fatalf("enable dangerous status = %d, want 403: %s", deniedOn.Code, deniedOn.Body)
	}
	if got := decodeScriptBody[errorBody](t, deniedOn).Code; got != "step_up_required" {
		t.Errorf("enable code = %q, want step_up_required", got)
	}

	passkeys.stepUpErr = nil
	allowedOff := doPasskeyRequest(t, handler, http.MethodPatch, offPath, `{"dangerous":false}`)
	if allowedOff.Code != http.StatusOK {
		t.Fatalf("disable with step-up status = %d, want 200: %s", allowedOff.Code, allowedOff.Body)
	}
	allowedOn := doPasskeyRequest(t, handler, http.MethodPatch, onPath, `{"dangerous":true}`)
	if allowedOn.Code != http.StatusOK {
		t.Fatalf("enable with step-up status = %d, want 200: %s", allowedOn.Code, allowedOn.Body)
	}
}

// seedDeviceCredential создаёт устройство stub-сессии (DeviceID 1) и
// сохраняет за ним один креденшел: повторная регистрация считается при
// живом креденшеле.
func seedDeviceCredential(t *testing.T, st *store.Store) {
	t.Helper()

	deviceID, err := st.CreateDevice(t.Context(), "stub")
	if err != nil {
		t.Fatalf("create device: %v", err)
	}
	if err := st.SaveCredential(t.Context(), store.Credential{
		DeviceID:     deviceID,
		CredentialID: []byte("credential-1"),
		PublicKey:    []byte("public-key-1"),
	}); err != nil {
		t.Fatalf("save credential: %v", err)
	}
}

// TestPasskeyReRegisterRequiresStepUp повторная регистрация при живом
// креденшеле без свежего step-up отклоняется 403 step_up_required.
func TestPasskeyReRegisterRequiresStepUp(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", stepUpErr: auth.ErrStepUpRequired}
	srv, st := newPasskeyServer(t, passkeys)
	seedDeviceCredential(t, st)
	handler := srv.Handler()

	begin := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/begin", "")
	if begin.Code != http.StatusForbidden {
		t.Fatalf("begin status = %d, want 403: %s", begin.Code, begin.Body)
	}
	if body := decodeScriptBody[errorBody](t, begin); body.Code != "step_up_required" {
		t.Fatalf("begin code = %q, want step_up_required", body.Code)
	}

	finish := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/finish",
		`{"challengeId":"challenge-1","credential":{"id":"credential-2"}}`)
	if finish.Code != http.StatusForbidden {
		t.Fatalf("finish status = %d, want 403: %s", finish.Code, finish.Body)
	}
	if body := decodeScriptBody[errorBody](t, finish); body.Code != "step_up_required" {
		t.Fatalf("finish code = %q, want step_up_required", body.Code)
	}

	// Со свежим step-up повторная регистрация снова доступна.
	passkeys.stepUpErr = nil
	allowed := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/begin", "")
	if allowed.Code != http.StatusOK {
		t.Fatalf("begin with step-up status = %d, want 200: %s", allowed.Code, allowed.Body)
	}
	allowedFinish := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/finish",
		`{"challengeId":"challenge-1","credential":{"id":"credential-2"}}`)
	if allowedFinish.Code != http.StatusNoContent {
		t.Fatalf("finish with step-up status = %d, want 204: %s", allowedFinish.Code, allowedFinish.Body)
	}
}

// TestPasskeyFirstRegisterNoStepUp первая регистрация без креденшелов идёт
// как раньше, без step-up.
func TestPasskeyFirstRegisterNoStepUp(t *testing.T) {
	t.Parallel()

	passkeys := &stubPasskeys{challengeID: "challenge-1", stepUpErr: auth.ErrStepUpRequired}
	srv, _ := newPasskeyServer(t, passkeys)
	handler := srv.Handler()

	begin := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/begin", "")
	if begin.Code != http.StatusOK {
		t.Fatalf("begin status = %d, want 200: %s", begin.Code, begin.Body)
	}

	finish := doPasskeyRequest(t, handler, http.MethodPost, "/api/auth/passkey/register/finish",
		`{"challengeId":"challenge-1","credential":{"id":"credential-1"}}`)
	if finish.Code != http.StatusNoContent {
		t.Fatalf("finish status = %d, want 204: %s", finish.Code, finish.Body)
	}
}

// createScriptRecord сохраняет скрипт в обход HTTP-слоя.
func createScriptRecord(t *testing.T, st *store.Store, dir, name string, dangerous bool) scripts.Script {
	t.Helper()

	created, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: name, Kind: scripts.KindPath, Path: writeScriptFile(t, dir, name+".sh"),
		Enabled: true, Dangerous: dangerous,
	})
	if err != nil {
		t.Fatalf("create script %q: %v", name, err)
	}

	return created
}
