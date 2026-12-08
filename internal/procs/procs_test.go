package procs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

// procTree — синтетический procfs для тестов.
type procTree struct {
	root string
}

// newProcTree создаёт пустой корень procfs внутри временного каталога.
func newProcTree(t *testing.T) *procTree {
	t.Helper()

	return &procTree{root: t.TempDir()}
}

// writeFile пишет файл синтетического дерева, создавая каталоги.
func (tree *procTree) writeFile(t *testing.T, rel, content string) {
	t.Helper()

	path := filepath.Join(tree.root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create %s: %v", rel, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// writeCPU задаёт суммарные тики в корневом stat.
func (tree *procTree) writeCPU(t *testing.T, total uint64) {
	t.Helper()

	tree.writeFile(t, "stat", fmt.Sprintf("cpu %d 0 0 0\ncpu0 %d 0 0 0\n", total, total))
}

// process — заготовка процесса в синтетическом дереве.
type process struct {
	pid   int
	name  string
	args  []string
	state string
	utime uint64
	stime uint64
	rssKB uint64
	noRSS bool
}

// writeProcess создаёт каталог процесса с файлами comm, stat, status, cmdline.
//
//nolint:gocritic // process — тестовая заготовка: копия читается проще указателя.
func (tree *procTree) writeProcess(t *testing.T, proc process) {
	t.Helper()

	dir := strconv.Itoa(proc.pid)
	tree.writeFile(t, dir+"/comm", proc.name+"\n")
	// Поля stat после comm: state и номера полей 4..13, затем utime и stime.
	fields := []string{
		strconv.Itoa(proc.pid), "(" + proc.name + ")", proc.state,
		"1", "1", "1", "0", "-1", "0", "0", "0", "0", "0",
		strconv.FormatUint(proc.utime, 10), strconv.FormatUint(proc.stime, 10),
	}
	tree.writeFile(t, dir+"/stat", strings.Join(fields, " ")+"\n")
	status := "Name:\t" + proc.name + "\nState:\t" + proc.state + " (sleeping)\n"
	if !proc.noRSS {
		status += fmt.Sprintf("VmRSS:\t%d kB\n", proc.rssKB)
	}
	tree.writeFile(t, dir+"/status", status)
	cmdline := ""
	if len(proc.args) > 0 {
		cmdline = strings.Join(proc.args, "\x00") + "\x00"
	}
	tree.writeFile(t, dir+"/cmdline", cmdline)
}

// findEntry ищет процесс в списке по PID.
func findEntry(list []Entry, pid int) (Entry, bool) {
	for _, entry := range list {
		if entry.PID == pid {
			return entry, true
		}
	}

	return Entry{}, false
}

// TestReadComputesCPUMath проверяет долю CPU по двум срезам с известным
// приростом тиков.
func TestReadComputesCPUMath(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 10000)
	tree.writeProcess(t, process{pid: 100, name: "alpha", args: []string{"alpha"}, state: "S", utime: 100, stime: 20})
	tree.writeProcess(t, process{pid: 200, name: "beta", args: []string{"beta"}, state: "R", utime: 10, stime: 5})

	reader := &Reader{procRoot: tree.root, pause: 10 * time.Millisecond}
	reader.afterFirst = func() {
		// Суммарно +1000 тиков: alpha +400, beta +100.
		tree.writeCPU(t, 11000)
		tree.writeProcess(t, process{pid: 100, name: "alpha", args: []string{"alpha"}, state: "S", utime: 480, stime: 40})
		tree.writeProcess(t, process{pid: 200, name: "beta", args: []string{"beta"}, state: "R", utime: 60, stime: 55})
	}

	list, err := reader.Read(t.Context())
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if list.GeneratedAt.IsZero() {
		t.Error("GeneratedAt is zero")
	}
	alpha, ok := findEntry(list.TopCPU, 100)
	if !ok {
		t.Fatalf("pid 100 is missing from topCPU: %+v", list.TopCPU)
	}
	beta, ok := findEntry(list.TopCPU, 200)
	if !ok {
		t.Fatalf("pid 200 is missing from topCPU: %+v", list.TopCPU)
	}
	if alpha.CPU != 40 {
		t.Errorf("alpha CPU = %v, want 40", alpha.CPU)
	}
	if beta.CPU != 10 {
		t.Errorf("beta CPU = %v, want 10", beta.CPU)
	}
	if len(list.TopCPU) != 2 || list.TopCPU[0].PID != 100 || list.TopCPU[1].PID != 200 {
		t.Errorf("topCPU order = %+v, want pids 100, 200", list.TopCPU)
	}
}

// TestReadParsesRSS проверяет VmRSS в байтах и процесс без этой строки.
func TestReadParsesRSS(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 100)
	tree.writeProcess(t, process{pid: 10, name: "service", args: []string{"service"}, state: "S", rssKB: 2048})
	tree.writeProcess(t, process{pid: 11, name: "kworker/0:0", state: "I", noRSS: true})

	list, err := (&Reader{procRoot: tree.root}).Read(t.Context())
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	service, ok := findEntry(list.TopRAM, 10)
	if !ok {
		t.Fatalf("pid 10 is missing from topRAM: %+v", list.TopRAM)
	}
	if service.RSS != 2048*kibiByte {
		t.Errorf("RSS = %d, want %d", service.RSS, 2048*kibiByte)
	}
	kernel, ok := findEntry(list.TopRAM, 11)
	if !ok {
		t.Fatalf("pid 11 is missing from topRAM: %+v", list.TopRAM)
	}
	if kernel.RSS != 0 {
		t.Errorf("kernel thread RSS = %d, want 0", kernel.RSS)
	}
	if kernel.Name != "kworker/0:0" || kernel.Cmdline != "" {
		t.Errorf("kernel thread = %+v, want comm name and empty cmdline", kernel)
	}
}

