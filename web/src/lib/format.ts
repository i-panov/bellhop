const startedAtFormat = new Intl.DateTimeFormat("ru-RU", {
	dateStyle: "short",
	timeStyle: "medium",
});

const runStatusLabels = new Map<string, string>([
	["running", "Выполняется"],
	["success", "Успешно"],
	["failed", "Ошибка"],
	["timeout", "Таймаут"],
	["canceled", "Отменён"],
]);

const runStatusTones = new Map<string, string>([
	["running", "text-sky-300"],
	["success", "text-emerald-400"],
	["failed", "text-rose-400"],
	["timeout", "text-amber-300"],
	["canceled", "text-slate-400"],
]);

// Русская подпись статуса запуска; неизвестный статус не должен показывать
// пользователю сырое английское значение.
export function runStatusLabel(status: string): string {
	return runStatusLabels.get(status) ?? "Неизвестно";
}

export function runStatusTone(status: string): string {
	return runStatusTones.get(status) ?? "text-slate-400";
}

// formatDuration возвращает человеческую длительность запуска; у незавершённого
// запуска finishedAt нулевой, поэтому показываем прочерк.
export function formatDuration(startedAt: string, finishedAt: string): string {
	const start = Date.parse(startedAt);
	const end = Date.parse(finishedAt);
	if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) {
		return "—";
	}
	const total = Math.round((end - start) / 1000);
	if (total < 0) {
		return "—";
	}
	const seconds = total % 60;
	const minutes = Math.floor(total / 60) % 60;
	const hours = Math.floor(total / 3600);
	if (hours > 0) {
		return `${hours} ч ${minutes} мин`;
	}
	if (minutes > 0) {
		return `${minutes} мин ${seconds} с`;
	}
	return `${seconds} с`;
}

export function formatStartedAt(value: string): string {
	const at = Date.parse(value);
	if (!Number.isFinite(at) || at <= 0) {
		return "—";
	}
	return startedAtFormat.format(at);
}

// parseArgs превращает строку формы «--fast, /srv, x» в массив аргументов:
// запятая — разделитель, пустые элементы отбрасываются.
export function parseArgs(text: string): string[] {
	const args: string[] = [];
	for (const part of text.split(",")) {
		const trimmed = part.trim();
		if (trimmed !== "") {
			args.push(trimmed);
		}
	}
	return args;
}

export function formatArgs(args: string[]): string {
	return args.join(", ");
}

const clockFormat = new Intl.DateTimeFormat("ru-RU", {
	timeStyle: "medium",
});

const numberFormats = new Map<number, Intl.NumberFormat>();

const byteUnits = ["Б", "КБ", "МБ", "ГБ", "ТБ"] as const;

// formatNumber — единый русский формат чисел: запятая как разделитель,
// не больше запрошенного числа дробных знаков.
export function formatNumber(value: number, fractionDigits = 0): string {
	if (!Number.isFinite(value)) {
		return "—";
	}
	let format = numberFormats.get(fractionDigits);
	if (format === undefined) {
		format = new Intl.NumberFormat("ru-RU", {
			maximumFractionDigits: fractionDigits,
		});
		numberFormats.set(fractionDigits, format);
	}
	return format.format(value);
}

// formatBytes переводит байты в двоичные единицы (1 КБ = 1024 Б).
export function formatBytes(bytes: number): string {
	if (!Number.isFinite(bytes) || bytes < 0) {
		return "—";
	}
	let value = bytes;
	let unit = 0;
	while (value >= 1024 && unit < byteUnits.length - 1) {
		value /= 1024;
		unit += 1;
	}
	return `${formatNumber(value, unit === 0 ? 0 : 1)} ${byteUnits[unit]}`;
}

// formatUptime — компактная длительность аптайма: «3 д 4 ч».
export function formatUptime(totalSeconds: number): string {
	if (!Number.isFinite(totalSeconds) || totalSeconds < 0) {
		return "—";
	}
	const seconds = Math.floor(totalSeconds);
	const days = Math.floor(seconds / 86_400);
	const hours = Math.floor((seconds % 86_400) / 3600);
	const minutes = Math.floor((seconds % 3600) / 60);
	if (days > 0) {
		return `${formatNumber(days)} д ${formatNumber(hours)} ч`;
	}
	if (hours > 0) {
		return `${formatNumber(hours)} ч ${formatNumber(minutes)} мин`;
	}
	if (minutes > 0) {
		return `${formatNumber(minutes)} мин`;
	}
	return `${formatNumber(seconds)} с`;
}

// formatClock — время последнего замера без даты: на дашборде оно и так
// относится к сегодняшнему дню.
export function formatClock(value: string): string {
	const at = Date.parse(value);
	if (!Number.isFinite(at)) {
		return "—";
	}
	return clockFormat.format(at);
}
