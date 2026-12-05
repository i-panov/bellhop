package store_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

func TestCreateAndListScripts(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	created, err := s.CreateScript(ctx, &scripts.Script{
		Name: "Бэкап", Kind: scripts.KindPath, Path: "/home/ilya/scripts/backup.sh",
		TimeoutSec: 600, Enabled: true, Group: "дом",
	})
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	if created.ID == 0 {
		t.Fatal("CreateScript() returned zero ID")
	}

	list, err := s.ListScripts(ctx)
	if err != nil {
		t.Fatalf("ListScripts() error = %v", err)
	}
	if len(list) != 1 || list[0].Name != "Бэкап" {
		t.Fatalf("ListScripts() = %+v", list)
	}
}

// newTestScript возвращает запись скрипта со всеми полями, отличными от
// нулевых значений, чтобы проверить круговой обход схемы.
func newTestScript(name string) *scripts.Script {
	return &scripts.Script{
		Name:           name,
		Description:    "Описание " + name,
		Kind:           scripts.KindInline,
		Path:           "/home/ilya/scripts/" + name + ".sh",
		Inline:         "make deploy",
		Args:           []string{"--force", "prod"},
		TimeoutSec:     90,
		RequireConfirm: true,
		Dangerous:      true,
		Notify:         true,
		Group:          "дом",
		Enabled:        false,
	}
}

func TestCreateScriptRoundTrip(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	input := newTestScript("deploy")
	created, err := s.CreateScript(ctx, input)
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	if created.ID == 0 {
		t.Fatal("CreateScript() ID = 0, want positive")
	}
	if created.CreatedAt.IsZero() {
		t.Fatal("CreateScript() CreatedAt is zero")
	}

	got, err := s.GetScript(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetScript(%d) error = %v", created.ID, err)
	}

	if got.ID != created.ID {
		t.Errorf("ID = %d, want %d", got.ID, created.ID)
	}
	if got.Name != input.Name {
		t.Errorf("Name = %q, want %q", got.Name, input.Name)
	}
	if got.Description != input.Description {
		t.Errorf("Description = %q, want %q", got.Description, input.Description)
	}
	if got.Kind != input.Kind {
		t.Errorf("Kind = %q, want %q", got.Kind, input.Kind)
	}
	if got.Path != input.Path {
		t.Errorf("Path = %q, want %q", got.Path, input.Path)
	}
	if got.Inline != input.Inline {
		t.Errorf("Inline = %q, want %q", got.Inline, input.Inline)
	}
	if !slices.Equal(got.Args, input.Args) {
		t.Errorf("Args = %v, want %v", got.Args, input.Args)
	}
	if got.TimeoutSec != input.TimeoutSec {
		t.Errorf("TimeoutSec = %d, want %d", got.TimeoutSec, input.TimeoutSec)
	}
	if !got.RequireConfirm || !got.Dangerous || !got.Notify {
		t.Errorf("flags = confirm:%t dangerous:%t notify:%t, want all true",
			got.RequireConfirm, got.Dangerous, got.Notify)
	}
	if got.Group != input.Group {
		t.Errorf("Group = %q, want %q", got.Group, input.Group)
	}
	if got.Enabled {
		t.Error("Enabled = true, want false")
	}
	if !got.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, created.CreatedAt)
	}
}

func TestCreateScriptNilArgs(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	created, err := s.CreateScript(ctx, &scripts.Script{Name: "no args", Kind: scripts.KindInline})
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	if created.Args == nil {
		t.Fatal("CreateScript() Args = nil, want empty slice")
	}

	got, err := s.GetScript(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetScript() error = %v", err)
	}
	if got.Args == nil {
		t.Fatal("GetScript() Args = nil, want empty slice")
	}
	if len(got.Args) != 0 {
		t.Fatalf("GetScript() Args = %v, want empty", got.Args)
	}
}

func TestCreateScriptCopiesArgs(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	input := newTestScript("aliasing")
	created, err := s.CreateScript(ctx, input)
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}

	input.Args[0] = "--mutated"

	if got := created.Args[0]; got != "--force" {
		t.Errorf("created.Args[0] = %q, want %q: returned record must own its Args", got, "--force")
	}
}

