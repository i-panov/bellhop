package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-webauthn/webauthn/protocol"

	"bellhop/internal/auth"
	"bellhop/internal/errs"
)

// PasskeyAuth — церемонии WebAuthn и окно step-up для HTTP-слоя. Реализуется
// *auth.Manager; nil означает, что passkey не настроен, — маршруты церемоний
// отвечают 503 passkey_unavailable, а опасные действия недоступны.
type PasskeyAuth interface {
	// BeginPasskeyRegistration отдаёт опции регистрации passkey.
	BeginPasskeyRegistration(ctx context.Context, sess *auth.Session) (*protocol.CredentialCreation, string, error)
	// FinishPasskeyRegistration проверяет ответ аутентификатора.
	FinishPasskeyRegistration(ctx context.Context, sess *auth.Session, challengeID string, body []byte) error
	// BeginPasskeyLogin отдаёт опции discoverable-входа.
	BeginPasskeyLogin(ctx context.Context) (*protocol.CredentialAssertion, string, error)
	// FinishPasskeyLogin проверяет ассерт и выдаёт сессию.
	FinishPasskeyLogin(ctx context.Context, challengeID string, body []byte) (string, string, error)
	// BeginStepUp отдаёт опции подтверждения текущего устройства.
	BeginStepUp(ctx context.Context, sess *auth.Session) (*protocol.CredentialAssertion, string, error)
	// FinishStepUp проверяет ассерт подтверждения.
	FinishStepUp(ctx context.Context, sess *auth.Session, challengeID string, body []byte) error
	// GrantStepUp открывает окно опасных действий для сессии.
	GrantStepUp(ctx context.Context, sessionToken string) error
	// RequireStepUp проверяет свежесть подтверждения.
	RequireStepUp(sess *auth.Session) error
}

// PasskeyAvailability — необязательное расширение PasskeyAuth: сервис сам
// сообщает, настроен ли WebAuthn. Без него /api/health считает настроенный
// сервис доступным.
type PasskeyAvailability interface {
	// PasskeyAvailable сообщает, можно ли проводить церемонии WebAuthn.
	PasskeyAvailable() bool
}

// passkeyBeginBody — ответ begin-маршрута: идентификатор церемонии и опции
// для navigator.credentials, которые браузер получает без обёрток.
type passkeyBeginBody struct {
	ChallengeID string          `json:"challengeId"`
	PublicKey   json.RawMessage `json:"publicKey"`
}

// passkeyFinishBody — тело finish-маршрута: идентификатор церемонии и ответ
// аутентификатора в формате WebAuthn JSON.
type passkeyFinishBody struct {
	ChallengeID string          `json:"challengeId"`
	Credential  json.RawMessage `json:"credential"`
}

const (
	// maxPasskeyBody — предел тела finish-маршрута в байтах: аттестация
	// укладывается в единицы килобайт, остальное — мусор.
	maxPasskeyBody = 64 << 10
)

// *auth.Manager — эталонная реализация PasskeyAuth.
var _ PasskeyAuth = (*auth.Manager)(nil)

// registerPasskeyRoutes добавляет маршруты passkey и подтверждения действий.
func (srv *Server) registerPasskeyRoutes() {
	srv.mux.HandleFunc("POST /api/auth/passkey/register/begin", srv.requireSession(srv.handlePasskeyRegisterBegin))
	srv.mux.HandleFunc("POST /api/auth/passkey/register/finish", srv.requireSession(srv.handlePasskeyRegisterFinish))
	srv.mux.HandleFunc("POST /api/auth/login/begin", srv.handleLoginBegin)
	srv.mux.HandleFunc("POST /api/auth/login/finish", srv.handleLoginFinish)
	srv.mux.HandleFunc("POST /api/stepup/begin", srv.requireSession(srv.handleStepUpBegin))
	srv.mux.HandleFunc("POST /api/stepup/finish", srv.requireSession(srv.handleStepUpFinish))
}

// handlePasskeyRegisterBegin отдаёт опции регистрации passkey для текущего
// устройства. Повторный begin отменяет предыдущую церемонию. Повторная
// регистрация при живом креденшеле требует свежего step-up.
func (srv *Server) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Passkeys == nil {
		srv.writePasskeyUnavailable(w)

		return
	}
	if has, err := srv.hasPasskeyCredential(r.Context(), sessionFrom(r.Context())); err != nil {
		srv.writeInternalError(w, "check passkey credentials", err)

		return
	} else if has && !srv.requireStepUp(w, r) {
		return
	}
	options, challengeID, err := srv.deps.Passkeys.BeginPasskeyRegistration(r.Context(), sessionFrom(r.Context()))
	if err != nil {
		srv.writeCredentialError(w, "begin passkey registration", err)

		return
	}
	srv.writePasskeyOptions(w, challengeID, options)
}

