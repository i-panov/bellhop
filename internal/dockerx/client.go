// Package dockerx оборачивает Docker API в минимальный интерфейс панели.
package dockerx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"

	"bellhop/internal/errs"
)

// Action — действие над контейнером.
type Action string

const (
	// ActionStart запускает контейнер.
	ActionStart Action = "start"
	// ActionStop останавливает контейнер.
	ActionStop Action = "stop"
	// ActionRestart перезапускает контейнер.
	ActionRestart Action = "restart"
)

const (
	// composeProjectLabel — метка проекта Docker Compose.
	composeProjectLabel = "com.docker.compose.project"
	// stopTimeout — сколько секунд контейнеру даётся на мягкую остановку.
	stopTimeout = 10
	// availableTimeout — предел проверки доступности демона.
	availableTimeout = 2 * time.Second
	// statsTimeout — предел одного замера CPU/RAM.
	statsTimeout = 3 * time.Second
	// statsWorkers — сколько замеров stats идут параллельно: один висящий
	// демон не должен выстраивать весь список в очередь.
	statsWorkers = 4
	// containersTimeout — общий дедлайн на весь список со статистикой:
	// 20 контейнеров по statsTimeout последовательно висели бы ~60с,
	// а параллельный опрос с этим капом укладывается примерно в 10с.
	containersTimeout = 10 * time.Second
)

// Container — контейнер в списке панели.
type Container struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Image     string    `json:"image"`
	State     string    `json:"state"`
	Health    string    `json:"health"`
	Project   string    `json:"project"`
	CPU       float64   `json:"cpu"`
	MemUsed   uint64    `json:"memUsed"`
	MemMax    uint64    `json:"memMax"`
	Ports     []string  `json:"ports"`
	CreatedAt time.Time `json:"createdAt"`
}

// API — то, что нужно панели от Docker. Logs отдаёт живой поток строк логов
// (docker logs -f); SnapshotLogger, если реализован, дополнительно умеет
// отдавать конечный снимок хвоста.
type API interface {
	// Containers возвращает все контейнеры со свежей статистикой.
	Containers(ctx context.Context) ([]Container, error)
	// Action выполняет действие над контейнером.
	Action(ctx context.Context, id string, action Action) error
	// Logs открывает поток логов контейнера, начиная с последних tail строк.
	Logs(ctx context.Context, id string, tail int) (io.ReadCloser, error)
	// Available сообщает, отвечает ли демон Docker.
	Available(ctx context.Context) bool
}

// SnapshotLogger — необязательное расширение API: конечный снимок логов без
// follow. Клиент SDK его реализует; фейкам достаточно Logs.
type SnapshotLogger interface {
	// LogsSnapshot отдаёт последние tail строк логов без follow.
	LogsSnapshot(ctx context.Context, id string, tail int) (io.ReadCloser, error)
}

// sdk — подмножество Docker SDK, которое использует клиент. Интерфейс
// отделяет обёртку от демона, чтобы тесты обходились без сокета.
type sdk interface {
	ContainerList(ctx context.Context, options container.ListOptions) ([]container.Summary, error)
	ContainerStatsOneShot(ctx context.Context, containerID string) (container.StatsResponseReader, error)
	ContainerInspect(ctx context.Context, containerID string) (container.InspectResponse, error)
	ContainerStart(ctx context.Context, containerID string, options container.StartOptions) error
	ContainerStop(ctx context.Context, containerID string, options container.StopOptions) error
	ContainerRestart(ctx context.Context, containerID string, options container.StopOptions) error
	ContainerLogs(ctx context.Context, containerID string, options container.LogsOptions) (io.ReadCloser, error)
	Ping(ctx context.Context) (types.Ping, error)
}

// *client.Client — эталонная реализация sdk.
var _ sdk = (*client.Client)(nil)

// Client реализует API поверх официального Docker SDK.
type Client struct {
	sdk sdk
}

// New подключается к демону по хосту сокета с согласованием версии API.
// Соединение устанавливается лениво: недоступный демон виден через Available,
// а не через ошибку конструктора.
func New(host string) (*Client, error) {
	opts := []client.Opt{client.WithAPIVersionNegotiation()}
	if host != "" {
		opts = append(opts, client.WithHost(host))
	}
	cli, err := client.NewClientWithOpts(opts...)
	if err != nil {
		return nil, fmt.Errorf("docker client: %w", err)
	}

	return &Client{sdk: cli}, nil
}