// TestReadCmdlineJoinAndTruncate проверяет склейку аргументов и обрезку.
func TestReadCmdlineJoinAndTruncate(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 100)
	tree.writeProcess(t, process{
		pid: 7, name: "nginx", args: []string{"nginx: master", "-g", "daemon off;"}, state: "S",
	})
	tree.writeProcess(t, process{
		pid: 8, name: "long", args: []string{strings.Repeat("я", 300)}, state: "S",
	})

	list, err := (&Reader{procRoot: tree.root}).Read(t.Context())
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	nginx, ok := findEntry(list.TopCPU, 7)
	if !ok {
		t.Fatalf("pid 7 is missing: %+v", list.TopCPU)
	}
	if nginx.Cmdline != "nginx: master -g daemon off;" {
		t.Errorf("cmdline = %q, want joined arguments", nginx.Cmdline)
	}
	long, ok := findEntry(list.TopCPU, 8)
	if !ok {
		t.Fatalf("pid 8 is missing: %+v", list.TopCPU)
	}
	if count := utf8.RuneCountInString(long.Cmdline); count != cmdlineMax {
		t.Errorf("truncated cmdline = %d runes, want %d", count, cmdlineMax)
	}
}

// TestReadSkipsVanishedPID проверяет, что исчезнувший между срезами процесс
// не попадает в ответ и не роняет чтение.
func TestReadSkipsVanishedPID(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 100)
	tree.writeProcess(t, process{pid: 20, name: "alive", args: []string{"alive"}, state: "S", rssKB: 1})
	tree.writeProcess(t, process{pid: 21, name: "doomed", args: []string{"doomed"}, state: "S", rssKB: 1})

	reader := &Reader{procRoot: tree.root}
	reader.afterFirst = func() {
		if err := os.RemoveAll(filepath.Join(tree.root, "21")); err != nil {
			t.Fatalf("remove vanished pid: %v", err)
		}
	}

	list, err := reader.Read(t.Context())
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if _, ok := findEntry(list.TopCPU, 21); ok {
		t.Errorf("vanished pid 21 is in topCPU: %+v", list.TopCPU)
	}
	if _, ok := findEntry(list.TopRAM, 21); ok {
		t.Errorf("vanished pid 21 is in topRAM: %+v", list.TopRAM)
	}
	if _, ok := findEntry(list.TopCPU, 20); !ok {
		t.Errorf("alive pid 20 is missing: %+v", list.TopCPU)
	}
}

