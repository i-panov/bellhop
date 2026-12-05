import { type ReactNode, useState } from "react";

import type {
	SensorDisk,
	SensorNet,
	SensorPing,
	SensorSmart,
	SensorsSnapshot,
	SensorTemp,
} from "../api/types";
import { useSensors } from "../hooks/useSensors";
import { formatBytes, formatNumber } from "../lib/format";
import { SensorHistoryCard } from "./SensorHistoryCard";
import type { TileTone } from "./Tile";

const cardClass = "rounded-xl border border-slate-800 bg-slate-900/60 p-4";
const sectionTitleClass = "text-xs uppercase tracking-wide text-slate-400";
const emptyClass = "text-sm text-slate-500";

const toneTextClasses = new Map<TileTone, string>([
	["ok", "text-emerald-300"],
	["warn", "text-amber-300"],
	["danger", "text-rose-400"],
]);

const toneBarClasses = new Map<TileTone, string>([
	["ok", "bg-emerald-500"],
	["warn", "bg-amber-400"],
	["danger", "bg-rose-500"],
]);

const neutralTextClass = "text-slate-200";

function toneText(tone: TileTone | undefined): string {
	return tone === undefined
		? neutralTextClass
		: (toneTextClasses.get(tone) ?? neutralTextClass);
}

function toneBar(tone: TileTone | undefined): string {
	return tone === undefined
		? "bg-emerald-500"
		: (toneBarClasses.get(tone) ?? "bg-emerald-500");
}

// Пороги совпадают с плитками обзора: сначала предупреждение, потом опасность.
function toneAbove(
	value: number,
	warn: number,
	danger: number,
): TileTone | undefined {
	if (value > danger) {
		return "danger";
	}
	if (value > warn) {
		return "warn";
	}
	return;
}

function percentOf(used: number, total: number): number {
	if (!Number.isFinite(used) || !Number.isFinite(total) || total <= 0) {
		return 0;
	}
	return Math.min(100, Math.max(0, (used / total) * 100));
}

function SensorCard({
	title,
	children,
}: {
	title: string;
	children: ReactNode;
}) {
	return (
		<section aria-label={title} className={cardClass}>
			<h3 className={sectionTitleClass}>{title}</h3>
			<div className="mt-2">{children}</div>
		</section>
	);
}

function TemperatureList({ items }: { items: SensorTemp[] }) {
	if (items.length === 0) {
		return <p className={emptyClass}>Датчиков температуры нет</p>;
	}
	return (
		<ul className="space-y-1.5">
			{items.map((item) => {
				const tone = toneAbove(item.value, 70, 80);
				return (
					<li
						key={item.series}
						data-tone={tone ?? "neutral"}
						className="flex items-center justify-between gap-2 text-sm"
					>
						<span className="truncate text-slate-300" title={item.series}>
							{item.label}
						</span>
						<span className={`shrink-0 tabular-nums ${toneText(tone)}`}>
							— {formatNumber(item.value, 1)} °C
						</span>
					</li>
				);
			})}
		</ul>
	);
}

function NetworkRow({ item }: { item: SensorNet }) {
	return (
		<li className="flex flex-wrap items-center justify-between gap-x-3 text-sm">
			<span className="font-mono text-slate-300">{item.iface}</span>
			<span className="text-xs tabular-nums text-slate-400">
				↓ {formatBytes(item.rxBps)}/с · ↑ {formatBytes(item.txBps)}/с
			</span>
		</li>
	);
}

function NetworkList({ items }: { items: SensorNet[] }) {
	const [showLoopback, setShowLoopback] = useState(false);
	if (items.length === 0) {
		return <p className={emptyClass}>Сетевых интерфейсов нет</p>;
	}
	const loopbacks = items.filter((item) => item.loopback === true);
	const visible = showLoopback
		? items
		: items.filter((item) => item.loopback !== true);
	return (
		<div className="space-y-2">
			<ul className="space-y-1.5">
				{visible.map((item) => (
					<NetworkRow key={item.iface} item={item} />
				))}
			</ul>
			{loopbacks.length === 0 ? null : (
				<button
					type="button"
					aria-expanded={showLoopback}
					onClick={() => setShowLoopback((previous) => !previous)}
					className="text-xs text-slate-500 hover:text-slate-200"
				>
					{showLoopback ? "скрыть loopback" : "показать loopback"}
				</button>
			)}
		</div>
	);
}

