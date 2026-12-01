export type Session = { deviceName: string; deviceId: number };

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

export type Script = {
	id: number;
	name: string;
	description: string;
	kind: "path" | "inline";
	path: string;
	inline: string;
	args: string[];
	workdir: string;
	envFile: string;
	timeoutSec: number;
	requireConfirm: boolean;
	dangerous: boolean;
	notify: boolean;
	group: string;
	enabled: boolean;
};

export type Run = {
	id: number;
	scriptId: number;
	status: "running" | "success" | "failed" | "timeout" | "canceled";
	exitCode: number;
	startedAt: string;
	finishedAt: string;
	device: string;
	ip: string;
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