func TestListScriptsEmpty(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	list, err := s.ListScripts(context.Background())
	if err != nil {
		t.Fatalf("ListScripts() error = %v", err)
	}
	if list == nil {
		t.Fatal("ListScripts() = nil, want empty slice")
	}
	if len(list) != 0 {
		t.Fatalf("ListScripts() = %v, want empty", list)
	}
}

func TestListScriptsOrder(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	first, err := s.CreateScript(ctx, newTestScript("first"))
	if err != nil {
		t.Fatalf("CreateScript(first) error = %v", err)
	}
	second, err := s.CreateScript(ctx, newTestScript("second"))
	if err != nil {
		t.Fatalf("CreateScript(second) error = %v", err)
	}

	list, err := s.ListScripts(ctx)
	if err != nil {
		t.Fatalf("ListScripts() error = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListScripts() len = %d, want 2", len(list))
	}
	if list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("ListScripts() IDs = [%d %d], want [%d %d]",
			list[0].ID, list[1].ID, first.ID, second.ID)
	}
}

func TestGetScriptNotFound(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	_, err := s.GetScript(context.Background(), 4242)
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("GetScript() error = %v, want errors.Is(_, ErrNotFound)", err)
	}
}

func TestDeleteScript(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	kept, err := s.CreateScript(ctx, newTestScript("kept"))
	if err != nil {
		t.Fatalf("CreateScript(kept) error = %v", err)
	}
	removed, err := s.CreateScript(ctx, newTestScript("removed"))
	if err != nil {
		t.Fatalf("CreateScript(removed) error = %v", err)
	}

	if err := s.DeleteScript(ctx, removed.ID); err != nil {
		t.Fatalf("DeleteScript(%d) error = %v", removed.ID, err)
	}

	list, err := s.ListScripts(ctx)
	if err != nil {
		t.Fatalf("ListScripts() error = %v", err)
	}
	if len(list) != 1 || list[0].ID != kept.ID {
		t.Fatalf("ListScripts() = %+v, want only ID %d", list, kept.ID)
	}

	if err := s.DeleteScript(ctx, removed.ID); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("DeleteScript(again) error = %v, want errors.Is(_, ErrNotFound)", err)
	}
}

func TestDeleteScriptCascadesRuns(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("cascade"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	runID, err := s.StartRun(ctx, script.ID, "phone", "192.168.1.10")
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}

	if err := s.DeleteScript(ctx, script.ID); err != nil {
		t.Fatalf("DeleteScript() error = %v", err)
	}

	if _, err := s.GetRun(ctx, runID); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("GetRun() error = %v, want errors.Is(_, ErrNotFound)", err)
	}
}

func TestStartRunUnknownScript(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	_, err := s.StartRun(context.Background(), 9999, "", "")
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("StartRun(unknown script) error = %v, want errors.Is(_, ErrNotFound)", err)
	}
}