// Containers возвращает все контейнеры, отсортированные по проекту и имени.
// Статистика снимается только с запущенных контейнеров: её отсутствие даёт
// нули, а не ошибку всего списка.
func (cl *Client) Containers(ctx context.Context) ([]Container, error) {
	items, err := cl.sdk.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	out := make([]Container, 0, len(items))
	for index := range items {
		item := &items[index]
		out = append(out, Container{
			ID:        item.ID,
			Name:      containerName(item.Names),
			Image:     item.Image,
			State:     item.State,
			Health:    healthOf(item.Status),
			Project:   item.Labels[composeProjectLabel],
			Ports:     formatPorts(item.Ports),
			CreatedAt: time.Unix(item.Created, 0).UTC(),
		})
	}
	// Замеры stats идут параллельно с bounded concurrency: каждый
	// висящий демон упирается в свой statsTimeout, а весь список — в общий
	// containersTimeout. Индексы запущенных контейнеров известны заранее,
	// воркеры пишут каждый в свою ячейку: гонки нет.
	running := make([]int, 0, len(items))
	for index := range items {
		if items[index].State == container.StateRunning {
			running = append(running, index)
		}
	}
	if len(running) > 0 {
		listCtx, cancel := context.WithTimeout(ctx, containersTimeout)
		defer cancel()
		sem := make(chan struct{}, statsWorkers)
		var group sync.WaitGroup
		for _, index := range running {
			group.Add(1)
			go func(index int) {
				defer group.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-listCtx.Done():
					return
				}
				// Один медленный контейнер не должен подвешивать весь список.
				statCtx, cancel := context.WithTimeout(listCtx, statsTimeout)
				defer cancel()
				cpu, memUsed, memMax := cl.stats(statCtx, items[index].ID)
				out[index].CPU, out[index].MemUsed, out[index].MemMax = cpu, memUsed, memMax
			}(index)
		}
		group.Wait()
	}
	sortContainers(out)

	return out, nil
}

// Action выполняет start, stop или restart. Неизвестное действие возвращает
// errs.ErrInvalid, ошибка демона — обёрнутую ошибку SDK.
func (cl *Client) Action(ctx context.Context, id string, action Action) error {
	switch action {
	case ActionStart:
		if err := cl.sdk.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
			return fmt.Errorf("start container %q: %w", id, err)
		}
	case ActionStop:
		if err := cl.sdk.ContainerStop(ctx, id, stopOptions()); err != nil {
			return fmt.Errorf("stop container %q: %w", id, err)
		}
	case ActionRestart:
		if err := cl.sdk.ContainerRestart(ctx, id, stopOptions()); err != nil {
			return fmt.Errorf("restart container %q: %w", id, err)
		}
	default:
		return fmt.Errorf("%w: action %q", errs.ErrInvalid, action)
	}

	return nil
}

// Logs открывает живой поток логов контейнера после последних tail строк.
func (cl *Client) Logs(ctx context.Context, id string, tail int) (io.ReadCloser, error) {
	return cl.openLogs(ctx, id, tail, true)
}

// LogsSnapshot отдаёт конечный хвост логов без follow.
func (cl *Client) LogsSnapshot(ctx context.Context, id string, tail int) (io.ReadCloser, error) {
	return cl.openLogs(ctx, id, tail, false)
}

// Available проверяет демон коротким ping с собственным таймаутом.
func (cl *Client) Available(ctx context.Context) bool {
	pingCtx, cancel := context.WithTimeout(ctx, availableTimeout)
	defer cancel()
	_, err := cl.sdk.Ping(pingCtx)

	return err == nil
}

// openLogs открывает логи и, если контейнер не TTY, демультиплексирует поток.
// Отсутствующий контейнер переводится в errs.ErrNotFound для HTTP-слоя.
func (cl *Client) openLogs(ctx context.Context, id string, tail int, follow bool) (io.ReadCloser, error) {
	info, err := cl.sdk.ContainerInspect(ctx, id)
	if err != nil {
		return nil, inspectError(id, err)
	}
	raw, err := cl.sdk.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     follow,
		Tail:       tailArg(tail),
	})
	if err != nil {
		return nil, logsError(id, err)
	}
	if info.Config != nil && info.Config.Tty {
		return raw, nil
	}

	return demuxLogs(raw), nil
}

// stats снимает один замер контейнера; любая ошибка означает нули.
func (cl *Client) stats(ctx context.Context, id string) (float64, uint64, uint64) {
	reader, err := cl.sdk.ContainerStatsOneShot(ctx, id)
	if err != nil || reader.Body == nil {
		return 0, 0, 0
	}
	defer func() {
		// Ошибка закрытия stats-потока не влияет на уже прочитанные данные.
		_ = reader.Body.Close() //nolint:errcheck // поток только читается.
	}()

	var stats container.StatsResponse
	if err := json.NewDecoder(reader.Body).Decode(&stats); err != nil {
		return 0, 0, 0
	}

	return cpuPercent(&stats), memoryUsage(&stats), stats.MemoryStats.Limit
}

