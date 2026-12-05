import { createFileRoute, Link } from "@tanstack/react-router";

import type { Point, Run, Snapshot } from "../../api/types";
import { MetricChart } from "../../components/MetricChart";
import { ProcessesPanel } from "../../components/ProcessesPanel";
import { RangeSwitch, rangeLabel } from "../../components/RangeSwitch";
import { SensorsSection } from "../../components/SensorsSection";
import { Tile, type TileTone } from "../../components/Tile";
import { useLive } from "../../hooks/useLiveEvents";
import { type MetricsRange, useMetrics } from "../../hooks/useMetrics";
import { type RecentRunsState, useRecentRuns } from "../../hooks/useRecentRuns";
import {
	formatBytes,
	formatClock,
	formatDuration,
	formatNumber,
	formatStartedAt,
	formatUptime,
	runStatusLabel,
	runStatusTone,
} from "../../lib/format";

export const Route = createFileRoute("/_authed/")({
	component: DashboardPage,
});

const cardClass = "rounded-xl border border-slate-800 bg-slate-900/60 p-4";
const skeletonKeys = ["cpu", "ram", "disk", "uptime"];

function percentOf(used: number, total: number): number {
	if (!Number.isFinite(used) || !Number.isFinite(total) || total <= 0) {
		return 0;
	}
	return Math.min(100, Math.max(0, (used / total) * 100));
}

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

function toCpuPoint(point: Point): { at: string; value: number } {
	return { at: point.at, value: point.cpu };
}

function toTempPoint(point: Point): { at: string; value: number } {
	return { at: point.at, value: point.tempC };
}

function ProgressBar({
	label,
	percent,
	tone,
}: {
	label: string;
	percent: number;
	tone?: TileTone;
}) {
	const fillClass =
		tone === "danger"
			? "bg-rose-500"
			: tone === "warn"
				? "bg-amber-400"
				: "bg-emerald-500";
	return (
		<div
			role="progressbar"
			aria-label={label}
			aria-valuemin={0}
			aria-valuemax={100}
			aria-valuenow={Math.round(percent)}
			className="mt-2 h-1.5 overflow-hidden rounded-full bg-slate-800"
		>
			<div
				className={`h-full rounded-full ${fillClass}`}
				style={{ width: `${percent}%` }}
			/>
		</div>
	);
}

function MetricTiles({ latest }: { latest: Snapshot }) {
	const memoryPercent = percentOf(latest.memUsed, latest.memTotal);
	const diskPercent = percentOf(latest.diskUsed, latest.diskTotal);
	const temperatureTone = toneAbove(latest.tempC, 70, 80);
	const diskTone = toneAbove(diskPercent, 85, 95);
	return (
		<div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
			<Tile
				label="CPU"
				value={`${formatNumber(latest.cpu)}%`}
				hint={`load ${formatNumber(latest.load1, 2)} / ${formatNumber(latest.load5, 2)} / ${formatNumber(latest.load15, 2)}`}
			/>
			<Tile
				label="Температура"
				value={
					latest.tempOk === false ? "—" : `${formatNumber(latest.tempC, 1)} °C`
				}
				hint={latest.tempOk === false ? "датчик не найден" : undefined}
				tone={latest.tempOk === false ? undefined : temperatureTone}
			/>
			<Tile
				label="RAM"
				value={formatBytes(latest.memUsed)}
				hint={`из ${formatBytes(latest.memTotal)}`}
			>
				<ProgressBar label="Использование RAM" percent={memoryPercent} />
				{latest.swapTotal > 0 ? (
					<p className="mt-1 text-[11px] text-slate-500">
						Своп {formatBytes(latest.swapUsed)} из{" "}
						{formatBytes(latest.swapTotal)}
					</p>
				) : null}
			</Tile>
			<Tile
				label="Диск"
				value={`${formatNumber(diskPercent)}%`}
				hint={`${formatBytes(latest.diskUsed)} из ${formatBytes(latest.diskTotal)}`}
				tone={diskTone}
			>
				<ProgressBar
					label="Использование диска"
					percent={diskPercent}
					tone={diskTone}
				/>
			</Tile>
			<Tile
				label="Аптайм"
				value={formatUptime(latest.uptimeSec)}
				hint="с последней загрузки"
			/>
			<Tile
				label="Load average"
				value={formatNumber(latest.load1, 2)}
				hint={`5 мин ${formatNumber(latest.load5, 2)} · 15 мин ${formatNumber(latest.load15, 2)}`}
			/>
		</div>
	);
}

