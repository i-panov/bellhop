package httpapi

import (
	"context"
	"testing"
	"time"

	"bellhop/internal/push"
	"bellhop/internal/scripts"
)

// panicPusher роняет NotifyAsync: имитирует панику в notify-пути executeRun,
// уже после публикации итога запуска.
type panicPusher struct{}

// PublicKey возвращает пустой ключ: рассылке он не нужен.
func (panicPusher) PublicKey() string { return "" }

// Subscribe игнорирует подписку: тесту нужна только паника NotifyAsync.
func (panicPusher) Subscribe(context.Context, int64, push.Subscription) error { return nil }

// Unsubscribe игнорирует отписку: тесту нужна только паника NotifyAsync.
func (panicPusher) Unsubscribe(context.Context, string) error { return nil }

// NotifyAsync паникует вместо постановки в очередь.
func (panicPusher) NotifyAsync(push.Payload) { panic("fake push panic") }

// TestExecuteRunPanickingNotifierPublishesDoneOnce проверяет, что паника в
// notifyRunFinished не дублирует done и повторный FinishRun: итог публикуется
// ровно один раз, запись остаётся успешной, а запуск снимается с регистрации.
func TestExecuteRunPanickingNotifierPublishesDoneOnce(t *testing.T) {
	t.Parallel()

	srv, st, broker := newScriptServer(t, &fakeExecutor{})
	srv.deps.Push = panicPusher{}
	created, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "NotifyPanic", Kind: scripts.KindPath, Path: writeScriptFile(t, srv.deps.Registry.Dir(), "notify.sh"),
		Enabled: true, Notify: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	runID := runScript(t, srv, created.ID)
	events, unsubscribe := broker.SubscribeTopic(runTopic(runID))
	t.Cleanup(unsubscribe)

	first := receive(t, events)
	if first.Name != eventDone {
		t.Fatalf("event = %+v, want done", first)
	}
	payload, ok := first.Data.(doneBody)
	if !ok {
		t.Fatalf("done data = %T, want doneBody", first.Data)
	}
	if payload.Status != scripts.StatusSuccess || payload.ExitCode != 0 {
		t.Errorf("done = %+v, want success/0", payload)
	}
	// Повторный done при задвоенной финализации приходит сразу же в той же
	// горутине: тишина 300 мс означает ровно одну публикацию.
	quiet := time.NewTimer(300 * time.Millisecond)
	defer quiet.Stop()
	select {
	case extra := <-events:
		t.Errorf("extra event = %+v, want exactly one done", extra)
	case <-quiet.C:
	}
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusSuccess {
		t.Errorf("stored run status = %q, want success", run.Status)
	}
	waitRunFree(t, srv, created.ID)
}

// TestExecuteRunPanickingExecutorPublishesSingleFailedDone проверяет панику
// исполнителя до финализации: ровно один done failed/-1, терминальная запись
// в базе и тишина без дубля.
func TestExecuteRunPanickingExecutorPublishesSingleFailedDone(t *testing.T) {
	t.Parallel()

	srv, st, broker := newScriptServer(t, &fakeExecutor{panics: true})
	script := seedScript(t, srv, st, "PanicEarly")
	runID := runScript(t, srv, script.ID)
	events, unsubscribe := broker.SubscribeTopic(runTopic(runID))
	t.Cleanup(unsubscribe)

	first := receive(t, events)
	if first.Name != eventDone {
		t.Fatalf("event = %+v, want done", first)
	}
	payload, ok := first.Data.(doneBody)
	if !ok {
		t.Fatalf("done data = %T, want doneBody", first.Data)
	}
	if payload.Status != scripts.StatusFailed || payload.ExitCode != -1 {
		t.Errorf("done = %+v, want failed/-1", payload)
	}
	// Дубль при задвоенной финализации приходит сразу же в той же горутине:
	// тишина 300 мс означает ровно одну публикацию.
	quiet := time.NewTimer(300 * time.Millisecond)
	defer quiet.Stop()
	select {
	case extra := <-events:
		t.Errorf("extra event = %+v, want exactly one done", extra)
	case <-quiet.C:
	}
	if run := waitRunTerminal(t, st, runID); run.Status != scripts.StatusFailed || run.ExitCode != -1 {
		t.Errorf("stored run = %+v, want failed/-1", run)
	}
	waitRunFree(t, srv, script.ID)
}