func TestRunLifecycle(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("backup"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}

	before := time.Now().Add(-time.Second)
	runID, err := s.StartRun(ctx, script.ID, "phone", "192.168.1.10")
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	if runID == 0 {
		t.Fatal("StartRun() ID = 0, want positive")
	}

	running, err := s.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if running.ScriptID != script.ID {
		t.Errorf("ScriptID = %d, want %d", running.ScriptID, script.ID)
	}
	if running.Status != scripts.StatusRunning {
		t.Errorf("Status = %q, want %q", running.Status, scripts.StatusRunning)
	}
	if running.Device != "phone" || running.IP != "192.168.1.10" {
		t.Errorf("Device/IP = %q/%q, want phone/192.168.1.10", running.Device, running.IP)
	}
	if running.StartedAt.Before(before) || running.StartedAt.After(time.Now().Add(time.Second)) {
		t.Errorf("StartedAt = %v, want now", running.StartedAt)
	}
	if !running.FinishedAt.IsZero() {
		t.Errorf("FinishedAt = %v, want zero", running.FinishedAt)
	}
	if running.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", running.ExitCode)
	}
	if running.LogPath != "" {
		t.Errorf("LogPath = %q, want empty", running.LogPath)
	}

	finishedAt := time.Now().UTC().Add(-time.Minute)
	err = s.FinishRun(ctx, runID, &scripts.Run{
		Status:     scripts.StatusFailed,
		ExitCode:   2,
		FinishedAt: finishedAt,
		LogPath:    "/var/log/bellhop/1.log",
	})
	if err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	done, err := s.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun(finished) error = %v", err)
	}
	if done.Status != scripts.StatusFailed {
		t.Errorf("Status = %q, want %q", done.Status, scripts.StatusFailed)
	}
	if done.ExitCode != 2 {
		t.Errorf("ExitCode = %d, want 2", done.ExitCode)
	}
	if !done.FinishedAt.Equal(finishedAt) {
		t.Errorf("FinishedAt = %v, want %v", done.FinishedAt, finishedAt)
	}
	if done.LogPath != "/var/log/bellhop/1.log" {
		t.Errorf("LogPath = %q", done.LogPath)
	}
}

func TestFinishRunMissingRun(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	err := s.FinishRun(context.Background(), 4242, &scripts.Run{Status: scripts.StatusSuccess})
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("FinishRun(missing) error = %v, want errors.Is(_, ErrNotFound)", err)
	}
}

func TestFinishRunTwiceRejected(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("twice"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	runID, err := s.StartRun(ctx, script.ID, "phone", "10.0.0.1")
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}

	if err := s.FinishRun(ctx, runID, &scripts.Run{Status: scripts.StatusSuccess}); err != nil {
		t.Fatalf("FinishRun(first) error = %v", err)
	}

	err = s.FinishRun(ctx, runID, &scripts.Run{Status: scripts.StatusFailed, ExitCode: 1})
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("FinishRun(second) error = %v, want errors.Is(_, ErrNotFound)", err)
	}

	got, err := s.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if got.Status != scripts.StatusSuccess || got.ExitCode != 0 {
		t.Fatalf("GetRun() = status %q exit %d, want first finish preserved", got.Status, got.ExitCode)
	}
}

func TestFinishRunDefaultsFinishedAt(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("defaults"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	runID, err := s.StartRun(ctx, script.ID, "phone", "10.0.0.1")
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}

	before := time.Now().Add(-time.Second)
	if err := s.FinishRun(ctx, runID, &scripts.Run{Status: scripts.StatusSuccess}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	got, err := s.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if got.FinishedAt.IsZero() {
		t.Fatal("FinishedAt is zero, want defaulted to now")
	}
	if got.FinishedAt.Before(before) || got.FinishedAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("FinishedAt = %v, want now", got.FinishedAt)
	}
}

func TestFinishRunRejectsUnknownStatus(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("status"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	runID, err := s.StartRun(ctx, script.ID, "phone", "10.0.0.1")
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}

	err = s.FinishRun(ctx, runID, &scripts.Run{Status: "bogus"})
	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("FinishRun(bogus) error = %v, want errors.Is(_, ErrInvalid)", err)
	}

	got, err := s.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if got.Status != scripts.StatusRunning {
		t.Fatalf("Status = %q, want running (rejected update must not apply)", got.Status)
	}
}

func TestFinishRunRejectsRunningStatus(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("still running"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	runID, err := s.StartRun(ctx, script.ID, "phone", "10.0.0.1")
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}

	err = s.FinishRun(ctx, runID, &scripts.Run{Status: scripts.StatusRunning})
	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("FinishRun(running) error = %v, want errors.Is(_, ErrInvalid)", err)
	}

	got, err := s.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if got.Status != scripts.StatusRunning {
		t.Fatalf("Status = %q, want running (rejected update must not apply)", got.Status)
	}
	if !got.FinishedAt.IsZero() {
		t.Fatalf("FinishedAt = %v, want zero (NULL)", got.FinishedAt)
	}
}

