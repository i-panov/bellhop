package dockerx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"bellhop/internal/errs"
)

// Ошибки подменного демона для проверок без live-сокета.
var (
	errFakeList    = errors.New("daemon is down")
	errFakeAction  = errors.New("conflict")
	errFakeRefused = errors.New("refused")
)

// fakeStats — замер или ошибка для одного контейнера.
type fakeStats struct {
	response container.StatsResponse
	err      error
}

// fakeSDK подменяет Docker SDK, чтобы проверки не требовали демона.
type fakeSDK struct {
	list       []container.Summary
	listErr    error
	stats      map[string]fakeStats
	inspect    container.InspectResponse
	inspectErr error
	actionErr  error
	logs       io.ReadCloser
	logsErr    error
	pingErr    error
	// statsDelay — искусственная медлительность stats: нагрузочный тест
	// проверяет, что медленные замеры идут параллельно.
	statsDelay      time.Duration
	statsConcurrent atomic.Int32
	statsMaxSeen    atomic.Int32

	started         []string
	stopped         []string
	restarted       []string
	stopTimeout     int
	logsOpts        container.LogsOptions
	logsID          string
	pingHasDeadline bool
}

// ContainerList отдаёт заранее заданный список.
func (f *fakeSDK) ContainerList(context.Context, container.ListOptions) ([]container.Summary, error) {
	return f.list, f.listErr
}

// ContainerStatsOneShot отдаёт замер из карты или ошибку.
func (f *fakeSDK) ContainerStatsOneShot(ctx context.Context, id string) (container.StatsResponseReader, error) {
	if f.statsDelay > 0 {
		current := f.statsConcurrent.Add(1)
		for {
			seen := f.statsMaxSeen.Load()
			if current <= seen || f.statsMaxSeen.CompareAndSwap(seen, current) {
				break
			}
		}
		defer f.statsConcurrent.Add(-1)
		timer := time.NewTimer(f.statsDelay)
		select {
		case <-ctx.Done():
			timer.Stop()

			return container.StatsResponseReader{}, ctx.Err()
		case <-timer.C:
		}
	}
	result, found := f.stats[id]
	if !found {
		return container.StatsResponseReader{}, fmt.Errorf("stats for %s: %w", id, errs.ErrNotFound)
	}
	if result.err != nil {
		return container.StatsResponseReader{}, result.err
	}
	payload, err := json.Marshal(result.response)
	if err != nil {
		return container.StatsResponseReader{}, fmt.Errorf("marshal stats: %w", err)
	}

	return container.StatsResponseReader{Body: io.NopCloser(bytes.NewReader(payload))}, nil
}

// ContainerInspect отдаёт заранее заданный результат.
func (f *fakeSDK) ContainerInspect(context.Context, string) (container.InspectResponse, error) {
	return f.inspect, f.inspectErr
}

// ContainerStart записывает вызов.
func (f *fakeSDK) ContainerStart(_ context.Context, id string, _ container.StartOptions) error {
	f.started = append(f.started, id)

	return f.actionErr
}

// ContainerStop записывает вызов и таймаут.
func (f *fakeSDK) ContainerStop(_ context.Context, id string, opts container.StopOptions) error {
	f.stopped = append(f.stopped, id)
	if opts.Timeout != nil {
		f.stopTimeout = *opts.Timeout
	}

	return f.actionErr
}

// ContainerRestart записывает вызов и таймаут.
func (f *fakeSDK) ContainerRestart(_ context.Context, id string, opts container.StopOptions) error {
	f.restarted = append(f.restarted, id)
	if opts.Timeout != nil {
		f.stopTimeout = *opts.Timeout
	}

	return f.actionErr
}

// ContainerLogs записывает параметры и отдаёт заданный поток.
func (f *fakeSDK) ContainerLogs(_ context.Context, id string, opts container.LogsOptions) (io.ReadCloser, error) {
	f.logsID = id
	f.logsOpts = opts
	if f.logsErr != nil {
		return nil, f.logsErr
	}
	if f.logs == nil {
		return io.NopCloser(strings.NewReader("")), nil
	}

	return f.logs, nil
}

// Ping сообщает заданную ошибку и запоминает наличие дедлайна.
func (f *fakeSDK) Ping(ctx context.Context) (types.Ping, error) {
	_, f.pingHasDeadline = ctx.Deadline()

	return types.Ping{}, f.pingErr
}