// TestReadTopTen проверяет длину, порядок и уникальность обоих списков.
func TestReadTopTen(t *testing.T) {
	t.Parallel()

	const count = 12
	tree := newProcTree(t)
	tree.writeCPU(t, 1000)
	for index := range count {
		tree.writeProcess(t, process{
			pid:   100 + index,
			name:  fmt.Sprintf("proc%02d", index),
			args:  []string{fmt.Sprintf("proc%02d", index)},
			state: "S",
			utime: uint64(index) * 10,
			rssKB: uint64(index) * 100,
		})
	}

	reader := &Reader{procRoot: tree.root}
	reader.afterFirst = func() {
		tree.writeCPU(t, 2000)
		for index := range count {
			tree.writeProcess(t, process{
				pid:   100 + index,
				name:  fmt.Sprintf("proc%02d", index),
				args:  []string{fmt.Sprintf("proc%02d", index)},
				state: "S",
				utime: 100 + uint64(index)*50,
				rssKB: uint64(index) * 100,
			})
		}
	}

	list, err := reader.Read(t.Context())
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if len(list.TopCPU) != topLimit || len(list.TopRAM) != topLimit {
		t.Fatalf("list sizes = %d/%d, want %d", len(list.TopCPU), len(list.TopRAM), topLimit)
	}
	if list.TopCPU[0].PID != 111 {
		t.Errorf("topCPU[0].PID = %d, want 111", list.TopCPU[0].PID)
	}
	if list.TopRAM[0].PID != 111 {
		t.Errorf("topRAM[0].PID = %d, want 111", list.TopRAM[0].PID)
	}
	for index := 1; index < topLimit; index++ {
		if list.TopCPU[index].CPU > list.TopCPU[index-1].CPU {
			t.Errorf("topCPU is not descending at %d: %+v", index, list.TopCPU)
		}
		if list.TopRAM[index].RSS > list.TopRAM[index-1].RSS {
			t.Errorf("topRAM is not descending at %d: %+v", index, list.TopRAM)
		}
	}
	for _, pid := range []int{100, 101} {
		if _, ok := findEntry(list.TopCPU, pid); ok {
			t.Errorf("pid %d is in topCPU, want only the ten largest", pid)
		}
		if _, ok := findEntry(list.TopRAM, pid); ok {
			t.Errorf("pid %d is in topRAM, want only the ten largest", pid)
		}
	}
}

// TestReadCoalescesConcurrentCalls проверяет, что параллельные запросы делят
// одно чтение procfs: пока первый считает, остальные ждут его результат.
func TestReadCoalescesConcurrentCalls(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 100)
	tree.writeProcess(t, process{pid: 1, name: "init", args: []string{"init"}, state: "S"})

	const callers = 6
	firstSampled := make(chan struct{})
	release := make(chan struct{})
	var computations atomic.Int64
	reader := &Reader{procRoot: tree.root}
	reader.afterFirst = func() {
		if computations.Add(1) != 1 {
			return
		}
		close(firstSampled)
		<-release
	}

	results := make([]List, callers)
	errs := make([]error, callers)
	var entered sync.WaitGroup
	entered.Add(callers)
	var group sync.WaitGroup
	group.Add(callers)
	for index := range callers {
		go func() {
			defer group.Done()
			entered.Done()
			results[index], errs[index] = reader.Read(context.Background())
		}()
	}
	<-firstSampled
	entered.Wait()
	// Дать остальным дойти до мьютекса, пока первый держит его в afterFirst.
	time.Sleep(50 * time.Millisecond)
	close(release)
	group.Wait()

	if got := computations.Load(); got != 1 {
		t.Errorf("computations = %d, want 1", got)
	}
	for index := range callers {
		if errs[index] != nil {
			t.Fatalf("caller %d error = %v", index, errs[index])
		}
		if len(results[index].TopCPU) != 1 || results[index].TopCPU[0].PID != 1 {
			t.Errorf("caller %d result = %+v", index, results[index])
		}
	}
}