function ChartCard({
	series,
	range,
	onRangeChange,
	showTemperature,
}: {
	series: Point[];
	range: MetricsRange;
	onRangeChange: (range: MetricsRange) => void;
	showTemperature: boolean;
}) {
	return (
		<section className={`${cardClass} space-y-3`}>
			<div className="flex flex-wrap items-center justify-between gap-2">
				<div>
					<h2 className="text-sm font-semibold">CPU</h2>
					<p className="text-xs text-slate-500">
						Диапазон: {rangeLabel(range)}
					</p>
				</div>
				<RangeSwitch range={range} onChange={onRangeChange} />
			</div>
			<MetricChart points={series.map(toCpuPoint)} unit="%" />
			{showTemperature ? (
				<div className="border-t border-slate-800 pt-3">
					<h3 className="text-xs uppercase tracking-wide text-slate-400">
						Температура
					</h3>
					<MetricChart
						points={series.map(toTempPoint)}
						unit="°C"
						color="#fbbf24"
					/>
				</div>
			) : null}
		</section>
	);
}

function WaitingForMetrics() {
	return (
		<section
			data-testid="metrics-skeleton"
			aria-busy="true"
			className={cardClass}
		>
			<p className="text-sm text-slate-400">Жду первые замеры…</p>
			<div className="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-4">
				{skeletonKeys.map((key) => (
					<div
						key={key}
						className="h-20 animate-pulse rounded-lg bg-slate-800/70"
					/>
				))}
			</div>
		</section>
	);
}

function RunRow({ run, name }: { run: Run; name: string }) {
	return (
		<li className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-slate-900/60 px-3 py-2 text-xs">
			<span className="flex min-w-0 items-center gap-2">
				<Link
					to="/runs/$runId"
					params={{ runId: String(run.id) }}
					className="truncate text-emerald-400 hover:text-emerald-300"
				>
					{name}
				</Link>
				<span
					className={`rounded-full bg-slate-800 px-2 py-0.5 ${runStatusTone(run.status)}`}
				>
					{runStatusLabel(run.status)}
				</span>
			</span>
			<span className="text-slate-500">
				{formatStartedAt(run.startedAt)} ·{" "}
				{formatDuration(run.startedAt, run.finishedAt)}
			</span>
		</li>
	);
}

function RecentRuns({
	state,
	running,
}: {
	state: RecentRunsState;
	running: boolean;
}) {
	return (
		<section className="space-y-2">
			<div className="flex items-center gap-2">
				<h2 className="text-sm font-semibold text-slate-300">
					Последние запуски
				</h2>
				{running ? (
					<output
						data-testid="recent-runs-pulse"
						aria-label="Есть активный запуск"
						className="inline-block h-2 w-2 animate-pulse rounded-full bg-emerald-400"
					/>
				) : null}
			</div>
			{state.kind === "loading" ? (
				<div
					data-testid="runs-skeleton"
					aria-busy="true"
					className="h-16 animate-pulse rounded-xl bg-slate-900/60"
				/>
			) : null}
			{state.kind === "error" ? (
				<p role="alert" className="text-sm text-rose-400">
					{state.message}
				</p>
			) : null}
			{state.kind === "ready" && state.runs.length === 0 ? (
				<p className="text-sm text-slate-500">Запусков пока нет.</p>
			) : null}
			{state.kind === "ready" && state.runs.length > 0 ? (
				<ul className="space-y-1">
					{state.runs.map((run) => (
						<RunRow
							key={run.id}
							run={run}
							name={state.names.get(run.scriptId) ?? `Скрипт #${run.scriptId}`}
						/>
					))}
				</ul>
			) : null}
		</section>
	);
}

function DashboardPage() {
	const { latest, series, range, setRange, offline, error, retry } =
		useMetrics();
	const live = useLive();
	const recent = useRecentRuns(live.versions.runs);

	return (
		<div className="space-y-4">
			<header className="flex flex-wrap items-center justify-between gap-2">
				<div>
					<h1 className="text-lg font-semibold">Сервер</h1>
					<p className="text-xs text-slate-500">
						{latest === null
							? "Ожидание первого замера"
							: `Обновлено ${formatClock(latest.at)}`}
					</p>
				</div>
				{offline ? (
					<output className="rounded-full bg-amber-500/15 px-2.5 py-1 text-xs text-amber-300">
						Офлайн
					</output>
				) : null}
			</header>

			{error === null ? null : (
				<div className="space-y-2 rounded-xl border border-slate-800 p-3">
					<p role="alert" className="text-sm text-rose-400">
						{error}
					</p>
					<button
						type="button"
						onClick={retry}
						className="rounded-lg bg-emerald-600 px-3 py-1 text-sm font-medium"
					>
						Повторить
					</button>
				</div>
			)}

			{latest === null ? (
				error === null ? (
					<WaitingForMetrics />
				) : null
			) : (
				<>
					<MetricTiles latest={latest} />
					<ChartCard
						series={series}
						range={range}
						onRangeChange={setRange}
						showTemperature={latest.tempOk !== false}
					/>
				</>
			)}

			<SensorsSection />

			<ProcessesPanel />

			<RecentRuns state={recent} running={live.active.length > 0} />
		</div>
	);
}