// TestContainersFormatsSortsAndCollectsStats проверяет сортировку, порты,
// health, статистику и нули для недоступных замеров.
func TestContainersFormatsSortsAndCollectsStats(t *testing.T) {
	t.Parallel()

	created := int64(1700000000)
	sdk := &fakeSDK{
		list: []container.Summary{
			{
				ID:     "web",
				Names:  []string{"/web"},
				Image:  "nginx",
				State:  container.StateRunning,
				Status: "Up 5 minutes (healthy)",
				Labels: map[string]string{composeProjectLabel: "shop"},
				Ports: []container.Port{
					{PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
					{PrivatePort: 443, Type: "tcp"},
					{PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
				},
				Created: created,
			},
			{
				ID:      "db",
				Names:   []string{"/db"},
				Image:   "postgres",
				State:   container.StateExited,
				Status:  "Exited (0) 2 hours ago",
				Labels:  map[string]string{composeProjectLabel: "shop"},
				Created: created,
			},
			{
				ID:      "tools",
				Names:   []string{"/tools"},
				Image:   "alpine",
				State:   container.StateRunning,
				Status:  "Up 1 minute",
				Created: created,
			},
		},
		stats: map[string]fakeStats{
			"web": {response: container.StatsResponse{
				CPUStats: container.CPUStats{
					CPUUsage:    container.CPUUsage{TotalUsage: 300},
					SystemUsage: 3000,
					OnlineCPUs:  2,
				},
				PreCPUStats: container.CPUStats{
					CPUUsage:    container.CPUUsage{TotalUsage: 100},
					SystemUsage: 1000,
				},
				MemoryStats: container.MemoryStats{
					Usage: 1000,
					Limit: 4096,
					Stats: map[string]uint64{"inactive_file": 100},
				},
			}},
		},
	}
	got, err := (&Client{sdk: sdk}).Containers(t.Context())
	if err != nil {
		t.Fatalf("Containers() error = %v", err)
	}
	names := make([]string, len(got))
	for index := range got {
		names[index] = got[index].Name
	}
	if want := []string{"tools", "db", "web"}; !equalStrings(names, want) {
		t.Fatalf("order = %v, want %v", names, want)
	}

	web := got[2]
	if web.CPU != 20 {
		t.Errorf("CPU = %v, want 20", web.CPU)
	}
	if web.MemUsed != 900 || web.MemMax != 4096 {
		t.Errorf("memory = %d/%d, want 900/4096", web.MemUsed, web.MemMax)
	}
	if !equalStrings(web.Ports, []string{"443/tcp", "8080:80/tcp"}) {
		t.Errorf("ports = %v", web.Ports)
	}
	if web.Health != "healthy" {
		t.Errorf("health = %q, want healthy", web.Health)
	}
	if !web.CreatedAt.Equal(time.Unix(created, 0).UTC()) {
		t.Errorf("createdAt = %v", web.CreatedAt)
	}
	if tools := got[0]; tools.CPU != 0 || tools.MemUsed != 0 {
		t.Errorf("unavailable stats = %v/%d, want zeros", tools.CPU, tools.MemUsed)
	}
	if db := got[1]; db.Health != "" {
		t.Errorf("health of exited container = %q, want empty", db.Health)
	}
}

// TestContainersStatsParallel — нагрузочный кейс: 8 медленных stats по 400мс
// обязаны опрашиваться параллельно (иначе 8×400мс = 3.2с последовательно).
func TestContainersStatsParallel(t *testing.T) {
	t.Parallel()

	const count = 8
	created := int64(1700000000)
	sdk := &fakeSDK{statsDelay: 400 * time.Millisecond, stats: make(map[string]fakeStats, count)}
	for index := range count {
		id := fmt.Sprintf("c%d", index)
		sdk.list = append(sdk.list, container.Summary{
			ID:      id,
			Names:   []string{"/" + id},
			Image:   "img",
			State:   container.StateRunning,
			Created: created,
		})
		sdk.stats[id] = fakeStats{response: container.StatsResponse{}}
	}
	start := time.Now()
	got, err := (&Client{sdk: sdk}).Containers(t.Context())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Containers() error = %v", err)
	}
	if len(got) != count {
		t.Fatalf("Containers() len = %d, want %d", len(got), count)
	}
	// Параллельно с 4 воркерами: 2 волны по 400мс ≈ 0.8с. Последовательно
	// было бы 3.2с. Порог 2с различает их с запасом на дрожание CI.
	if elapsed > 2*time.Second {
		t.Errorf("Containers() took %v with 8 slow stats, want < 2s (parallel poll)", elapsed)
	}
	if got := sdk.statsMaxSeen.Load(); got < 2 {
		t.Errorf("max concurrent stats = %d, want >= 2", got)
	}
	t.Logf("parallel stats: %v, max concurrent %d", elapsed, sdk.statsMaxSeen.Load())
}

// TestContainersListError проверяет проброс ошибки списка.
func TestContainersListError(t *testing.T) {
	t.Parallel()

	sdk := &fakeSDK{listErr: errFakeList}
	if _, err := (&Client{sdk: sdk}).Containers(t.Context()); err == nil {
		t.Fatal("Containers() error = nil, want failure")
	}
}

// TestActionRunsSDK проверяет выбор метода SDK и таймаут остановки.
func TestActionRunsSDK(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		action Action
		check  func(*testing.T, *fakeSDK)
	}{
		{
			name:   "start",
			action: ActionStart,
			check: func(t *testing.T, sdk *fakeSDK) {
				t.Helper()
				if !equalStrings(sdk.started, []string{"abc"}) {
					t.Errorf("started = %v", sdk.started)
				}
			},
		},
		{
			name:   "stop",
			action: ActionStop,
			check: func(t *testing.T, sdk *fakeSDK) {
				t.Helper()
				if !equalStrings(sdk.stopped, []string{"abc"}) || sdk.stopTimeout != stopTimeout {
					t.Errorf("stopped = %v timeout = %d", sdk.stopped, sdk.stopTimeout)
				}
			},
		},
		{
			name:   "restart",
			action: ActionRestart,
			check: func(t *testing.T, sdk *fakeSDK) {
				t.Helper()
				if !equalStrings(sdk.restarted, []string{"abc"}) || sdk.stopTimeout != stopTimeout {
					t.Errorf("restarted = %v timeout = %d", sdk.restarted, sdk.stopTimeout)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sdk := &fakeSDK{}
			if err := (&Client{sdk: sdk}).Action(t.Context(), "abc", test.action); err != nil {
				t.Fatalf("Action() error = %v", err)
			}
			test.check(t, sdk)
		})
	}
}

// TestActionUnknownIsInvalid проверяет отказ до обращения к демону.
func TestActionUnknownIsInvalid(t *testing.T) {
	t.Parallel()

	sdk := &fakeSDK{}
	err := (&Client{sdk: sdk}).Action(t.Context(), "abc", Action("pause"))
	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("Action() error = %v, want ErrInvalid", err)
	}
	if len(sdk.started) != 0 || len(sdk.stopped) != 0 || len(sdk.restarted) != 0 {
		t.Errorf("unknown action reached the daemon: %+v", sdk)
	}
}

