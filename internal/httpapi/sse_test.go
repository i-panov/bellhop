package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bellhop/internal/metrics"
	"bellhop/internal/scripts"
)

// receive ждёт одно событие из канала и падает по таймауту.
func receive(t *testing.T, ch <-chan Event) Event {
	t.Helper()

	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event channel closed")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for event")
		return Event{}
	}
}

// readBlock читает строки SSE-кадра до пустой строки-разделителя.
func readBlock(t *testing.T, scanner *bufio.Scanner) []string {
	t.Helper()

	var lines []string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			return lines
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	t.Fatal("stream ended before the end of the event block")

	return nil
}

func TestBrokerFanout(t *testing.T) {
	t.Parallel()

	br := NewBroker()
	first, unsubFirst := br.Subscribe()
	second, unsubSecond := br.Subscribe()
	t.Cleanup(unsubSecond)

	br.Publish(Event{Name: "run", Data: map[string]int{"id": 7}})

	for _, sub := range []struct {
		name string
		ch   <-chan Event
	}{{"first", first}, {"second", second}} {
		if ev := receive(t, sub.ch); ev.Name != "run" {
			t.Errorf("%s: event name = %q, want run", sub.name, ev.Name)
		}
	}

	unsubFirst()
	if _, ok := <-first; ok {
		t.Error("first channel is open after unsubscribe")
	}

	// Публикация после отписки не должна паниковать и должна дойти до второго.
	br.Publish(Event{Name: "after"})
	if ev := receive(t, second); ev.Name != "after" {
		t.Errorf("second: event name = %q, want after", ev.Name)
	}
}

func TestBrokerTopicsDoNotCrossDeliver(t *testing.T) {
	t.Parallel()

	br := NewBroker()
	first, unsubFirst := br.SubscribeTopic("run:1")
	t.Cleanup(unsubFirst)
	second, unsubSecond := br.SubscribeTopic("run:2")
	t.Cleanup(unsubSecond)
	global, unsubGlobal := br.Subscribe()
	t.Cleanup(unsubGlobal)

	br.PublishTopic("run:1", Event{Name: "line", Data: "one"})
	if ev := receive(t, first); ev.Name != "line" {
		t.Errorf("first topic event = %q, want line", ev.Name)
	}
	select {
	case ev := <-second:
		t.Fatalf("second topic received %+v, want nothing", ev)
	case ev := <-global:
		t.Fatalf("global stream received %+v, want nothing", ev)
	default:
	}

	br.Publish(Event{Name: "metrics"})
	if ev := receive(t, global); ev.Name != "metrics" {
		t.Errorf("global event = %q, want metrics", ev.Name)
	}
	select {
	case ev := <-first:
		t.Fatalf("topic received global event %+v", ev)
	default:
	}

	unsubFirst()
	br.mu.Lock()
	_, kept := br.topics["run:1"]
	br.mu.Unlock()
	if kept {
		t.Error("empty topic is still kept in the broker")
	}
}

func TestBrokerDropsSlowSubscriber(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	br := newBroker(slog.New(slog.NewTextHandler(&logs, nil)))
	ch, unsub := br.Subscribe()
	t.Cleanup(unsub)

	published := make(chan struct{})
	go func() {
		defer close(published)
		for i := range brokerBuffer + 1 {
			br.Publish(Event{Name: "tick", Data: i})
		}
	}()

	select {
	case <-published:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a slow subscriber")
	}

	if got := br.Dropped(); got != 1 {
		t.Errorf("Dropped() = %d, want 1", got)
	}
	if n := strings.Count(logs.String(), "sse subscriber overflow"); n != 1 {
		t.Errorf("overflow warnings = %d, want 1 (log on first drop only)", n)
	}

	received := 0
	for {
		select {
		case <-ch:
			received++
		default:
			if received != brokerBuffer {
				t.Fatalf("received %d events, want %d", received, brokerBuffer)
			}
			return
		}
	}
}

func TestPublishRejectsNewlineName(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	br := newBroker(slog.New(slog.NewTextHandler(&logs, nil)))
	ch, unsub := br.Subscribe()
	t.Cleanup(unsub)

	br.Publish(Event{Name: "bad\nevent"})

	select {
	case ev := <-ch:
		t.Fatalf("received %+v, want the event to be skipped", ev)
	default:
	}
	if got := br.Dropped(); got != 0 {
		t.Errorf("Dropped() = %d, want 0", got)
	}
	if !strings.Contains(logs.String(), "sse event rejected") {
		t.Errorf("missing rejection log: %q", logs.String())
	}
}

func TestPublishRejectsNewlineID(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	br := newBroker(slog.New(slog.NewTextHandler(&logs, nil)))
	ch, unsub := br.Subscribe()
	t.Cleanup(unsub)

	br.Publish(Event{ID: "7\r", Name: "run"})

	select {
	case ev := <-ch:
		t.Fatalf("received %+v, want the event to be skipped", ev)
	default:
	}
	if !strings.Contains(logs.String(), "sse event rejected") {
		t.Errorf("missing rejection log: %q", logs.String())
	}
}