function DiskRow({ disk }: { disk: SensorDisk }) {
	const percent = percentOf(disk.usedBytes, disk.totalBytes);
	const tone = toneAbove(percent, 85, 95);
	return (
		<li data-tone={tone ?? "neutral"}>
			<div className="flex items-center justify-between gap-2 text-xs">
				<span className="font-mono text-slate-300">{disk.mount}</span>
				<span className={`tabular-nums ${toneText(tone)}`}>
					{formatNumber(percent)}%
				</span>
			</div>
			<div
				role="progressbar"
				aria-label={`Использование ${disk.mount}`}
				aria-valuemin={0}
				aria-valuemax={100}
				aria-valuenow={Math.round(percent)}
				className="mt-1 h-1.5 overflow-hidden rounded-full bg-slate-800"
			>
				<div
					className={`h-full rounded-full ${toneBar(tone)}`}
					style={{ width: `${percent}%` }}
				/>
			</div>
			<p className="mt-1 text-[11px] text-slate-500">
				{formatBytes(disk.usedBytes)} из {formatBytes(disk.totalBytes)}
			</p>
		</li>
	);
}

function DiskList({ items }: { items: SensorDisk[] }) {
	if (items.length === 0) {
		return <p className={emptyClass}>Дисков нет</p>;
	}
	// Самые заполненные — сверху: именно они требуют внимания.
	const sorted = [...items].sort(
		(left, right) =>
			percentOf(right.usedBytes, right.totalBytes) -
			percentOf(left.usedBytes, left.totalBytes),
	);
	return (
		<ul className="space-y-3">
			{sorted.map((disk) => (
				<DiskRow key={disk.mount} disk={disk} />
			))}
		</ul>
	);
}

function PingList({ items }: { items: SensorPing[] }) {
	if (items.length === 0) {
		return <p className={emptyClass}>Пингов нет</p>;
	}
	return (
		<ul className="space-y-1">
			{items.map((ping) => (
				<li
					key={ping.target}
					className="flex items-center justify-between gap-2 text-xs"
				>
					<span className="font-mono text-slate-300">{ping.target}</span>
					<span
						className={
							ping.ok
								? "tabular-nums text-slate-400"
								: "font-medium text-rose-400"
						}
					>
						{ping.ok ? `${formatNumber(ping.rttMs, 1)} мс` : "нет ответа"}
					</span>
				</li>
			))}
		</ul>
	);
}

const smartKindLabels = new Map<string, string>([
	["ssd", "SSD"],
	["hdd", "HDD"],
	["unknown", "SMART"],
]);

function smartKindLabel(kind: string): string {
	return smartKindLabels.get(kind) ?? "SMART";
}

function SmartList({ items }: { items: SensorSmart[] }) {
	if (items.length === 0) {
		return <p className={emptyClass}>SMART-датчиков нет</p>;
	}
	return (
		<ul className="space-y-2">
			{items.map((smart) => {
				const title = smart.label ?? smart.model ?? smart.device;
				const details = [
					smartKindLabel(smart.kind),
					smart.device,
					smart.label === undefined ? smart.model : undefined,
				]
					.filter((part): part is string => part !== undefined && part !== "")
					.join(" · ");
				return (
					<li
						key={smart.device}
						className="flex items-start justify-between gap-2 text-xs"
						title={[smart.model, smart.serial].filter(Boolean).join(" · ")}
					>
						<div className="min-w-0">
							<p className="truncate text-slate-300">{title}</p>
							<p className="truncate text-[11px] text-slate-500">{details}</p>
						</div>
						<span className="shrink-0 tabular-nums text-slate-400">
							{formatNumber(smart.tempC, 1)} °C
						</span>
					</li>
				);
			})}
		</ul>
	);
}