// TestActionDaemonError проверяет проброс ошибки демона.
func TestActionDaemonError(t *testing.T) {
	t.Parallel()

	sdk := &fakeSDK{actionErr: errFakeAction}
	if err := (&Client{sdk: sdk}).Action(t.Context(), "abc", ActionStart); err == nil {
		t.Fatal("Action() error = nil, want failure")
	}
}

// TestLogsDemuxesNonTTY проверяет снятие заголовков stdout/stderr.
func TestLogsDemuxesNonTTY(t *testing.T) {
	t.Parallel()

	var stream bytes.Buffer
	fmt.Fprint(stdcopy.NewStdWriter(&stream, stdcopy.Stdout), "first line\n")
	fmt.Fprint(stdcopy.NewStdWriter(&stream, stdcopy.Stderr), "second line\n")

	sdk := &fakeSDK{
		inspect: container.InspectResponse{Config: &container.Config{Tty: false}},
		logs:    io.NopCloser(bytes.NewReader(stream.Bytes())),
	}
	reader, err := (&Client{sdk: sdk}).Logs(t.Context(), "abc", 3)
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	defer reader.Close()

	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "first line\nsecond line\n"; string(got) != want {
		t.Fatalf("logs = %q, want %q", got, want)
	}
	if !sdk.logsOpts.Follow || sdk.logsOpts.Tail != "3" || !sdk.logsOpts.ShowStdout || !sdk.logsOpts.ShowStderr {
		t.Errorf("logs options = %+v", sdk.logsOpts)
	}
}

