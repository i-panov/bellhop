// Package procs собирает список процессов хоста из procfs по запросу.
package procs

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"bellhop/internal/metrics"
)

// Пределы и умолчания чтения procfs.
const (
	// DefaultRoot — корень procfs в рабочей системе.
	DefaultRoot = "/proc"
	// defaultPause — выдержка между двумя срезами: за неё набегает заметный
	// прирост тиков CPU, а запрос остаётся быстрым.
	defaultPause = 200 * time.Millisecond
	// cmdlineMax — предел длины командной строки в ответе API в символах.
	cmdlineMax = 200
	// topLimit — сколько процессов отдаётся в каждом списке.
	topLimit = 10
	// kibiByte — размер кибибайта, в котором /proc/<pid>/status отдаёт VmRSS.
	kibiByte = 1024
	// percentScale — множитель доли CPU в проценты.
	percentScale = 100
	// cpuRound — во сколько раз округляется доля CPU (до десятых).
	cpuRound = 10
	// Индексы utime/stime и cutime/cstime среди полей /proc/<pid>/stat после
	// comm: comm может содержать пробелы и скобки, поэтому поля считаются от
	// последней закрывающей скобки.
	statUtimeIndex  = 11
	statStimeIndex  = 12
	statCutimeIndex = 13
	statCstimeIndex = 14
	// statStartTimeIndex — starttime в полях после comm.
	statStartTimeIndex = 19
)

// Ошибки разбора строк procfs; в рабочей системе они означают, что формат
// ядра не совпал с ожидаемым, а не сбой доступа.
var (
	// errMalformedStat — в строке stat нет закрывающей скобки comm.
	errMalformedStat = errors.New("malformed stat: no comm closing")
	// errShortStat — в строке stat меньше обязательных полей.
	errShortStat = errors.New("malformed stat: too few fields")
)

// Entry — процесс в ответе API.
type Entry struct {
	// PID — идентификатор процесса.
	PID int `json:"pid"`
	// Name — имя из comm: короткое, без аргументов. Для потоков ядра это
	// единственное осмысленное имя.
	Name string `json:"name"`
	// Cmdline — аргументы командной строки через пробел, не длиннее 200
	// символов. У потоков ядра и зомби поле пустое: показывать надо Name.
	Cmdline string `json:"cmdline"`
	// CPU — доля суммарных тиков CPU хоста за выдержку между срезами в
	// процентах: на многоядерной машине одно ядро даёт 100/N.
	CPU float64 `json:"cpu"`
	// RSS — резидентная память в байтах; у потоков ядра ноль.
	RSS uint64 `json:"rss"`
	// State — состояние процесса из stat: R, S, D, Z и так далее.
	State string `json:"state"`
	// StartTicks — время старта из stat: нужно, чтобы не убить процесс,
	// занявший тот же PID после завершения исходного.
	StartTicks uint64 `json:"startTicks"`
	// Exe — путь executable из /proc/<pid>/exe; наружу не отдаётся, по нему
	// проверяется allowlist.
	Exe string `json:"-"`
	// Killable — разрешён ли сигнал политикой; заполняет HTTP-слой.
	Killable bool `json:"killable"`
	// Self — это процесс самой панели.
	Self bool `json:"self"`
}

// List — срез процессов на момент GeneratedAt. TopCPU и TopRAM — разные
// сортировки одного и того же среза: процесс может стоять в обоих списках.
type List struct {
	// GeneratedAt — момент, к которому относятся оба среза procfs.
	GeneratedAt time.Time `json:"generatedAt"`
	// TopCPU — до десяти процессов с наибольшей долей CPU.
	TopCPU []Entry `json:"topCPU"` //nolint:tagliatelle // контракт API: ключ topCPU, а не topCpu.
	// TopRAM — до десяти процессов с наибольшим RSS. Потоки ядра попадают
	// в срез с нулевым RSS и вытесняются обычными процессами.
	TopRAM []Entry `json:"topRAM"` //nolint:tagliatelle // контракт API: ключ topRAM, а не topRam.
}