// TestReadConcurrentReturnsIndependentSlices ловит мутацию shared-кэша:
// два параллельных Read не должны видеть правки друг друга.
func TestReadConcurrentReturnsIndependentSlices(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 100)
	tree.writeProcess(t, process{pid: 1, name: "init", args: []string{"init"}, state: "S", rssKB: 1024})

	rd := &Reader{procRoot: tree.root}
	rd.pause = 0
	var wg sync.WaitGroup
	errs := make([]error, 8)
	lists := make([]List, 8)
	for i := range lists {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lists[i], errs[i] = rd.Read(t.Context())
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("Read() error = %v", err)
		}
	}
	// Синтетическое дерево гарантирует непустые срезы: условие обязательное,
	// а не best-effort как на пустом procfs контейнера.
	if len(lists[0].TopCPU) == 0 || len(lists[1].TopCPU) == 0 {
		t.Fatalf("TopCPU is empty: %+v / %+v", lists[0].TopCPU, lists[1].TopCPU)
	}
	// Мутация одного результата не должна влиять на другой.
	first := lists[0].TopCPU[0]
	lists[0].TopCPU[0].Killable = !first.Killable
	if lists[1].TopCPU[0].Killable != first.Killable {
		t.Fatalf("shared backing array: mutation leaked between Reads")
	}
}

// TestReadCanceledContext проверяет отмену до начала среза.
func TestReadCanceledContext(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 100)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := (&Reader{procRoot: tree.root}).Read(ctx); err == nil {
		t.Fatal("Read(canceled ctx) = nil, want error")
	}
}

// TestReadUnavailableRoot проверяет ошибку, когда procfs недоступен.
func TestReadUnavailableRoot(t *testing.T) {
	t.Parallel()

	if _, err := (&Reader{procRoot: t.TempDir()}).Read(t.Context()); err == nil {
		t.Fatal("Read(empty root) = nil, want error")
	}
}

// TestLockRespectsCancelWithoutWaiting проверяет, что отменённый lock не ждёт
// освобождения мьютекса чужим срезом: отмена возвращается быстро, а не после
// ~400мс удержания мьютекса.
func TestLockRespectsCancelWithoutWaiting(t *testing.T) {
	t.Parallel()

	rd := &Reader{procRoot: t.TempDir()}
	rd.mu.Lock()
	go func() {
		time.Sleep(400 * time.Millisecond)
		rd.mu.Unlock()
	}()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	defer cancel()

	start := time.Now()
	err := rd.lock(ctx)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("lock(canceled ctx) = nil, want error")
	}
	// Старая реализация ждала захвата мьютекса (~400мс) даже после отмены.
	if elapsed > 200*time.Millisecond {
		t.Errorf("canceled lock took %v, want < 200ms (must not wait for mutex)", elapsed)
	}
}

