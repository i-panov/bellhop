// Package push отправляет WebPush-уведомления подписанным устройствам.
//
// VAPID-ключи лежат в таблице settings обычным текстом: файл базы создаётся
// с правами 0600 в каталоге данных 0700, поэтому отдельного шифрования нет.
// Смена пары ключей делает прежние подписки браузеров недействительными.
package push

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"bellhop/internal/store"
)

const (
	// settingVAPIDPublic и settingVAPIDPrivate — ключи пары в таблице settings.
	settingVAPIDPublic  = "vapid_public"
	settingVAPIDPrivate = "vapid_private"
	// defaultSubject — контакт отправителя для push-сервисов (RFC 8292).
	defaultSubject = "mailto:bellhop@localhost"
	// notifyTTL — сколько push-сервис хранит уведомление для спящего устройства.
	notifyTTL = 300
	// notifyTimeout — предел одной асинхронной рассылки: очередь не держит
	// горутину дольше, чем уведомление остаётся полезным.
	notifyTimeout = 5 * time.Second
)

// Keys — пара VAPID-ключей и контакт отправителя.
type Keys struct {
	Public  string
	Private string
	Subject string
}

// Subscription — подписка одного браузера, выданная Push API.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// Payload — уведомление в формате service worker'а: JSON {title, body, url}.
type Payload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

// Service хранит подписки устройств и рассылает им уведомления.
type Service struct {
	st     *store.Store
	keys   Keys
	logger *slog.Logger
	// client — транспорт рассылки; поле, а не константа, чтобы тест мог
	// подменить его, не поднимая сеть.
	client webpush.HTTPClient
}

// NewService создаёт сервис с готовыми ключами; пустой Subject заменяется
// контактом по умолчанию, nil-логгер — slog.Default().
func NewService(st *store.Store, keys Keys, logger *slog.Logger) *Service {
	if keys.Subject == "" {
		keys.Subject = defaultSubject
	}
	if logger == nil {
		logger = slog.Default()
	}

	return &Service{
		st:     st,
		keys:   keys,
		logger: logger,
		client: &http.Client{Timeout: notifyTimeout},
	}
}

// EnsureKeys возвращает сохранённые VAPID-ключи, а при их отсутствии
// генерирует и сохраняет новую пару. Неполная пара (например, после ручной
// правки базы) тоже заменяется целиком: подписать уведомление половиной ключа
// нельзя. Контакт отправителя фиксирован.
func EnsureKeys(ctx context.Context, st *store.Store) (Keys, error) {
	public, hasPublic, err := st.Setting(ctx, settingVAPIDPublic)
	if err != nil {
		return Keys{}, fmt.Errorf("read vapid public key: %w", err)
	}
	private, hasPrivate, err := st.Setting(ctx, settingVAPIDPrivate)
	if err != nil {
		return Keys{}, fmt.Errorf("read vapid private key: %w", err)
	}
	if hasPublic && hasPrivate && public != "" && private != "" {
		return Keys{Public: public, Private: private, Subject: defaultSubject}, nil
	}

	generatedPrivate, generatedPublic, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return Keys{}, fmt.Errorf("generate vapid keys: %w", err)
	}
	if err := st.SetSetting(ctx, settingVAPIDPublic, generatedPublic); err != nil {
		return Keys{}, fmt.Errorf("save vapid public key: %w", err)
	}
	if err := st.SetSetting(ctx, settingVAPIDPrivate, generatedPrivate); err != nil {
		return Keys{}, fmt.Errorf("save vapid private key: %w", err)
	}

	return Keys{Public: generatedPublic, Private: generatedPrivate, Subject: defaultSubject}, nil
}

// Subscribe сохраняет подписку устройства, заменяя прежнюю с тем же endpoint.
func (s *Service) Subscribe(ctx context.Context, deviceID int64, sub Subscription) error {
	err := s.st.SavePushSubscription(ctx, deviceID, sub.Endpoint, sub.P256dh, sub.Auth)
	if err != nil {
		return fmt.Errorf("save subscription: %w", err)
	}

	return nil
}

// Unsubscribe удаляет подписку по endpoint; отсутствующая ошибкой не считается.
func (s *Service) Unsubscribe(ctx context.Context, endpoint string) error {
	if err := s.st.DeletePushSubscription(ctx, endpoint); err != nil {
		return fmt.Errorf("delete subscription: %w", err)
	}

	return nil
}

// Notify рассылает уведомление всем подпискам. Ошибку возвращает только
// чтение списка: сбой отдельного push-сервиса логируется и не отменяет
// доставку остальным.
func (s *Service) Notify(ctx context.Context, p Payload) error {
	items, err := s.st.PushSubscriptions(ctx)
	if err != nil {
		return fmt.Errorf("list push subscriptions: %w", err)
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("marshal push payload: %w", err)
	}
	for index := range items {
		s.send(ctx, &items[index], body)
	}

	return nil
}

// NotifyAsync ставит рассылку в горутину: завершение скрипта не должно ждать
// push-сервисы. Контекст рассылки ограничен notifyTimeout.
func (s *Service) NotifyAsync(p Payload) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
		defer cancel()
		if err := s.Notify(ctx, p); err != nil {
			s.logger.Warn("async push", "error", err)
		}
	}()
}

// PublicKey отдаёт публичный VAPID-ключ для подписки браузера.
func (s *Service) PublicKey() string {
	return s.keys.Public
}

// send доставляет одно уведомление. Истёкшая подписка (404/410) удаляется:
// push-сервис уже забыл endpoint, хранить его дальше бессмысленно.
func (s *Service) send(ctx context.Context, item *store.PushSubscription, body []byte) {
	response, err := webpush.SendNotificationWithContext(ctx, body, &webpush.Subscription{
		Endpoint: item.Endpoint,
		Keys:     webpush.Keys{P256dh: item.P256dh, Auth: item.Auth},
	}, &webpush.Options{
		HTTPClient:      s.client,
		Subscriber:      s.keys.Subject,
		TTL:             notifyTTL,
		Urgency:         webpush.UrgencyNormal,
		VAPIDPublicKey:  s.keys.Public,
		VAPIDPrivateKey: s.keys.Private,
	})
	if err != nil {
		s.logger.Warn("push send", "endpoint", item.Endpoint, "error", err)

		return
	}
	defer response.Body.Close() //nolint:errcheck // тело ответа только закрывается.
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		s.prune(ctx, item.Endpoint)

		return
	}
	if response.StatusCode >= http.StatusMultipleChoices {
		s.logger.Warn("push rejected", "endpoint", item.Endpoint, "status", response.StatusCode)
	}
}

// prune удаляет подписку, отвергнутую push-сервисом.
func (s *Service) prune(ctx context.Context, endpoint string) {
	if err := s.st.DeletePushSubscription(ctx, endpoint); err != nil {
		s.logger.Warn("prune push subscription", "endpoint", endpoint, "error", err)
	}
}
