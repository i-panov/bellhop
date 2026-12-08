// Package push отправляет WebPush-уведомления подписанным устройствам.
//
// VAPID-ключи лежат в таблице settings обычным текстом: файл базы создаётся
// с правами 0600 в каталоге данных 0700, поэтому отдельного шифрования нет.
// Смена пары ключей делает прежние подписки браузеров недействительными.
package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	neturl "net/url"
	"slices"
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
	// AllowPrivateEndpoints разрешает приватные/loopback-адреса endpoint'ов.
	// По умолчанию запрещены (защита от SSRF через подмену DNS). Включать
	// только в тестах с локальным httptest-сервером.
	AllowPrivateEndpoints bool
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

	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || transport == nil {
		transport = &http.Transport{}
	}
	transport = transport.Clone()
	// Прокси обошёл бы проверку endpoint: dialContext увидел бы адрес
	// прокси, а не push-сервиса. Деплои с egress-прокси это не поддерживают:
	// прямой выход в интернет обязателен (см. README).
	transport.Proxy = nil
	svc := &Service{st: st, keys: keys, logger: logger}
	transport.DialContext = svc.dialContext
	svc.client = &http.Client{
		Timeout: notifyTimeout,
		// Не следуем редиректам: иначе endpoint-фильтр обходится.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     transport,
	}

	return svc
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
	// Смена VAPID-пары делает старые подписки недействительными.
	if err := st.DeleteAllPushSubscriptions(ctx); err != nil {
		return Keys{}, fmt.Errorf("clear push subscriptions: %w", err)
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

// NotifyAsync рассылает уведомление в отдельной горутине и возвращается
// сразу: завершение скрипта не ждёт push-сервисы. Контекст рассылки
// ограничен notifyTimeout.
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

// dialContext резолвит адрес и дозванивает именно проверенный IP, чтобы
// DNS-rebinding не обходил проверку. Приватные/loopback-IP отвергаются,
// кроме явно разрешённых для тестов (AllowPrivateEndpoints).
func (s *Service) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}

	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		ips, err = net.DefaultResolver.LookupIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, errNoPushAddress
	}
	if !s.AllowPrivateEndpoints && slices.ContainsFunc(ips, isPrivateIP) {
		return nil, errPushPrivate
	}

	dialer := &net.Dialer{Timeout: notifyTimeout}
	var lastErr error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}

	return nil, lastErr
}

var (
	errPushPrivate   = errors.New("push endpoint resolves to a private address")
	errNoPushAddress = errors.New("no addresses for host")
)

// isPrivateIP сообщает, что адрес недоступен для внешнего push-сервиса.
func isPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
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
		s.logger.Warn("push send", "endpoint_host", endpointHost(item.Endpoint), "error", err)

		return
	}
	defer response.Body.Close() //nolint:errcheck // тело ответа только закрывается.
	switch response.StatusCode {
	case http.StatusNotFound, http.StatusGone:
		s.prune(ctx, item.Endpoint)
	default:
		if response.StatusCode >= http.StatusMultipleChoices {
			s.logger.Warn("push rejected", "endpoint_host", endpointHost(item.Endpoint), "status", response.StatusCode)
		}
	}
}

// endpointHost возвращает только host endpoint для логов: полный URL —
// capability-секрет push-сервиса.
func endpointHost(endpoint string) string {
	parsed, err := neturl.Parse(endpoint)
	if err != nil {
		return "unknown"
	}

	return parsed.Hostname()
}

// prune удаляет подписку, отвергнутую push-сервисом.
func (s *Service) prune(ctx context.Context, endpoint string) {
	if err := s.st.DeletePushSubscription(ctx, endpoint); err != nil {
		s.logger.Warn("prune push subscription", "endpoint_host", endpointHost(endpoint), "error", err)
	}
}
