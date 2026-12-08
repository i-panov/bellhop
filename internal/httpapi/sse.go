package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Event — сообщение SSE. ID попадает в поле id кадра (если не пуст), а Name
// не должен содержать переводов строк: такие события брокер отбрасывает.
// ID проверяется так же: перевод строки в нём сломал бы кадр.
//
// Контракт потока запуска: line — потерянные события допустимы (буфер
// подписчика ограничен), done — авторитетен и доставляется в обход брокера
// по каналу завершения запуска (см. internal/httpapi/scripts.go).
type Event struct {
	ID   string
	Name string
	Data any
}

// Broker раздаёт события подписчикам SSE по принципу live-only: без повторов
// и догоняющей доставки. Replay/catch-up — забота владельца потока: журналы
// запусков ведут собственное кольцо и не полагаются на брокер. Доставка
// подписчику не гарантирована: переполненный буфер теряет событие, поэтому
// авторитетные итоги не должны оставаться только в брокере.
//
// События адресуются либо всем подписчикам сразу (Subscribe/Publish), либо
// одной теме (SubscribeTopic/PublishTopic): поток запуска не должен видеть
// вывод чужих запусков.
//
// Инвариант блокировки: публикация отправляет в каналы только под RLock и
// никогда не копирует набор подписчиков, чтобы отправить после разблокировки.
// Поэтому отписка (Lock + close) не может закрыть канал под отправкой.
type Broker struct {
	mu      sync.RWMutex
	subs    map[*subscription]struct{}
	topics  map[string]map[*subscription]struct{}
	dropped atomic.Uint64
	logger  *slog.Logger
}

// subscription — состояние одного подписчика.
type subscription struct {
	ch     chan Event
	warned atomic.Bool
}

// brokerBuffer — размер буфера подписчика. Переполненный буфер теряет
// события: медленный клиент не должен блокировать публикацию.
const brokerBuffer = 64

// sseMaxLineBytes — предел SSE-представления одной строки вывода в байтах:
// медленный подписчик живого запуска держит до brokerBuffer строк, и без капа
// 64 строки по 8 МиБ занимали бы ~512 МиБ. Файловые логи не режутся — режется
// только SSE-представление в месте публикации line-событий.
const sseMaxLineBytes = 64 << 10

// sseLineTruncatedSuffix — маркер обрезки SSE-строки: совпадает с маркером
// раннера для строк длиннее 8 МиБ, чтобы клиенты видели единый формат.
const sseLineTruncatedSuffix = "… (truncated)"

// truncateSSELine режет SSE-представление строки до sseMaxLineBytes, не
// разрывая многобайтовые символы, и дописывает маркер обрезки.
func truncateSSELine(line string) string {
	if len(line) <= sseMaxLineBytes {
		return line
	}
	cut := line[:sseMaxLineBytes]
	for !utf8.ValidString(cut) && cut != "" {
		cut = cut[:len(cut)-1]
	}

	return cut + sseLineTruncatedSuffix
}

// sseHeartbeat — период keep-alive комментария, чтобы прокси не рвали поток.
const sseHeartbeat = 15 * time.Second

// NewBroker создаёт пустой брокер. Предупреждения (переполнение буфера,
// отброшенные события) пишутся в slog.Default().
func NewBroker() *Broker {
	return newBroker(slog.Default())
}

func newBroker(logger *slog.Logger) *Broker {
	return &Broker{
		subs:   make(map[*subscription]struct{}),
		topics: make(map[string]map[*subscription]struct{}),
		logger: logger,
	}
}

// Subscribe возвращает канал событий и функцию отписки.
// Отписка удаляет подписчика и закрывает его канал; повторный вызов
// безопасен и ничего не делает.
func (br *Broker) Subscribe() (<-chan Event, func()) {
	sub := &subscription{ch: make(chan Event, brokerBuffer)}
	br.mu.Lock()
	br.subs[sub] = struct{}{}
	br.mu.Unlock()

	var once sync.Once

	return sub.ch, func() {
		once.Do(func() {
			br.mu.Lock()
			delete(br.subs, sub)
			br.mu.Unlock()
			close(sub.ch)
		})
	}
}

