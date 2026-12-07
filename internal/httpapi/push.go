package httpapi

import (
	"errors"
	"net/http"
	"net/url"

	"bellhop/internal/errs"
	"bellhop/internal/push"
)

const (
	// maxPushBody — предел тела запроса подписки в байтах.
	maxPushBody = 8 << 10
	// codePushUnavailable — код отказа, когда WebPush выключен.
	codePushUnavailable = "push_unavailable"
	// msgPushUnavailable — текст отказа при выключенном WebPush.
	msgPushUnavailable = "push notifications are unavailable"
)

// vapidBody — ответ GET /api/push/vapid.
type vapidBody struct {
	PublicKey string `json:"publicKey"`
}

// pushSubscriptionBody — тело POST и DELETE /api/push/subscribe. Отписке
// нужен только endpoint, поэтому остальные поля необязательны.
type pushSubscriptionBody struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// registerPushRoutes добавляет маршруты WebPush-подписок.
func (srv *Server) registerPushRoutes() {
	srv.mux.HandleFunc("GET /api/push/vapid", srv.requireSession(srv.handlePushVAPID))
	srv.mux.HandleFunc("POST /api/push/subscribe", srv.requireSession(srv.handlePushSubscribe))
	srv.mux.HandleFunc("DELETE /api/push/subscribe", srv.requireSession(srv.handlePushUnsubscribe))
}

// handlePushVAPID отдаёт публичный ключ для PushManager.subscribe.
func (srv *Server) handlePushVAPID(w http.ResponseWriter, _ *http.Request) {
	if !srv.pushEnabled(w) {
		return
	}
	srv.writeJSON(w, http.StatusOK, vapidBody{PublicKey: srv.deps.Push.PublicKey()})
}

// handlePushSubscribe сохраняет подписку текущего устройства; повторная
// подписка того же браузера обновляет её ключи.
func (srv *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	if !srv.pushEnabled(w) {
		return
	}
	session := sessionFrom(r.Context())
	if session == nil {
		srv.writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")

		return
	}
	var input pushSubscriptionBody
	if !srv.decodeJSON(w, r, &input, maxPushBody) {
		return
	}
	sub := push.Subscription{Endpoint: input.Endpoint, P256dh: input.P256dh, Auth: input.Auth}
	if !validPushSubscription(sub) {
		srv.writeError(w, http.StatusUnprocessableEntity, "bad_subscription", "endpoint and keys are required")

		return
	}
	if err := srv.deps.Push.Subscribe(r.Context(), session.DeviceID, sub); err != nil {
		if errors.Is(err, errs.ErrInvalid) {
			srv.writeError(w, http.StatusUnprocessableEntity, "bad_subscription", "endpoint and keys are required")

			return
		}
		srv.writeInternalError(w, "subscribe push", err)

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handlePushUnsubscribe удаляет подписку по endpoint. Endpoint принимается
// телом {endpoint} или параметром запроса ?endpoint=; тело важнее параметра.
// Повторная отписка не ошибка: цель вызывающего уже достигнута.
func (srv *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if srv.deps.Push == nil {
		srv.writeError(w, http.StatusServiceUnavailable, codePushUnavailable, msgPushUnavailable)

		return
	}
	var input pushSubscriptionBody
	if r.ContentLength != 0 && !srv.decodeJSON(w, r, &input, maxPushBody) {
		return
	}
	endpoint := input.Endpoint
	if endpoint == "" {
		endpoint = r.URL.Query().Get("endpoint")
	}
	if !validPushEndpoint(endpoint) {
		srv.writeError(w, http.StatusUnprocessableEntity, "bad_subscription", "endpoint is required")

		return
	}
	if err := srv.deps.Push.Unsubscribe(r.Context(), endpoint); err != nil {
		srv.writeInternalError(w, "unsubscribe push", err)

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pushEnabled проверяет, что сервис собран и умеет отдавать публичный ключ.
func (srv *Server) pushEnabled(w http.ResponseWriter) bool {
	if srv.deps.Push == nil || srv.deps.Push.PublicKey() == "" {
		srv.writeError(w, http.StatusServiceUnavailable, codePushUnavailable, msgPushUnavailable)

		return false
	}

	return true
}

// validPushSubscription проверяет подписку: браузер присылает абсолютный
// endpoint и два непустых ключа шифрования.
func validPushSubscription(sub push.Subscription) bool {
	return validPushEndpoint(sub.Endpoint) && sub.P256dh != "" && sub.Auth != ""
}

// validPushEndpoint проверяет, что endpoint — абсолютный https-адрес:
// именно по нему сервер будет отправлять уведомления. http запрещён:
// смешанный контент и риск перехвата capability-URL.
func validPushEndpoint(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return false
	}

	return parsed.Scheme == "https" && parsed.Hostname() != ""
}
