import { useEffect, useState } from "react";

import { humanizeError } from "../api/client";
import { getHistory, getSeriesList, type SensorRange } from "../api/sensors";
import type { SensorPoint } from "../api/types";
import { MetricChart } from "./MetricChart";
import { RangeSwitch } from "./RangeSwitch";

// 30-дневная история с минутным разрешением — это десятки тысяч точек.
// Графику на телефоне хватает хвоста из 500: память не растёт, картинка
// остаётся читаемой.
const maxHistoryPoints = 500;

const cardClass =
	"space-y-3 rounded-xl border border-slate-800 bg-slate-900/60 p-4";
const selectClass =
	"w-full rounded-lg border border-slate-700 bg-slate-950/60 px-2 py-1.5 text-sm text-slate-100";
const mutedClass = "text-sm text-slate-500";

type HistoryState = {
	series: string;
	range: SensorRange;
	points: SensorPoint[];
};

type HistoryFailure = {
	series: string;
	range: SensorRange;
	message: string;
};

// unitForSeries угадывает единицу по имени серии: суффиксы _c/_bps/_bytes
// ставит бэкенд, температуры идут с префиксом temp. Остальные серии рисуем
// без единицы, чтобы не подписывать их неверно.
function unitForSeries(series: string): string {
	if (
		series.endsWith("_c") ||
		series.startsWith("temp.") ||
		series.includes("°C")
	) {
		return "°C";
	}
	if (series.endsWith("_bps")) {
		return "Б/с";
	}
	if (series.endsWith("_bytes")) {
		return "Б";
	}
	return "";
}

/**
 * SensorHistoryCard — отдельная карточка истории выбранной серии. Список
 * серий читается один раз, история — только при смене датчика или диапазона:
 * лишних запросов на монтирование нет.
 */
export function SensorHistoryCard() {
	const [series, setSeries] = useState<string[]>([]);
	const [selected, setSelected] = useState("");
	const [range, setRange] = useState<SensorRange>("1h");
	const [history, setHistory] = useState<HistoryState | null>(null);
	const [failure, setFailure] = useState<HistoryFailure | null>(null);

	useEffect(() => {
		let cancelled = false;
		const load = async () => {
			try {
				const names = await getSeriesList();
				if (!cancelled) {
					setSeries(names);
				}
			} catch {
				// Выключенный коллектор уже показан пометкой у снимка; пустой
				// список серий не должен превращаться в ещё одну ошибку.
				if (!cancelled) {
					setSeries([]);
				}
			}
		};
		void load();
		return () => {
			cancelled = true;
		};
	}, []);

	useEffect(() => {
		if (selected === "") {
			return;
		}
		let cancelled = false;
		const load = async () => {
			try {
				const points = await getHistory(selected, range);
				if (!cancelled) {
					setHistory({
						series: selected,
						range,
						points: Array.isArray(points)
							? points.slice(-maxHistoryPoints)
							: [],
					});
				}
			} catch (cause) {
				if (!cancelled) {
					setFailure({
						series: selected,
						range,
						message: humanizeError(cause),
					});
				}
			}
		};
		void load();
		return () => {
			cancelled = true;
		};
	}, [selected, range]);

	const current =
		history !== null && history.series === selected && history.range === range
			? history
			: null;
	const currentFailure =
		failure !== null && failure.series === selected && failure.range === range
			? failure
			: null;

	let body = <p className={mutedClass}>Выберите датчик</p>;
	if (selected !== "") {
		if (currentFailure !== null) {
			body = (
				<p role="alert" className="text-sm text-rose-400">
					{currentFailure.message}
				</p>
			);
		} else if (current === null) {
			body = <p className={mutedClass}>Загружаю историю…</p>;
		} else if (current.points.length === 0) {
			body = <p className={mutedClass}>Нет данных за период</p>;
		} else {
			body = (
				<MetricChart points={current.points} unit={unitForSeries(selected)} />
			);
		}
	}

	return (
		<section aria-label="История датчика" className={cardClass}>
			<div className="flex flex-wrap items-center justify-between gap-2">
				<h2 className="text-sm font-semibold">История датчика</h2>
				<RangeSwitch range={range} onChange={setRange} />
			</div>
			<div>
				<label
					htmlFor="sensor-series"
					className="mb-1 block text-xs uppercase tracking-wide text-slate-400"
				>
					Датчик
				</label>
				<select
					id="sensor-series"
					value={selected}
					onChange={(event) => setSelected(event.target.value)}
					className={selectClass}
				>
					<option value="">— не выбран —</option>
					{series.map((name) => (
						<option key={name} value={name}>
							{name}
						</option>
					))}
				</select>
			</div>
			{body}
		</section>
	);
}