// handlePasskeyRegisterFinish сохраняет креденшел за текущим устройством.
// Обход Begin прямым Finish не снимает требование step-up при живом креденшеле.
func (srv *Server) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Passkeys == nil {
		srv.writePasskeyUnavailable(w)

		return
	}
	if has, err := srv.hasPasskeyCredential(r.Context(), sessionFrom(r.Context())); err != nil {
		srv.writeInternalError(w, "check passkey credentials", err)

		return
	} else if has && !srv.requireStepUp(w, r) {
		return
	}
	body, ok := srv.decodePasskeyFinish(w, r)
	if !ok {
		return
	}
	err := srv.deps.Passkeys.FinishPasskeyRegistration(r.Context(), sessionFrom(r.Context()),
		body.ChallengeID, body.Credential)
	if err != nil {
		srv.writeCredentialError(w, "finish passkey registration", err)

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleLoginBegin отдаёт опции discoverable-входа. Маршрут публичный,
// поэтому попытки ограничены как у пейринга.
func (srv *Server) handleLoginBegin(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Passkeys == nil {
		srv.writePasskeyUnavailable(w)

		return
	}
	if !srv.loginLimits.allow(srv.clientIP(r)) {
		srv.writeError(w, http.StatusTooManyRequests, "too_many_attempts", "too many login attempts")

		return
	}
	options, challengeID, err := srv.deps.Passkeys.BeginPasskeyLogin(r.Context())
	if err != nil {
		srv.writeLoginError(w, "begin passkey login", err)

		return
	}
	srv.writePasskeyOptions(w, challengeID, options)
}

// handleLoginFinish проверяет ассерт и выдаёт cookie сессии устройства.
func (srv *Server) handleLoginFinish(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Passkeys == nil {
		srv.writePasskeyUnavailable(w)

		return
	}
	body, ok := srv.decodePasskeyFinish(w, r)
	if !ok {
		return
	}
	token, deviceName, err := srv.deps.Passkeys.FinishPasskeyLogin(r.Context(), body.ChallengeID, body.Credential)
	if err != nil {
		srv.writeLoginError(w, "finish passkey login", err)

		return
	}
	http.SetCookie(w, srv.sessionCookie(token))
	srv.writeJSON(w, http.StatusOK, sessionBody{DeviceName: deviceName})
}

// handleStepUpBegin отдаёт опции подтверждения текущего устройства.
func (srv *Server) handleStepUpBegin(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Passkeys == nil {
		srv.writePasskeyUnavailable(w)

		return
	}
	options, challengeID, err := srv.deps.Passkeys.BeginStepUp(r.Context(), sessionFrom(r.Context()))
	if err != nil {
		srv.writeCredentialError(w, "begin step-up", err)

		return
	}
	srv.writePasskeyOptions(w, challengeID, options)
}

// handleStepUpFinish проверяет ассерт и открывает окно опасных действий для
// текущей сессии.
func (srv *Server) handleStepUpFinish(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Passkeys == nil {
		srv.writePasskeyUnavailable(w)

		return
	}
	body, ok := srv.decodePasskeyFinish(w, r)
	if !ok {
		return
	}
	if err := srv.deps.Passkeys.FinishStepUp(r.Context(), sessionFrom(r.Context()),
		body.ChallengeID, body.Credential); err != nil {
		srv.writeCredentialError(w, "finish step-up", err)

		return
	}
	cookie, err := r.Cookie(srv.cookieName())
	if err != nil || cookie.Value == "" {
		srv.writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")

		return
	}
	if err := srv.deps.Passkeys.GrantStepUp(r.Context(), cookie.Value); err != nil {
		if errors.Is(err, errs.ErrUnauthorized) || errors.Is(err, errs.ErrInvalid) {
			srv.writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")

			return
		}
		srv.writeInternalError(w, "grant step-up", err)

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requireStepUp проверяет свежесть подтверждения и сам отвечает 403
// step_up_required. Опасные действия вызывают его до любых изменений.
func (srv *Server) requireStepUp(w http.ResponseWriter, r *http.Request) bool {
	if srv.deps.Passkeys == nil {
		srv.writeStepUpRequired(w)

		return false
	}
	err := srv.deps.Passkeys.RequireStepUp(sessionFrom(r.Context()))
	if err == nil {
		return true
	}
	if errors.Is(err, auth.ErrStepUpRequired) {
		srv.writeStepUpRequired(w)

		return false
	}
	srv.writeInternalError(w, "require step-up", err)

	return false
}

// hasPasskeyCredential сообщает, есть ли у устройства креденшелы: повторная
// регистрация при непустом списке требует свежего step-up.
func (srv *Server) hasPasskeyCredential(ctx context.Context, sess *auth.Session) (bool, error) {
	if sess == nil {
		return false, nil
	}
	creds, err := srv.deps.Store.CredentialsByDevice(ctx, sess.DeviceID)
	if err != nil {
		return false, fmt.Errorf("credentials by device: %w", err)
	}

	return len(creds) > 0, nil
}

// writePasskeyOptions отвечает опциями церемонии в формате, который браузер
// передаёт в navigator.credentials.create/get без преобразований.
func (srv *Server) writePasskeyOptions(w http.ResponseWriter, challengeID string, options any) {
	raw, err := json.Marshal(passkeyPublicKey(options))
	if err != nil {
		srv.writeInternalError(w, "encode passkey options", err)

		return
	}
	srv.writeJSON(w, http.StatusOK, passkeyBeginBody{ChallengeID: challengeID, PublicKey: raw})
}

// passkeyPublicKey отдаёт сам словарь опций: библиотека оборачивает его в
// {"publicKey": ...}, а браузеру нужен объект для navigator.credentials.
func passkeyPublicKey(options any) any {
	switch typed := options.(type) {
	case *protocol.CredentialCreation:
		return typed.Response
	case *protocol.CredentialAssertion:
		return typed.Response
	default:
		return options
	}
}

// decodePasskeyFinish читает тело finish-маршрута и проверяет обязательные поля.
func (srv *Server) decodePasskeyFinish(w http.ResponseWriter, r *http.Request) (passkeyFinishBody, bool) {
	var body passkeyFinishBody
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPasskeyBody))
	if err := decoder.Decode(&body); err != nil {
		//nolint:errcheck // AsType возвращает найденное значение и признак, а не ошибку.
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			srv.writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body is too large")

			return passkeyFinishBody{}, false
		}
		srv.writeError(w, http.StatusUnprocessableEntity, "bad_json", "invalid body")

		return passkeyFinishBody{}, false
	}
	if body.ChallengeID == "" || len(body.Credential) == 0 {
		srv.writeError(w, http.StatusUnprocessableEntity, "bad_json", "challengeId and credential are required")

		return passkeyFinishBody{}, false
	}

	return body, true
}