// cpuPercent считает загрузку по официальной формуле Docker CLI с защитой от
// нулевых дельт и отсутствующего числа ядер.
func cpuPercent(stats *container.StatsResponse) float64 {
	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage) - float64(stats.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(stats.CPUStats.SystemUsage) - float64(stats.PreCPUStats.SystemUsage)
	if cpuDelta <= 0 || systemDelta <= 0 {
		return 0
	}
	online := float64(stats.CPUStats.OnlineCPUs)
	if online == 0 {
		online = float64(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if online == 0 {
		return 0
	}

	return cpuDelta / systemDelta * online * 100
}

// memoryUsage вычитает из потребления page cache, как это делает docker stats:
// в cgroup v2 он называется inactive_file, в cgroup v1 — cache.
func memoryUsage(stats *container.StatsResponse) uint64 {
	usage := stats.MemoryStats.Usage
	cache, found := stats.MemoryStats.Stats["inactive_file"]
	if !found {
		cache, found = stats.MemoryStats.Stats["cache"]
	}
	if found && cache < usage {
		return usage - cache
	}

	return usage
}

// healthOf достаёт health-статус из строки Status списка контейнеров.
// Контейнер без healthcheck не имеет статуса и получает пустую строку.
func healthOf(status string) string {
	switch {
	case strings.Contains(status, "(healthy)"):
		return "healthy"
	case strings.Contains(status, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(status, "(health: starting)"):
		return "starting"
	default:
		return ""
	}
}

// containerName берёт первое имя контейнера без ведущего слэша.
func containerName(names []string) string {
	if len(names) == 0 {
		return ""
	}

	return strings.TrimPrefix(names[0], "/")
}

// formatPorts печатает порты как host:container/proto; непроброшенный порт
// остаётся container/proto. Повторы и сортировка делают вывод стабильным.
func formatPorts(ports []container.Port) []string {
	out := make([]string, 0, len(ports))
	seen := make(map[string]struct{}, len(ports))
	for _, port := range ports {
		var text string
		if port.PublicPort != 0 {
			text = fmt.Sprintf("%d:%d/%s", port.PublicPort, port.PrivatePort, port.Type)
		} else {
			text = fmt.Sprintf("%d/%s", port.PrivatePort, port.Type)
		}
		if _, duplicate := seen[text]; duplicate {
			continue
		}
		seen[text] = struct{}{}
		out = append(out, text)
	}
	slices.Sort(out)

	return out
}

// sortContainers упорядочивает контейнеры по проекту и имени без учёта регистра.
func sortContainers(items []Container) {
	slices.SortFunc(items, func(left, right Container) int {
		if diff := strings.Compare(strings.ToLower(left.Project), strings.ToLower(right.Project)); diff != 0 {
			return diff
		}

		return strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
	})
}

// stopOptions задаёт десятисекундный таймаут мягкой остановки.
func stopOptions() container.StopOptions {
	timeout := stopTimeout

	return container.StopOptions{Timeout: &timeout}
}

// tailArg переводит число строк в параметр Tail API; неположительное значение
// означает весь доступный хвост.
func tailArg(tail int) string {
	if tail <= 0 {
		return "all"
	}

	return strconv.Itoa(tail)
}

// demuxLogs прокачивает мультиплексированный поток Docker в чистые строки:
// stdcopy снимает восьмибайтовые заголовки stdout/stderr.
func demuxLogs(src io.ReadCloser) io.ReadCloser {
	reader, writer := io.Pipe()
	var once sync.Once
	closeSrc := func() error {
		var err error
		once.Do(func() { err = src.Close() })

		return err
	}
	go func() {
		_, copyErr := stdcopy.StdCopy(writer, writer, src)
		closeErr := closeSrc()
		// CloseWithError сообщает ошибку только уже закрытому pipe; её некуда
		// вернуть, а ошибки копирования и закрытия уходят читателю.
		writer.CloseWithError(errors.Join(copyErr, closeErr))
	}()

	return &demuxReadCloser{
		Reader: reader,
		close: func() error {
			srcErr := closeSrc()
			readerErr := reader.Close()
			return errors.Join(srcErr, readerErr)
		},
	}
}

// demuxReadCloser закрывает исходный поток при Close, чтобы разблокировать копию.
type demuxReadCloser struct {
	io.Reader
	close func() error
}

func (d *demuxReadCloser) Close() error { return d.close() }

// inspectError переводит ошибку inspect в sentinel или обёртку.
func inspectError(id string, err error) error {
	if cerrdefs.IsNotFound(err) {
		return fmt.Errorf("%w: container %q", errs.ErrNotFound, id)
	}

	return fmt.Errorf("inspect container %q: %w", id, err)
}

// logsError переводит ошибку открытия логов в sentinel или обёртку.
func logsError(id string, err error) error {
	if cerrdefs.IsNotFound(err) {
		return fmt.Errorf("%w: container %q", errs.ErrNotFound, id)
	}

	return fmt.Errorf("open logs of container %q: %w", id, err)
}