// cloneList копирует срезы списка: читатели не делят backing array с кэшем.
func cloneList(list List) List {
	return List{
		GeneratedAt: list.GeneratedAt,
		TopCPU:      append([]Entry(nil), list.TopCPU...),
		TopRAM:      append([]Entry(nil), list.TopRAM...),
	}
}

// Reader — источник списка процессов. Он ничего не опрашивает в фоне: срез
// считается только по вызову Read, а параллельные вызовы склеиваются в один.
type Reader struct {
	// procRoot — корень procfs; в тестах подменяется синтетическим деревом.
	procRoot string
	// pause — выдержка между двумя срезами; ноль отключает паузу в тестах.
	pause time.Duration
	// afterFirst — тестовый шов: вызывается между срезами, чтобы подменить
	// дерево procfs и проверить прирост тиков или исчезновение процесса.
	afterFirst func()
	// mu сериализует срезы: второй запрос ждёт свежий результат первого,
	// а не читает procfs заново.
	mu sync.Mutex
	// generation растёт после каждого среза: вызывающий, пришедший до его
	// начала, после ожидания получает готовый результат.
	generation atomic.Uint64
	// cached — результат последнего среза вместе с ошибкой.
	cached    List
	cachedErr error
	hasCache  bool
	// kill — тестовый шов для сигналов; nil означает syscall.Kill.
	kill func(pid int, sig syscall.Signal) error
}

// NewReader возвращает читатель procfs. Пустой root означает DefaultRoot;
// период выдержки между срезами — 200 мс.
func NewReader(root string) *Reader {
	if root == "" {
		root = DefaultRoot
	}

	return &Reader{procRoot: root, pause: defaultPause, kill: syscall.Kill}
}

// Read собирает срез процессов. Параллельные вызовы сериализуются: пока один
// читает procfs, остальные ждут и получают тот же свежий результат.
func (rd *Reader) Read(ctx context.Context) (List, error) {
	generation := rd.generation.Load()
	if err := rd.lock(ctx); err != nil {
		return List{}, err
	}
	defer rd.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return List{}, fmt.Errorf("read processes: %w", err)
	}
	// Пока этот вызов ждал мьютекс, другой уже сделал срез: отдаём копию.
	if rd.hasCache && rd.generation.Load() != generation {
		return cloneList(rd.cached), rd.cachedErr
	}
	list, err := rd.collect(ctx)
	if err != nil {
		return List{}, err
	}
	rd.cached, rd.cachedErr, rd.hasCache = list, err, true
	rd.generation.Add(1)

	return cloneList(list), nil
}

// lockPollInterval — пауза между попытками взять мьютекс без горутины:
// отмена запроса замечается за единицы миллисекунд, а не ждёт чужой срез.
const lockPollInterval = 5 * time.Millisecond