// writeCredentialError переводит ошибки церемоний в коды API. Неизвестный
// аутентификатор и просроченная церемония — ответ клиента, а не сбой сервера.
func (srv *Server) writeCredentialError(w http.ResponseWriter, operation string, err error) {
	switch {
	case errors.Is(err, auth.ErrPasskeyUnavailable):
		srv.writePasskeyUnavailable(w)
	case errors.Is(err, auth.ErrNoCredential):
		srv.writeError(w, http.StatusConflict, "no_passkey", "no passkey is registered for this device")
	case isCredentialRejection(err):
		srv.deps.Logger.Warn("passkey credential rejected",
			"operation", operation, "error", err)
		srv.writeError(w, http.StatusUnprocessableEntity, "bad_credential", "credential is invalid")
	default:
		srv.writeInternalError(w, operation, err)
	}
}

// writeLoginError переводит ошибки входа в 401 login_failed: публичный
// маршрут не должен подсказывать, почему именно ассерт не подошёл.
func (srv *Server) writeLoginError(w http.ResponseWriter, operation string, err error) {
	switch {
	case errors.Is(err, auth.ErrPasskeyUnavailable):
		srv.writePasskeyUnavailable(w)
	case isCredentialRejection(err):
		srv.deps.Logger.Warn("passkey login rejected",
			"operation", operation, "error", err)
		srv.writeError(w, http.StatusUnauthorized, "login_failed", "passkey login failed")
	default:
		srv.writeInternalError(w, operation, err)
	}
}

// isCredentialRejection сообщает, что ошибка означает неверный ответ клиента.
func isCredentialRejection(err error) bool {
	return errors.Is(err, auth.ErrBadCredential) ||
		errors.Is(err, errs.ErrConflict) ||
		errors.Is(err, errs.ErrUnauthorized) ||
		errors.Is(err, errs.ErrNotFound) ||
		errors.Is(err, errs.ErrInvalid)
}

// writePasskeyUnavailable отвечает 503 на маршруты, которым нужен WebAuthn.
func (srv *Server) writePasskeyUnavailable(w http.ResponseWriter) {
	srv.writeError(w, http.StatusServiceUnavailable, "passkey_unavailable", "passkey is not configured")
}

// writeStepUpRequired отвечает 403 на опасное действие без свежего ассерта.
func (srv *Server) writeStepUpRequired(w http.ResponseWriter) {
	srv.writeError(w, http.StatusForbidden, "step_up_required", "confirm the action with your passkey")
}