func TestSSEWritesEventAndCloses(t *testing.T) {
	t.Parallel()

	srv := New(withScriptDeps(t, Deps{
		Version: "test",
		Broker:  NewBroker(),
		Metrics: metrics.NewSampler(),
		Rollups: &fakeHistory{},
		Auth:    stubAuth{},
	}))
	done := make(chan struct{})

	srv.mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		ch, unsub := srv.deps.Broker.Subscribe()
		defer unsub()
		srv.serveSSE(w, r, ch)
		close(done)
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if conn := resp.Header.Get("Connection"); conn != "" {
		t.Errorf("Connection = %q, want it unset (hop-by-hop header)", conn)
	}
	if id := resp.Header.Get("X-Request-ID"); len(id) != 8 {
		t.Errorf("X-Request-Id = %q, want 8 hex chars", id)
	}

	scanner := bufio.NewScanner(resp.Body)
	if got := readBlock(t, scanner); !slices.Equal(got, []string{"retry: 3000", ": connected"}) {
		t.Fatalf("prelude = %q, want retry/connected", got)
	}

	srv.deps.Broker.Publish(Event{ID: "7", Name: "greet", Data: map[string]string{"msg": "hi"}})

	want := []string{"event: greet", "id: 7", `data: {"msg":"hi"}`}
	if got := readBlock(t, scanner); !slices.Equal(got, want) {
		t.Fatalf("stream = %q, want %q", got, want)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("serveSSE did not return after request cancel")
	}
}

func TestUnsubscribeIsIdempotent(t *testing.T) {
	t.Parallel()

	br := NewBroker()
	_, unsub := br.Subscribe()

	unsub()
	unsub()

	// Публикация после отписки не должна паниковать.
	br.Publish(Event{Name: "after"})
}

// TestTruncateSSELineCapsThickLine проверяет, что толстая SSE-строка режется
// до капа с маркером, а короткая проходит как есть.
func TestTruncateSSELineCapsThickLine(t *testing.T) {
	t.Parallel()

	thick := strings.Repeat("я", 1<<20)
	got := truncateSSELine(thick)
	if !strings.HasSuffix(got, sseLineTruncatedSuffix) {
		t.Fatalf("truncated line has no marker: %d bytes", len(got))
	}
	if len(got) > sseMaxLineBytes+len(sseLineTruncatedSuffix) {
		t.Fatalf("truncated line = %d bytes, want <= %d", len(got), sseMaxLineBytes+len(sseLineTruncatedSuffix))
	}
	if short := "ok"; truncateSSELine(short) != short {
		t.Errorf("short line = %q, want unchanged", truncateSSELine(short))
	}
}

// TestDockerLogEventsTruncatesThickLine проверяет, что живой docker-поток
// режет толстую строку для SSE.
func TestDockerLogEventsTruncatesThickLine(t *testing.T) {
	t.Parallel()

	// Строка толще SSE-капа (64 КиБ), но короче предела сканера docker-потока
	// (1 МиБ): проверяется именно SSE-обрезка, а не лимит чтения.
	thick := strings.Repeat("x", 256<<10)
	reader := io.NopCloser(strings.NewReader(thick + "\n"))
	srv := &Server{deps: Deps{Logger: slog.Default()}}
	events := srv.dockerLogEvents(t.Context(), "c1", reader)
	ev := receive(t, events)
	line, ok := ev.Data.(lineBody)
	if !ok {
		t.Fatalf("event data = %T, want lineBody", ev.Data)
	}
	if !strings.HasSuffix(line.Line, sseLineTruncatedSuffix) {
		t.Fatalf("docker SSE line has no marker: %d bytes", len(line.Line))
	}
	if len(line.Line) > sseMaxLineBytes+len(sseLineTruncatedSuffix) {
		t.Fatalf("docker SSE line = %d bytes, want <= %d", len(line.Line), sseMaxLineBytes+len(sseLineTruncatedSuffix))
	}
}

// TestReplayRunTruncatesSSEKeepsFile проверяет, что повтор завершённого
// запуска режет толстую строку в SSE-представлении, а файл лога остаётся цел.
func TestReplayRunTruncatesSSEKeepsFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	thick := strings.Repeat("z", 1<<20)
	path := filepath.Join(dir, "run.log")
	if err := os.WriteFile(path, []byte(thick+"\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	run := scripts.Run{LogPath: path, Status: scripts.StatusSuccess, ExitCode: 0}
	var lines []string
	for ev := range replayRun(run, dir, 10<<20) {
		if ev.Name == eventLine {
			body, ok := ev.Data.(lineBody)
			if !ok {
				t.Fatalf("event data = %T, want lineBody", ev.Data)
			}
			lines = append(lines, body.Line)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("replay lines = %d, want 1", len(lines))
	}
	if !strings.HasSuffix(lines[0], sseLineTruncatedSuffix) {
		t.Fatalf("replay SSE line has no marker: %d bytes", len(lines[0]))
	}
	if len(lines[0]) > sseMaxLineBytes+len(sseLineTruncatedSuffix) {
		t.Fatalf("replay SSE line = %d bytes, want <= %d", len(lines[0]), sseMaxLineBytes+len(sseLineTruncatedSuffix))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if len(data) != 1<<20+1 {
		t.Fatalf("log file = %d bytes, want %d (file must stay intact)", len(data), 1<<20+1)
	}
}