// lock берёт мьютекс с уважением к отмене: sync.Mutex сам не отменяется, а
// запрос не должен висеть в очереди за чужим срезом.
func (rd *Reader) lock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("read processes: %w", err)
	}
	for {
		if rd.mu.TryLock() {
			// Отмена пришла одновременно с захватом: мьютекс отдаём
			// обратно, чтобы не держать чужую очередь.
			if err := ctx.Err(); err != nil {
				rd.mu.Unlock()

				return fmt.Errorf("read processes: %w", err)
			}

			return nil
		}
		timer := time.NewTimer(lockPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()

			return fmt.Errorf("read processes: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

// collect делает два среза procfs с выдержкой pause и считает долю CPU по
// приросту тиков.
func (rd *Reader) collect(ctx context.Context) (List, error) {
	root := rd.procRoot
	if root == "" {
		root = DefaultRoot
	}
	before, err := readCPUTotal(filepath.Join(root, "stat"))
	if err != nil {
		return List{}, err
	}
	ticks, err := readTicks(ctx, root)
	if err != nil {
		return List{}, err
	}
	if rd.afterFirst != nil {
		rd.afterFirst()
	}
	if err := pauseContext(ctx, rd.pause); err != nil {
		return List{}, err
	}
	after, err := readCPUTotal(filepath.Join(root, "stat"))
	if err != nil {
		return List{}, err
	}
	var totalDelta uint64
	if after > before {
		totalDelta = after - before
	}
	entries, err := collectEntries(ctx, root, ticks, totalDelta)
	if err != nil {
		return List{}, err
	}

	return List{
		GeneratedAt: time.Now(),
		TopCPU:      topBy(entries, compareCPU),
		TopRAM:      topBy(entries, compareRSS),
	}, nil
}

// collectEntries собирает второй срез по списку PID первого. Процессы,
// появившиеся во время выдержки, пропускаются: прироста тиков для них нет.
func collectEntries(ctx context.Context, root string, first map[int]uint64, totalDelta uint64) ([]Entry, error) {
	entries := make([]Entry, 0, len(first))
	for pid, tick := range first {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("read processes: %w", err)
		}
		entry, ok := readEntry(root, pid, tick, totalDelta)
		if !ok {
			continue
		}
		entries = append(entries, entry)
	}

	return entries, nil
}

// readEntry читает второй срез одного процесса. ok = false означает, что
// процесс исчез между срезами или его файлы недоступны: такой PID
// пропускается, а не роняет весь список.
func readEntry(root string, pid int, before, totalDelta uint64) (Entry, bool) {
	dir := filepath.Join(root, strconv.Itoa(pid))
	name, err := readComm(filepath.Join(dir, "comm"))
	if err != nil {
		return Entry{}, false
	}
	stat, err := readStat(filepath.Join(dir, "stat"))
	if err != nil {
		return Entry{}, false
	}
	status, err := readProcFile(filepath.Join(dir, "status"))
	if err != nil {
		return Entry{}, false
	}
	rawCmdline, cmdlineErr := readProcFile(filepath.Join(dir, "cmdline"))
	if cmdlineErr != nil {
		rawCmdline = nil
	}
	exe, _ := os.Readlink(filepath.Join(dir, "exe")) //nolint:errcheck // exe опционален: ошибка означает пустое поле.

	return Entry{
		PID:        pid,
		Name:       name,
		Cmdline:    formatCmdline(rawCmdline),
		CPU:        cpuPercent(before, stat.ticks, totalDelta),
		RSS:        parseRSS(status),
		State:      stat.state,
		StartTicks: stat.startTicks,
		Exe:        exe,
	}, true
}

// statSample — поля /proc/<pid>/stat, нужные списку процессов.
type statSample struct {
	state      string
	ticks      uint64
	startTicks uint64
}

// readStat читает и разбирает строку stat одного процесса.
func readStat(path string) (statSample, error) {
	data, err := readProcFile(path)
	if err != nil {
		return statSample{}, err
	}

	return parseStat(data)
}

// parseStat разбирает /proc/<pid>/stat. comm может содержать пробелы и
// скобки, поэтому поля считаются после последней закрывающей скобки.
func parseStat(data []byte) (statSample, error) {
	_, after, found := strings.CutLast(string(data), ")")
	if !found {
		return statSample{}, errMalformedStat
	}
	fields := strings.Fields(after)
	if len(fields) <= statStimeIndex {
		return statSample{}, errShortStat
	}
	// В настоящем /proc/<pid>/stat есть и cutime/cstime — время завершившихся
	// детей: без него TopCPU не видит форкающие процессы. Синтетические
	// фикстуры могут быть короче, поэтому суммируем доступные поля.
	last := min(len(fields)-1, statCstimeIndex)
	ticks := uint64(0)
	for index := statUtimeIndex; index <= last; index++ {
		value, err := strconv.ParseUint(fields[index], 10, 64)
		if err != nil {
			return statSample{}, fmt.Errorf("parse stat field %d: %w", index, err)
		}
		ticks += value
	}
	startTicks := uint64(0)
	if len(fields) > statStartTimeIndex {
		value, err := strconv.ParseUint(fields[statStartTimeIndex], 10, 64)
		if err != nil {
			return statSample{}, fmt.Errorf("parse starttime: %w", err)
		}
		startTicks = value
	}

	return statSample{state: fields[0], ticks: ticks, startTicks: startTicks}, nil
}

// readComm читает короткое имя процесса.
func readComm(path string) (string, error) {
	data, err := readProcFile(path)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(data)), nil
}

// readTicks собирает utime+stime каждого процесса перед выдержкой.
func readTicks(ctx context.Context, root string) (map[int]uint64, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read procfs %s: %w", root, err)
	}
	ticks := make(map[int]uint64, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("read processes: %w", err)
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		stat, err := readStat(filepath.Join(root, entry.Name(), "stat"))
		if err != nil {
			// Процесс исчез между листингом и чтением: прироста не будет.
			continue
		}
		ticks[pid] = stat.ticks
	}

	return ticks, nil
}