// TestReadCancelStormReturns — нагрузочный кейс: 50 параллельных Read, половина
// с отменой; все возвращаются, отменённые — не дожидаясь чужого среза.
func TestReadCancelStormReturns(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeCPU(t, 100)
	tree.writeProcess(t, process{pid: 1, name: "init", args: []string{"init"}, state: "S"})

	// Долгий срез держит мьютекс ~400мс: отменённые вызовы обязаны вернуться
	// раньше, а не в очереди за ним.
	reader := &Reader{procRoot: tree.root, pause: 400 * time.Millisecond}

	const callers = 50
	errs := make([]error, callers)
	elapsed := make([]time.Duration, callers)
	var group sync.WaitGroup
	for index := range callers {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			ctx, cancel := context.WithCancel(context.Background())
			if index%2 == 1 {
				go func() {
					time.Sleep(20 * time.Millisecond)
					cancel()
				}()
			} else {
				defer cancel()
			}
			start := time.Now()
			_, errs[index] = reader.Read(ctx)
			elapsed[index] = time.Since(start)
		}(index)
	}
	done := make(chan struct{})
	go func() {
		group.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("50 parallel Read did not return within 10s")
	}
	for index := range callers {
		if index%2 == 1 {
			if errs[index] == nil {
				t.Errorf("caller %d: canceled Read error = nil, want cancel", index)
			}
			if elapsed[index] > 300*time.Millisecond {
				t.Errorf("caller %d: canceled Read took %v, want < 300ms", index, elapsed[index])
			}
		} else if errs[index] != nil {
			t.Errorf("caller %d: Read error = %v, want success", index, errs[index])
		}
	}
}

func TestSignalPolicyAllows(t *testing.T) {
	t.Parallel()

	policy := NewSignalPolicy([]string{"sleep", "/usr/bin/make"})
	if !policy.Allows("/usr/bin/sleep", "sleep") {
		t.Error("name match failed")
	}
	if !policy.Allows("/usr/bin/make", "make") {
		t.Error("path match failed")
	}
	if !policy.Allows("/usr/bin/make (deleted)", "make") {
		t.Error("deleted suffix must be stripped")
	}
	if policy.Allows("/usr/bin/sshd", "sshd") {
		t.Error("sshd must not be allowed")
	}
	if NewSignalPolicy(nil).Allows("/usr/bin/sleep", "sleep") {
		t.Error("empty policy must deny everything")
	}
}

func TestSignalProtected(t *testing.T) {
	t.Parallel()

	reader := NewReader(t.TempDir())
	err := reader.Signal(t.Context(), 1, syscall.SIGTERM, 1, NewSignalPolicy([]string{"systemd"}))
	if !errors.Is(err, ErrSignalProtected) {
		t.Fatalf("Signal(pid 1) = %v, want ErrSignalProtected", err)
	}
}