// TestLogsPassesTTYThrough проверяет, что TTY-поток не демультиплексируется.
func TestLogsPassesTTYThrough(t *testing.T) {
	t.Parallel()

	sdk := &fakeSDK{
		inspect: container.InspectResponse{Config: &container.Config{Tty: true}},
		logs:    io.NopCloser(strings.NewReader("plain text\n")),
	}
	reader, err := (&Client{sdk: sdk}).Logs(t.Context(), "abc", 1)
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	defer reader.Close()

	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "plain text\n"; string(got) != want {
		t.Fatalf("logs = %q, want %q", got, want)
	}
}

// TestLogsSnapshotDoesNotFollow проверяет конечный снимок хвоста.
func TestLogsSnapshotDoesNotFollow(t *testing.T) {
	t.Parallel()

	sdk := &fakeSDK{
		inspect: container.InspectResponse{Config: &container.Config{Tty: true}},
		logs:    io.NopCloser(strings.NewReader("tail\n")),
	}
	reader, err := (&Client{sdk: sdk}).LogsSnapshot(t.Context(), "abc", 7)
	if err != nil {
		t.Fatalf("LogsSnapshot() error = %v", err)
	}
	defer reader.Close()

	if sdk.logsOpts.Follow {
		t.Error("Snapshot follow = true, want false")
	}
	if sdk.logsOpts.Tail != "7" {
		t.Errorf("tail = %q, want 7", sdk.logsOpts.Tail)
	}
}

// TestLogsUnknownContainer проверяет перевод 404 демона в sentinel.
func TestLogsUnknownContainer(t *testing.T) {
	t.Parallel()

	sdk := &fakeSDK{inspectErr: fmt.Errorf("no such container: %w", cerrdefs.ErrNotFound)}
	_, err := (&Client{sdk: sdk}).Logs(t.Context(), "missing", 10)
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("Logs() error = %v, want ErrNotFound", err)
	}
}

// TestTailArg проверяет параметр Tail для крайних значений.
func TestTailArg(t *testing.T) {
	t.Parallel()

	if got := tailArg(0); got != "all" {
		t.Errorf("tailArg(0) = %q, want all", got)
	}
	if got := tailArg(42); got != "42" {
		t.Errorf("tailArg(42) = %q, want 42", got)
	}
}

// TestAvailable проверяет ping с таймаутом и без.
func TestAvailable(t *testing.T) {
	t.Parallel()

	up := &fakeSDK{}
	if !(&Client{sdk: up}).Available(t.Context()) {
		t.Error("Available() = false, want true")
	}
	if !up.pingHasDeadline {
		t.Error("ping ctx has no deadline")
	}
	down := &fakeSDK{pingErr: errFakeRefused}
	if (&Client{sdk: down}).Available(t.Context()) {
		t.Error("Available() = true, want false")
	}
}

// TestCPUPercentGuards проверяет защиту формулы от нулевых дельт.
func TestCPUPercentGuards(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		stats container.StatsResponse
		want  float64
	}{
		{name: "empty", stats: container.StatsResponse{}, want: 0},
		{
			name: "zero system delta",
			stats: container.StatsResponse{
				CPUStats:    container.CPUStats{CPUUsage: container.CPUUsage{TotalUsage: 10}},
				PreCPUStats: container.CPUStats{CPUUsage: container.CPUUsage{TotalUsage: 10}},
			},
			want: 0,
		},
		{
			name: "per cpu fallback",
			stats: container.StatsResponse{
				CPUStats: container.CPUStats{
					CPUUsage:    container.CPUUsage{TotalUsage: 200, PercpuUsage: []uint64{1, 2}},
					SystemUsage: 1000,
				},
			},
			want: 40,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := cpuPercent(&test.stats); got != test.want {
				t.Errorf("cpuPercent() = %v, want %v", got, test.want)
			}
		})
	}
}

// TestMemoryUsageFallbacks проверяет вычитание кэша cgroup v1 и v2.
func TestMemoryUsageFallbacks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		stats map[string]uint64
		want  uint64
	}{
		{name: "no cache", stats: nil, want: 1000},
		{name: "v1 cache", stats: map[string]uint64{"cache": 250}, want: 750},
		{name: "v2 inactive file", stats: map[string]uint64{"inactive_file": 100}, want: 900},
		{name: "cache above usage", stats: map[string]uint64{"cache": 2000}, want: 1000},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			stats := container.StatsResponse{MemoryStats: container.MemoryStats{Usage: 1000, Stats: test.stats}}
			if got := memoryUsage(&stats); got != test.want {
				t.Errorf("memoryUsage() = %d, want %d", got, test.want)
			}
		})
	}
}

// equalStrings сравнивает два набора строк без учёта nil и пустого среза.
func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}

	return true
}
