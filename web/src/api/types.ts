export type Session = {
	deviceName: string;
	deviceId: number;
	// hasPasskey — у текущего устройства есть хотя бы один passkey.
	hasPasskey?: boolean;
};

export type Snapshot = {
	at: string;
	cpu: number;
	load1: number;
	load5: number;
	load15: number;
	memTotal: number;
	memUsed: number;
	swapTotal: number;
	swapUsed: number;
	tempC: number;
	// tempOk === false — датчик температуры не найден: показываем «—», а не 0 °C.
	tempOk?: boolean;
	diskUsed: number;
	diskTotal: number;
	uptimeSec: number;
};

// Point — точка истории метрик, зеркало metrics.Point бэкенда.
export type Point = {
	at: string;
	cpu: number;
	memUsed: number;
	memTotal: number;
	tempC: number;
	diskUsed: number;
	diskTotal: number;
	load1: number;
	// Бэкенд кладёт в бакетные точки максимумы за окно; старые ответы
	// могут их не содержать, поэтому поля опциональны.
	cpuMax?: number;
	tempMax?: number;
};

// Script — запись реестра. kind всегда "path": скрипт — это исполняемый
// файл в папке скриптов, inline-команды бэкенд отклоняет (422).
export type Script = {
	id: number;
	name: string;
	description: string;
	kind: "path";
	path: string;
	args: string[];
	timeoutSec: number;
	requireConfirm: boolean;
	dangerous: boolean;
	notify: boolean;
	group: string;
	enabled: boolean;
};

// ScriptFile — исполняемый файл, который сервер разрешает выбрать.
export type ScriptFile = {
	name: string;
	path: string;
	target?: string;
	size: number;
	modifiedAt: string;
};

// ScriptFileList — содержимое папки скриптов.
export type ScriptFileList = {
	dir: string;
	files: ScriptFile[];
};

export type Run = {
	id: number;
	scriptId: number;
	status: "running" | "success" | "failed" | "timeout" | "canceled";
	exitCode: number;
	startedAt: string;
	finishedAt: string;
	device: string;
};

// ActiveRun — запуск, который выполняется прямо сейчас; зеркало
// activeRunBody из GET /api/runs/active. startedAt — время в UTC.
export type ActiveRun = {
	scriptId: number;
	runId: number;
	scriptName: string;
	startedAt: string;
};

export type Container = {
	id: string;
	name: string;
	image: string;
	state: string;
	health: string;
	project: string;
	cpu: number;
	memUsed: number;
	memMax: number;
	// ports — уже отформатированные бэкендом строки host:container/proto.
	ports: string[];
	// createdAt — время создания контейнера в UTC.
	createdAt: string;
};

// Device — подключённое устройство. Бэкенд отдаёт только активные сессии;
// lastSeen — время последней активности в UTC.
export type Device = {
	id: number;
	name: string;
	lastSeen: string;
	// self — текущее устройство этой сессии. Бэкенд сам помечает свою
	// строку, поэтому интерфейсу не нужно сравнивать имена.
	self: boolean;
};

export type SubsystemStatus = "ok" | "unavailable" | "disabled";

// PanelSettings — изменяемые настройки панели. Ответ может содержать и другие
// ключи: сервер добавляет их по мере появления новых настроек, клиент читает
// только известные поля.
export type PanelSettings = {
	metricsIntervalSec: number;
};

// ProcessEntry — процесс в списке /api/processes. cpu — процент от всего CPU
// хоста (одно занятое ядро из N даёт 100/N), rss — резидентная память в байтах.
export type ProcessEntry = {
	pid: number;
	name: string;
	cmdline: string;
	cpu: number;
	rss: number;
	state: string;
	startTicks: number;
	killable: boolean;
	self: boolean;
};

// ProcessList — два среза одного и того же списка процессов: по CPU и по
// памяти. Бэкенд считает его по запросу и отдаёт не больше десяти строк.
export type ProcessList = {
	generatedAt: string;
	topCPU: ProcessEntry[];
	topRAM: ProcessEntry[];
};

// SensorTemp — температура одного датчика. series — имя серии для истории;
// label — короткая подпись из sysfs (например, «Package id 0»).
export type SensorTemp = {
	series: string;
	label: string;
	value: number;
};

// SensorNet — скорость интерфейса в байтах в секунду. loopback есть только у
// петлевых интерфейсов: их интерфейс по умолчанию прячет.
export type SensorNet = {
	iface: string;
	rxBps: number;
	txBps: number;
	loopback?: boolean;
};

// SensorDisk — занятое и общее место точки монтирования в байтах.
export type SensorDisk = {
	mount: string;
	usedBytes: number;
	totalBytes: number;
};

// SensorPing — результат проверки доступности: rttMs имеет смысл только при ok.
export type SensorPing = {
	target: string;
	rttMs: number;
	ok: boolean;
};

// SensorSmart — температура накопителя по данным SMART.
export type SensorSmart = {
	device: string;
	tempC: number;
	serial?: string;
	model?: string;
	kind: "ssd" | "hdd" | "unknown";
	label?: string;
};

// SensorsSnapshot — снимок всех датчиков. Массивы всегда приходят (пустые, если
// датчиков нет); pi отсутствует, если vcgencmd недоступен.
export type SensorsSnapshot = {
	at: string;
	temperatures: SensorTemp[];
	network: SensorNet[];
	disks: SensorDisk[];
	pings: SensorPing[];
	smart: SensorSmart[];
	pi?: { throttled: number };
};

// SensorPoint — точка истории одной серии датчика, зеркало seriesPoint бэкенда.
export type SensorPoint = {
	at: string;
	value: number;
};

// Health — публичный статус панели. Секретов в ответе нет: версия и состояние
// необязательных подсистем. subsystems может отсутствовать у старого сервера.
export type Health = {
	status: string;
	version: string;
	subsystems?: {
		docker?: SubsystemStatus;
		push?: SubsystemStatus;
		passkey?: SubsystemStatus;
	};
};