func TestSignalNotAllowed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pidDir := filepath.Join(root, "42")
	if err := os.Mkdir(pidDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stat := "42 (sleep) S " + strings.Repeat("0 ", 18) + "100\n"
	if err := os.WriteFile(filepath.Join(pidDir, "stat"), []byte(stat), 0o600); err != nil {
		t.Fatalf("write stat: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pidDir, "comm"), []byte("sleep\n"), 0o600); err != nil {
		t.Fatalf("write comm: %v", err)
	}
	reader := &Reader{procRoot: root, kill: func(int, syscall.Signal) error { return nil }}
	err := reader.Signal(t.Context(), 42, syscall.SIGTERM, 100, NewSignalPolicy(nil))
	if !errors.Is(err, ErrSignalNotAllowed) {
		t.Fatalf("Signal() = %v, want ErrSignalNotAllowed", err)
	}
}

func TestSignalChanged(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pidDir := filepath.Join(root, "42")
	if err := os.Mkdir(pidDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stat := "42 (sleep) S " + strings.Repeat("0 ", 18) + "100\n"
	if err := os.WriteFile(filepath.Join(pidDir, "stat"), []byte(stat), 0o600); err != nil {
		t.Fatalf("write stat: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pidDir, "comm"), []byte("sleep\n"), 0o600); err != nil {
		t.Fatalf("write comm: %v", err)
	}
	reader := &Reader{procRoot: root, kill: func(int, syscall.Signal) error { return nil }}
	err := reader.Signal(t.Context(), 42, syscall.SIGTERM, 999, NewSignalPolicy([]string{"sleep"}))
	if !errors.Is(err, ErrSignalChanged) {
		t.Fatalf("Signal() = %v, want ErrSignalChanged", err)
	}
}

func TestSignalSendsConfiguredSignal(t *testing.T) {
	t.Parallel()

	pid := os.Getpid()
	stat, err := readStat(filepath.Join(DefaultRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		t.Fatalf("read own stat: %v", err)
	}
	comm, err := readComm(filepath.Join(DefaultRoot, strconv.Itoa(pid), "comm"))
	if err != nil {
		t.Fatalf("read own comm: %v", err)
	}
	var gotPID int
	var gotSignal syscall.Signal
	reader := &Reader{procRoot: DefaultRoot, kill: func(pid int, sig syscall.Signal) error {
		gotPID, gotSignal = pid, sig
		return nil
	}}
	if err := reader.Signal(t.Context(), pid, syscall.SIGKILL, stat.startTicks,
		NewSignalPolicy([]string{comm})); err != nil {
		t.Fatalf("Signal() error = %v", err)
	}
	if gotPID != pid || gotSignal != syscall.SIGKILL {
		t.Errorf("kill = (%d, %v), want (%d, SIGKILL)", gotPID, gotSignal, pid)
	}
}

// TestSignalUnsupportedSignals проверяет, что всё кроме SIGTERM/SIGKILL
// отклоняется до чтения procfs: kill-шов не вызывается, процесс не тронут.
func TestSignalUnsupportedSignals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		sig  syscall.Signal
	}{
		{name: "HUP", sig: syscall.SIGHUP},
		{name: "INT", sig: syscall.SIGINT},
		{name: "QUIT", sig: syscall.SIGQUIT},
		{name: "USR1", sig: syscall.SIGUSR1},
		{name: "USR2", sig: syscall.SIGUSR2},
		{name: "CONT", sig: syscall.SIGCONT},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int64
			reader := &Reader{procRoot: t.TempDir(), kill: func(int, syscall.Signal) error {
				calls.Add(1)

				return nil
			}}
			err := reader.Signal(t.Context(), 42, tc.sig, 0, NewSignalPolicy([]string{"sleep"}))
			if !errors.Is(err, ErrSignalUnsupported) {
				t.Fatalf("Signal(%v) = %v, want ErrSignalUnsupported", tc.sig, err)
			}
			if got := calls.Load(); got != 0 {
				t.Errorf("kill calls = %d, want 0: процесс не должен быть тронут", got)
			}
		})
	}
}

// TestSignalPermission проверяет маппинг EPERM ядра в ErrSignalPermission,
// а не проброс сырой ошибки syscall.
func TestSignalPermission(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeProcess(t, process{pid: 42, name: "sleep", args: []string{"sleep"}, state: "S"})

	reader := &Reader{procRoot: tree.root, kill: func(int, syscall.Signal) error {
		return syscall.EPERM
	}}
	err := reader.Signal(t.Context(), 42, syscall.SIGTERM, 0, NewSignalPolicy([]string{"sleep"}))
	if !errors.Is(err, ErrSignalPermission) {
		t.Fatalf("Signal() = %v, want ErrSignalPermission", err)
	}
}

// TestSignalCanceledContext проверяет, что отменённый ctx останавливает
// сигнальный путь до kill: шов не вызывается, возвращается отмена.
func TestSignalCanceledContext(t *testing.T) {
	t.Parallel()

	tree := newProcTree(t)
	tree.writeProcess(t, process{pid: 42, name: "sleep", args: []string{"sleep"}, state: "S"})

	var calls atomic.Int64
	reader := &Reader{procRoot: tree.root, kill: func(int, syscall.Signal) error {
		calls.Add(1)

		return nil
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := reader.Signal(ctx, 42, syscall.SIGTERM, 0, NewSignalPolicy([]string{"sleep"}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Signal(canceled ctx) = %v, want context.Canceled", err)
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("kill calls = %d, want 0: отмена должна быть до сигнала", got)
	}
}
