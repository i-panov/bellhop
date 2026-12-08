import "uplot/dist/uPlot.min.css";
import { useEffect, useId, useRef } from "react";
import uPlot from "uplot";

type MetricChartPoint = {
	at: string;
	value: number;
};

export type MetricChartProps = {
	points: MetricChartPoint[];
	unit: string;
	color?: string;
};

const chartHeight = 160;
const fallbackWidth = 320;
const axisColor = "#64748b";
const gridColor = "#1e293b";
const defaultColor = "#34d399";

// uPlot рисует Path2D-путями; в jsdom/средах без canvas-стека графика не
// создаётся, чтобы тест или SSR не падали на отсутствующем контексте.
function canRender(): boolean {
	return typeof Path2D !== "undefined";
}

// ruMonth и соседние форматтеры — русские подписи оси времени: uPlot по
// умолчанию печатает en-US («12/5/26 7:44pm»), и на телефоне подписи наезжают.
const ruMonth = new Intl.DateTimeFormat("ru-RU", { month: "short" });
const ruDayMonth = new Intl.DateTimeFormat("ru-RU", {
	day: "2-digit",
	month: "2-digit",
});
const ruDayMonthYear = new Intl.DateTimeFormat("ru-RU", {
	day: "2-digit",
	month: "2-digit",
	year: "2-digit",
});
const ruYear = new Intl.DateTimeFormat("ru-RU", { year: "numeric" });
const ruTime = new Intl.DateTimeFormat("ru-RU", {
	hour: "2-digit",
	minute: "2-digit",
});
const ruTimeSeconds = new Intl.DateTimeFormat("ru-RU", {
	hour: "2-digit",
	minute: "2-digit",
	second: "2-digit",
});

const yearToken = /\{YYYY\}|\{YY\}/;
const monthToken = /\{MMMM\}|\{MMM\}|\{MM\}|\{M\}/;
const dayToken = /\{DD\}|\{D\}/;
const secondsToken = /\{ss\}|\{s\}/;
const timeToken = /\{HH\}|\{H\}|\{hh\}|\{h\}|\{mm\}|\{m\}|\{aa\}/;

// russianDateFormatter переводит шаблоны uPlot в компактные русские подписи:
// внутри суток — только время, на границе суток — дата и время.
function russianDateFormatter(template: string): (date: Date) => string {
	const hasYear = yearToken.test(template);
	const hasMonth = monthToken.test(template);
	const hasDay = dayToken.test(template);
	const hasSeconds = secondsToken.test(template);
	const hasTime = hasSeconds || timeToken.test(template);

	return (date) => {
		const parts: string[] = [];
		if (hasDay) {
			parts.push(
				hasYear && !hasTime
					? ruDayMonthYear.format(date)
					: ruDayMonth.format(date),
			);
		} else if (hasMonth) {
			parts.push(ruMonth.format(date));
		} else if (hasYear) {
			parts.push(ruYear.format(date));
		}
		if (hasTime) {
			parts.push(hasSeconds ? ruTimeSeconds.format(date) : ruTime.format(date));
		}

		return parts.join(" ");
	};
}

// MetricChart держит один инстанс uPlot на смонтированный график: данные
// приходят через setData, а размер обновляется ResizeObserver'ом.
export function MetricChart({
	points,
	unit,
	color = defaultColor,
}: MetricChartProps) {
	const hostRef = useRef<HTMLDivElement>(null);
	const chartRef = useRef<uPlot | null>(null);
	const summaryId = useId();

	useEffect(() => {
		const host = hostRef.current;
		if (host === null || !canRender()) {
			return;
		}
		const options: uPlot.Options = {
			width: host.clientWidth || fallbackWidth,
			height: chartHeight,
			legend: { show: false },
			cursor: { show: false },
			scales: { x: { time: true } },
			fmtDate: russianDateFormatter,
			axes: [
				{
					stroke: axisColor,
					grid: { stroke: gridColor },
					ticks: { stroke: gridColor },
				},
				{
					stroke: axisColor,
					grid: { stroke: gridColor },
					ticks: { stroke: gridColor },
					size: 48,
				},
			],
			series: [
				{},
				{
					label: unit,
					stroke: color,
					width: 2,
					points: { show: false },
				},
			],
		};
		const chart = new uPlot(options, [[], []], host);
		chartRef.current = chart;

		let observer: ResizeObserver | null = null;
		if (typeof ResizeObserver !== "undefined") {
			observer = new ResizeObserver(() => {
				const width = host.clientWidth;
				if (width > 0) {
					chart.setSize({ width, height: chartHeight });
				}
			});
			observer.observe(host);
		}

		return () => {
			observer?.disconnect();
			chart.destroy();
			chartRef.current = null;
		};
	}, [color, unit]);

	useEffect(() => {
		const chart = chartRef.current;
		if (chart === null) {
			return;
		}
		const timestamps: number[] = [];
		const values: number[] = [];
		for (const point of points) {
			const timestamp = Date.parse(point.at) / 1000;
			if (Number.isFinite(timestamp) && Number.isFinite(point.value)) {
				timestamps.push(timestamp);
				values.push(point.value);
			}
		}
		chart.setData([timestamps, values]);
	}, [points]);

	// Текстовая сводка для скринридеров: канвас графика иначе читается
	// только как «картинка» без значений.
	let last = 0;
	let min = Number.POSITIVE_INFINITY;
	let max = Number.NEGATIVE_INFINITY;
	let count = 0;
	for (const point of points) {
		if (!Number.isFinite(point.value)) {
			continue;
		}
		last = point.value;
		if (point.value < min) {
			min = point.value;
		}
		if (point.value > max) {
			max = point.value;
		}
		count += 1;
	}
	const summary =
		count === 0
			? "Нет данных"
			: `Последнее ${last} ${unit}, минимум ${min} ${unit}, максимум ${max} ${unit}`;

	return (
		<div
			ref={hostRef}
			role="img"
			aria-label={`График: ${unit}`}
			aria-describedby={summaryId}
			data-testid="metric-chart"
			className="mt-3 w-full"
		>
			<span id={summaryId} className="sr-only">
				{summary}
			</span>
		</div>
	);
}
