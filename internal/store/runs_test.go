package store_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// newRunScript сохраняет включённый скрипт для запусков.
func newRunScript(t *testing.T, st *store.Store, name string) scripts.Script {
	t.Helper()

	created, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: name, Kind: scripts.KindPath, Path: "/home/ilya/scripts/" + name + ".sh", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}

	return created
}

// finishedRun создаёт завершённый запуск с заданным логом и возвращает его ID.
func finishedRun(t *testing.T, st *store.Store, scriptID int64, logPath string) int64 {
	t.Helper()

	id, err := st.StartRun(t.Context(), scriptID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := st.FinishRun(t.Context(), id, &scripts.Run{
		Status: scripts.StatusSuccess, ExitCode: 0, LogPath: logPath,
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}

	return id
}

func TestMarkStaleRuns(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	script := newRunScript(t, st, "stale")

	first, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start first run: %v", err)
	}
	second, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start second run: %v", err)
	}

	changed, err := st.MarkStaleRuns(t.Context())
	if err != nil {
		t.Fatalf("MarkStaleRuns() error = %v", err)
	}
	if changed != 2 {
		t.Fatalf("MarkStaleRuns() = %d, want 2", changed)
	}
	for _, id := range []int64{first, second} {
		run, err := st.GetRun(t.Context(), id)
		if err != nil {
			t.Fatalf("get run %d: %v", id, err)
		}
		if run.Status != scripts.StatusFailed || run.ExitCode != -1 || run.FinishedAt.IsZero() {
			t.Errorf("run %d = %+v, want failed with exit -1 and finish time", id, run)
		}
	}

	again, err := st.MarkStaleRuns(t.Context())
	if err != nil {
		t.Fatalf("second MarkStaleRuns() error = %v", err)
	}
	if again != 0 {
		t.Errorf("second MarkStaleRuns() = %d, want 0", again)
	}
}

func TestPruneRunsPerScript(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	script := newRunScript(t, st, "many")

	ids := make([]int64, 0, 60)
	paths := make([]string, 0, 60)
	for index := range 60 {
		path := fmt.Sprintf("/logs/run-%d.log", index)
		paths = append(paths, path)
		ids = append(ids, finishedRun(t, st, script.ID, path))
	}

	removed, err := st.PruneRuns(t.Context(), 50, 200)
	if err != nil {
		t.Fatalf("PruneRuns() error = %v", err)
	}
	if len(removed) != 10 {
		t.Fatalf("PruneRuns() removed %d logs, want 10", len(removed))
	}
	want := slices.Clone(paths[:10])
	slices.Sort(removed)
	slices.Sort(want)
	if !slices.Equal(removed, want) {
		t.Errorf("PruneRuns() logs = %q, want the 10 oldest", removed)
	}

	runs, err := st.ListRuns(t.Context(), script.ID, 200)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 50 {
		t.Fatalf("runs left = %d, want 50", len(runs))
	}
	if runs[0].ID != ids[59] || runs[len(runs)-1].ID != ids[10] {
		t.Errorf("runs bounds = %d..%d, want newest %d and oldest kept %d",
			runs[0].ID, runs[len(runs)-1].ID, ids[59], ids[10])
	}
}

func TestPruneRunsTotal(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	ids := make([]int64, 0, 225)
	for scriptIndex := range 5 {
		script := newRunScript(t, st, fmt.Sprintf("script-%d", scriptIndex))
		for index := range 45 {
			path := fmt.Sprintf("/logs/s%d-%d.log", scriptIndex, index)
			ids = append(ids, finishedRun(t, st, script.ID, path))
		}
	}

	removed, err := st.PruneRuns(t.Context(), 50, 200)
	if err != nil {
		t.Fatalf("PruneRuns() error = %v", err)
	}
	if len(removed) != 25 {
		t.Fatalf("PruneRuns() removed %d logs, want 25", len(removed))
	}

	runs, err := st.ListRuns(t.Context(), 0, 200)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 200 {
		t.Fatalf("runs left = %d, want 200", len(runs))
	}
	if runs[0].ID != ids[len(ids)-1] || runs[len(runs)-1].ID != ids[25] {
		t.Errorf("runs bounds = %d..%d, want %d..%d",
			runs[0].ID, runs[len(runs)-1].ID, ids[len(ids)-1], ids[25])
	}
}

func TestPruneRunsRejectsBadLimits(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	if _, err := st.PruneRuns(t.Context(), 0, 200); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("PruneRuns(0, 200) error = %v, want errs.ErrInvalid", err)
	}
	if _, err := st.PruneRuns(t.Context(), 50, 0); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("PruneRuns(50, 0) error = %v, want errs.ErrInvalid", err)
	}
}

func TestPruneRunsKeepsRunning(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	script := newRunScript(t, st, "active")

	paths := make([]string, 0, 3)
	for index := range 3 {
		path := fmt.Sprintf("/logs/done-%d.log", index)
		paths = append(paths, path)
		finishedRun(t, st, script.ID, path)
	}
	running, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start running run: %v", err)
	}

	removed, err := st.PruneRuns(t.Context(), 1, 1)
	if err != nil {
		t.Fatalf("PruneRuns() error = %v", err)
	}
	if len(removed) != 3 {
		t.Fatalf("PruneRuns() removed %d logs, want 3 finished ones", len(removed))
	}
	run, err := st.GetRun(t.Context(), running)
	if err != nil {
		t.Fatalf("pruned a running run: %v", err)
	}
	if run.Status != scripts.StatusRunning {
		t.Errorf("running run status = %q, want running", run.Status)
	}
}

func TestRunLogPathPersistsBeforeFinish(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	script := newRunScript(t, st, "log-path")

	id, err := st.StartRun(t.Context(), script.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	const path = "/var/lib/bellhop/runs/run-1-2.log"
	if err := st.SetRunLogPath(t.Context(), id, path); err != nil {
		t.Fatalf("SetRunLogPath() error = %v", err)
	}
	run, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatalf("get running run: %v", err)
	}
	if run.LogPath != path {
		t.Fatalf("log path during run = %q, want %q", run.LogPath, path)
	}

	// Паника до открытия файла: FinishRun без LogPath не должен затирать путь.
	if err := st.FinishRun(t.Context(), id, &scripts.Run{
		Status: scripts.StatusFailed, ExitCode: -1,
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}
	run, err = st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatalf("get finished run: %v", err)
	}
	if run.LogPath != path {
		t.Errorf("log path after finish = %q, want %q", run.LogPath, path)
	}

	if err := st.SetRunLogPath(t.Context(), id, ""); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("SetRunLogPath(empty) error = %v, want ErrInvalid", err)
	}
}

// TestSetRunLogPathMissingRun проверяет, что сохранение пути лога
// несуществующего запуска возвращает ErrNotFound, а не тихий no-op.
func TestSetRunLogPathMissingRun(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	if err := st.SetRunLogPath(t.Context(), 9999, "/logs/ghost.log"); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("SetRunLogPath(missing) error = %v, want ErrNotFound", err)
	}
}