func TestListRuns(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	first, err := s.CreateScript(ctx, newTestScript("first"))
	if err != nil {
		t.Fatalf("CreateScript(first) error = %v", err)
	}
	second, err := s.CreateScript(ctx, newTestScript("second"))
	if err != nil {
		t.Fatalf("CreateScript(second) error = %v", err)
	}

	ids := make([]int64, 0, 3)
	for _, scriptID := range []int64{first.ID, second.ID, first.ID} {
		id, err := s.StartRun(ctx, scriptID, "phone", "10.0.0.1")
		if err != nil {
			t.Fatalf("StartRun(%d) error = %v", scriptID, err)
		}
		ids = append(ids, id)
	}

	all, err := s.ListRuns(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListRuns(all) error = %v", err)
	}
	gotIDs := make([]int64, 0, len(all))
	for _, run := range all {
		gotIDs = append(gotIDs, run.ID)
	}
	wantIDs := []int64{ids[2], ids[1], ids[0]}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("ListRuns(all) IDs = %v, want %v (newest first)", gotIDs, wantIDs)
	}

	onlyFirst, err := s.ListRuns(ctx, first.ID, 10)
	if err != nil {
		t.Fatalf("ListRuns(first) error = %v", err)
	}
	filteredIDs := make([]int64, 0, len(onlyFirst))
	for _, run := range onlyFirst {
		filteredIDs = append(filteredIDs, run.ID)
		if run.ScriptID != first.ID {
			t.Errorf("ListRuns(first) ScriptID = %d, want %d", run.ScriptID, first.ID)
		}
	}
	if want := []int64{ids[2], ids[0]}; !slices.Equal(filteredIDs, want) {
		t.Errorf("ListRuns(first) IDs = %v, want %v", filteredIDs, want)
	}

	limited, err := s.ListRuns(ctx, 0, 1)
	if err != nil {
		t.Fatalf("ListRuns(limit) error = %v", err)
	}
	if len(limited) != 1 || limited[0].ID != ids[2] {
		t.Fatalf("ListRuns(limit) = %+v, want newest run only", limited)
	}
}

func TestListRunsEmpty(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	list, err := s.ListRuns(context.Background(), 0, 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if list == nil {
		t.Fatal("ListRuns() = nil, want empty slice")
	}
	if len(list) != 0 {
		t.Fatalf("ListRuns() = %v, want empty", list)
	}
}

func TestListRunsLimitClamping(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("clamp"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}

	const total = 205
	for i := range total {
		if _, err := s.StartRun(ctx, script.ID, "phone", "10.0.0.1"); err != nil {
			t.Fatalf("StartRun(%d) error = %v", i, err)
		}
	}

	tests := []struct {
		name  string
		limit int
		want  int
	}{
		{name: "zero falls back to default", limit: 0, want: 50},
		{name: "negative falls back to default", limit: -7, want: 50},
		{name: "above maximum is capped", limit: 500, want: 200},
		{name: "explicit limit is kept", limit: 10, want: 10},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			list, err := s.ListRuns(ctx, 0, tt.limit)
			if err != nil {
				t.Fatalf("ListRuns(limit=%d) error = %v", tt.limit, err)
			}
			if len(list) != tt.want {
				t.Fatalf("ListRuns(limit=%d) len = %d, want %d", tt.limit, len(list), tt.want)
			}
		})
	}
}

func TestGetRunNotFound(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))

	_, err := s.GetRun(context.Background(), 4242)
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("GetRun() error = %v, want errors.Is(_, ErrNotFound)", err)
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "test.db")
	first := storetest.Open(t, path)
	second, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open(again) error = %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })

	ctx := context.Background()
	created, err := second.CreateScript(ctx, newTestScript("shared"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}

	got, err := first.GetScript(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetScript() error = %v", err)
	}
	if got.Name != "shared" {
		t.Fatalf("Name = %q, want shared", got.Name)
	}
}

func TestOpenUnopenablePath(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "missing", "test.db")
	if _, err := store.Open(context.Background(), path); err == nil {
		t.Fatal("Open() error = nil, want error for missing directory")
	}
}