// Биты get_throttled: младшие четыре — проблемы «сейчас», те же биты со
// сдвигом 16 — «когда-либо с загрузки». Подсказка перечисляет обе половины.
const throttleLegend = new Map<number, string>([
	[0x1, "недостаточное питание сейчас"],
	[0x2, "частота ARM ограничена сейчас"],
	[0x4, "троттлинг сейчас"],
	[0x8, "мягкий лимит температуры сейчас"],
	[0x10_000, "недостаточное питание в прошлом"],
	[0x20_000, "частота ARM ограничена в прошлом"],
	[0x40_000, "троттлинг в прошлом"],
	[0x80_000, "мягкий лимит температуры в прошлом"],
]);

const throttleHelp =
	"Биты get_throttled: 0x1 — недостаточное питание сейчас, 0x2 — частота ARM ограничена сейчас, 0x4 — троттлинг сейчас, 0x8 — мягкий лимит температуры сейчас, 0x10000 — недостаточное питание в прошлом, 0x20000 — частота ARM ограничена в прошлом, 0x40000 — троттлинг в прошлом, 0x80000 — мягкий лимит температуры в прошлом.";

function activeThrottleBits(throttled: number): string[] {
	const bits: string[] = [];
	for (const [bit, label] of throttleLegend) {
		if ((throttled & bit) !== 0) {
			bits.push(label);
		}
	}
	return bits;
}

function PiWarning({ throttled }: { throttled: number }) {
	const current = (throttled & 0xf) !== 0;
	const active = activeThrottleBits(throttled);
	const boxClass = current
		? "border-rose-500/40 bg-rose-500/10 text-rose-200"
		: "border-amber-500/40 bg-amber-500/10 text-amber-200";
	return (
		<output
			data-testid="pi-warning"
			data-tone={current ? "danger" : "warn"}
			title={throttleHelp}
			className={`block rounded-xl border p-3 ${boxClass}`}
		>
			<span className="block text-sm font-semibold">
				Питание/троттлинг: 0x{throttled.toString(16)}
			</span>
			<span className="mt-1 block text-xs">
				{active.length === 0
					? "Неизвестные биты состояния"
					: active.join(" · ")}
			</span>
		</output>
	);
}

function SensorsOverview({ snapshot }: { snapshot: SensorsSnapshot }) {
	const pi = snapshot.pi;
	return (
		<div className="space-y-3">
			{pi !== undefined && pi.throttled !== 0 ? (
				<PiWarning throttled={pi.throttled} />
			) : null}
			<div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
				<SensorCard title="Температуры">
					<TemperatureList items={snapshot.temperatures} />
				</SensorCard>
				<SensorCard title="Сеть">
					<NetworkList items={snapshot.network} />
				</SensorCard>
				<SensorCard title="Диски">
					<DiskList items={snapshot.disks} />
				</SensorCard>
				<SensorCard title="Пинги">
					<PingList items={snapshot.pings} />
				</SensorCard>
				<SensorCard title="SMART">
					<SmartList items={snapshot.smart} />
				</SensorCard>
			</div>
		</div>
	);
}

/**
 * SensorsSection — блок «Датчики» на дашборде: снимок с сервера и отдельная
 * карточка истории. Выключенный коллектор — не ошибка экрана, а тихая
 * пометка: остальной дашборд продолжает работать.
 */
export function SensorsSection() {
	const { data, error, refresh } = useSensors();
	const unavailable = error?.kind === "unavailable";

	return (
		<section aria-label="Датчики" className="space-y-3">
			<h2 className="text-sm font-semibold text-slate-300">Датчики</h2>
			{unavailable ? (
				<p className={emptyClass} data-testid="sensors-unavailable">
					Датчики недоступны
				</p>
			) : null}
			{error?.kind === "message" ? (
				<div
					role="alert"
					className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-sm text-rose-300"
				>
					<span>{error.message}</span>
					<button
						type="button"
						aria-label="Повторить запрос датчиков"
						onClick={refresh}
						className="rounded-lg border border-rose-500/40 px-2 py-1 text-xs hover:border-rose-400"
					>
						Повторить
					</button>
				</div>
			) : null}
			{error === null && data === null ? (
				<p className={emptyClass}>Читаю датчики…</p>
			) : null}
			{!unavailable && data !== null ? (
				<>
					<SensorsOverview snapshot={data} />
					<SensorHistoryCard smart={data.smart} />
				</>
			) : null}
		</section>
	);
}