// readCPUTotal читает суммарные тики CPU из stat корня procfs.
func readCPUTotal(path string) (uint64, error) {
	data, err := readProcFile(path)
	if err != nil {
		return 0, fmt.Errorf("read cpu stat: %w", err)
	}
	times, err := metrics.ParseCPU(bytes.NewReader(data))
	if err != nil {
		return 0, fmt.Errorf("parse cpu stat: %w", err)
	}

	return times.Total, nil
}

// readProcFile читает файл procfs; путь строится только из корня procfs.
func readProcFile(path string) ([]byte, error) {
	//nolint:gosec // G304: путь строится из корня procfs, а не из ввода клиента.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	return data, nil
}

// parseRSS достаёт VmRSS из /proc/<pid>/status и переводит его в байты.
// Отсутствующая или испорченная строка даёт ноль: у потоков ядра её нет.
func parseRSS(data []byte) uint64 {
	for line := range strings.Lines(string(data)) {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kib, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0
		}

		return kib * kibiByte
	}

	return 0
}

// formatCmdline склеивает NUL-разделённые аргументы через пробел и обрезает
// результат до cmdlineMax символов.
func formatCmdline(raw []byte) string {
	text := strings.TrimRight(string(raw), "\x00")
	if text == "" {
		return ""
	}
	args := strings.Split(text, "\x00")

	return truncateCmdline(strings.Join(args, " "))
}

// truncateCmdline обрезает командную строку до cmdlineMax символов, не
// разрывая многобайтовые символы.
func truncateCmdline(cmdline string) string {
	if len(cmdline) <= cmdlineMax {
		return cmdline
	}
	runes := []rune(cmdline)
	if len(runes) <= cmdlineMax {
		return cmdline
	}

	return string(runes[:cmdlineMax])
}

// cpuPercent считает долю процесса в приросте суммарных тиков CPU и
// округляет её до десятых.
func cpuPercent(before, after, totalDelta uint64) float64 {
	if totalDelta == 0 || after <= before {
		return 0
	}
	percent := percentScale * float64(after-before) / float64(totalDelta)

	return math.Round(percent*cpuRound) / cpuRound
}

// topBy сортирует копию среза по compare и отдаёт первые topLimit записей.
// Равные значения упорядочиваются по PID: ответ не должен зависеть от
// случайного порядка обхода map.
func topBy(entries []Entry, compare func(left, right Entry) int) []Entry {
	sorted := slices.Clone(entries)
	slices.SortFunc(sorted, func(left, right Entry) int {
		if order := compare(left, right); order != 0 {
			return order
		}

		return cmp.Compare(left.PID, right.PID)
	})

	return sorted[:min(len(sorted), topLimit)]
}

// compareCPU упорядочивает процессы по убыванию доли CPU.
//
//nolint:gocritic // Entry сравнивается по значению для slices.SortFunc.
func compareCPU(left, right Entry) int {
	return cmp.Compare(right.CPU, left.CPU)
}

// compareRSS упорядочивает процессы по убыванию резидентной памяти.
//
//nolint:gocritic // Entry сравнивается по значению для slices.SortFunc.
func compareRSS(left, right Entry) int {
	return cmp.Compare(right.RSS, left.RSS)
}

// pauseContext ждёт выдержку между срезами, прерываясь по отмене контекста.
func pauseContext(ctx context.Context, pause time.Duration) error {
	if pause <= 0 {
		return nil
	}
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("proc sample pause: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}