func TestOpenRejectsRelativePath(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"relative.db", "", "./nested/test.db"} {
		if _, err := store.Open(context.Background(), path); !errors.Is(err, errs.ErrInvalid) {
			t.Fatalf("Open(%q) error = %v, want errors.Is(_, ErrInvalid)", path, err)
		}
	}
}

func TestOpenEscapesDSNPath(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "odd?#name.db")
	s := storetest.Open(t, path)
	ctx := context.Background()

	created, err := s.CreateScript(ctx, newTestScript("escaped"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}
	got, err := s.GetScript(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetScript() error = %v", err)
	}
	if got.Name != "escaped" {
		t.Fatalf("Name = %q, want escaped", got.Name)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("os.Stat(%q) error = %v, want literal file name", path, err)
	}
}

func TestOpenEnablesWAL(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "test.db")
	storetest.Open(t, path)

	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var mode string
	if err := db.QueryRowContext(context.Background(), `PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode error = %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
}

func TestConcurrentRuns(t *testing.T) {
	t.Parallel()

	s := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := context.Background()

	script, err := s.CreateScript(ctx, newTestScript("concurrent"))
	if err != nil {
		t.Fatalf("CreateScript() error = %v", err)
	}

	const (
		writers   = 4
		perWriter = 10
	)

	runOnce := func() error {
		id, err := s.StartRun(ctx, script.ID, "phone", "10.0.0.1")
		if err != nil {
			return err
		}
		return s.FinishRun(ctx, id, &scripts.Run{Status: scripts.StatusSuccess})
	}

	errCh := make(chan error, writers*perWriter)
	var wg sync.WaitGroup

	for range writers {
		wg.Go(func() {
			for range perWriter {
				if err := runOnce(); err != nil {
					errCh <- err
					return
				}
			}
		})
	}

	wg.Go(func() {
		for range 20 {
			if _, err := s.ListRuns(ctx, 0, 200); err != nil {
				errCh <- err
				return
			}
		}
	})
	wg.Go(func() {
		for range 20 {
			if _, err := s.ListScripts(ctx); err != nil {
				errCh <- err
				return
			}
		}
	})

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent access error = %v", err)
	}

	list, err := s.ListRuns(ctx, 0, 200)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(list) != writers*perWriter {
		t.Fatalf("ListRuns() len = %d, want %d", len(list), writers*perWriter)
	}
}

func TestMigrateDropsScriptWorkdirAndEnvFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE scripts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL,
		path TEXT NOT NULL DEFAULT '',
		inline TEXT NOT NULL DEFAULT '',
		args TEXT NOT NULL DEFAULT '[]',
		workdir TEXT NOT NULL DEFAULT '',
		env_file TEXT NOT NULL DEFAULT '',
		timeout_sec INTEGER NOT NULL DEFAULT 300,
		require_confirm INTEGER NOT NULL DEFAULT 0,
		dangerous INTEGER NOT NULL DEFAULT 0,
		notify INTEGER NOT NULL DEFAULT 0,
		grp TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		_ = db.Close()
		t.Fatalf("create old scripts table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close old db: %v", err)
	}

	st := storetest.Open(t, path)
	if _, err := st.CreateScript(t.Context(), &scripts.Script{
		Name: "Backup", Kind: scripts.KindPath, Path: "/home/ilya/scripts/backup.sh", Enabled: true,
	}); err != nil {
		t.Fatalf("CreateScript() after migration: %v", err)
	}

	check, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer check.Close() //nolint:errcheck // read-only проверка схемы
	rows, err := check.QueryContext(t.Context(), `SELECT name FROM pragma_table_info('scripts')`)
	if err != nil {
		t.Fatalf("read columns: %v", err)
	}
	defer rows.Close() //nolint:errcheck // read-only проверка схемы
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan column: %v", err)
		}
		if name == "workdir" || name == "env_file" {
			t.Errorf("obsolete column %q still exists", name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate columns: %v", err)
	}
}