// SubscribeTopic подписывает на события одной темы. Отписка удаляет
// подписчика и закрывает его канал; повторный вызов безопасен.
func (br *Broker) SubscribeTopic(topic string) (<-chan Event, func()) {
	sub := &subscription{ch: make(chan Event, brokerBuffer)}
	br.mu.Lock()
	subs, found := br.topics[topic]
	if !found {
		subs = make(map[*subscription]struct{})
		br.topics[topic] = subs
	}
	subs[sub] = struct{}{}
	br.mu.Unlock()

	var once sync.Once

	return sub.ch, func() {
		once.Do(func() {
			br.mu.Lock()
			if current, ok := br.topics[topic]; ok {
				delete(current, sub)
				if len(current) == 0 {
					delete(br.topics, topic)
				}
			}
			br.mu.Unlock()
			close(sub.ch)
		})
	}
}

// Publish рассылает событие всем подписчикам; медленные подписчики теряют
// сообщение, а не блокируют публикацию. Событие с переводом строки в имени
// или ID отбрасывается, чтобы не сломать SSE-кадр.
func (br *Broker) Publish(ev Event) {
	if !br.accept(ev) {
		return
	}
	br.mu.RLock()
	defer br.mu.RUnlock()

	for sub := range br.subs {
		br.deliver(sub, ev)
	}
}

// PublishTopic рассылает событие только подписчикам темы.
func (br *Broker) PublishTopic(topic string, ev Event) {
	if !br.accept(ev) {
		return
	}
	br.mu.RLock()
	defer br.mu.RUnlock()

	for sub := range br.topics[topic] {
		br.deliver(sub, ev)
	}
}

// Dropped возвращает число событий, потерянных из-за переполнения буферов.
func (br *Broker) Dropped() uint64 {
	return br.dropped.Load()
}

// deliver кладёт событие в буфер подписчика или считает его потерянным.
func (br *Broker) deliver(sub *subscription, ev Event) {
	select {
	case sub.ch <- ev:
	default:
		br.dropped.Add(1)
		if sub.warned.CompareAndSwap(false, true) {
			br.logger.Warn("sse subscriber overflow", "buffer", brokerBuffer)
		}
	}
}

// accept отбрасывает событие, кадр которого сломался бы переводом строки.
func (br *Broker) accept(ev Event) bool {
	if strings.ContainsAny(ev.Name, "\r\n") || strings.ContainsAny(ev.ID, "\r\n") {
		br.logger.Warn("sse event rejected", "event", ev.Name)
		return false
	}
	return true
}

// serveSSE отдаёт подписчику поток событий до отмены запроса или закрытия
// канала. Ошибки записи означают, что клиент отключился.
func (srv *Server) serveSSE(w http.ResponseWriter, r *http.Request, ch <-chan Event) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	// Пробный flush до неявного статуса 200: если поток не поддерживается,
	// успеваем ответить JSON-конвертом no_flusher.
	if err := rc.Flush(); err != nil {
		if errors.Is(err, http.ErrNotSupported) {
			srv.writeError(w, http.StatusInternalServerError, "no_flusher", "streaming unsupported")
			return
		}
		srv.deps.Logger.Warn("sse flush", "error", err)
		return
	}
	if _, err := io.WriteString(w, "retry: 3000\n: connected\n\n"); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}

	heartbeat := time.NewTicker(sseHeartbeat)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			// Отозванное устройство не должно получать данные до перезапуска
			// сервиса: поток проверяет сессию на каждом heartbeat.
			if !srv.sessionAlive(r) {
				return
			}
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := srv.writeSSEEvent(w, rc, ev); err != nil {
				return
			}
		}
	}
}

// writeSSEEvent пишет один кадр; ошибка означает, что клиент отключился.
func (srv *Server) writeSSEEvent(w io.Writer, rc *http.ResponseController, ev Event) error {
	payload, err := json.Marshal(ev.Data)
	if err != nil {
		srv.deps.Logger.Warn("sse marshal", "event", ev.Name, "error", err)
		return nil
	}
	frame := "event: " + ev.Name + "\n"
	if ev.ID != "" {
		frame += "id: " + ev.ID + "\n"
	}
	frame += "data: " + string(payload) + "\n\n"
	if _, err := io.WriteString(w, frame); err != nil {
		return fmt.Errorf("write sse event: %w", err)
	}
	if err := rc.Flush(); err != nil {
		return fmt.Errorf("flush sse event: %w", err)
	}

	return nil
}
