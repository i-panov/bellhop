import { useCallback, useEffect, useRef, useState } from "react";

import { ApiError, api, humanizeError } from "../api/client";
import type { Point, Snapshot } from "../api/types";
import { useOnline } from "./useOnline";
import { useSSE } from "./useSSE";

export type MetricsRange = "1h" | "8h" | "24h" | "7d" | "30d";

// Живой ряд пополняется замером на каждом SSE-событии. Окно ограничено часом
// от последней точки, а не числом точек: период опроса настраивается от 2 до
// 60 секунд, поэтому фиксированные 720 точек означали бы разные диапазоны
// (от 24 минут до 12 часов) при подписи «1ч».
const liveWindowMs = 60 * 60 * 1000;

function pointFromSnapshot(snapshot: Snapshot): Point {
	return {
		at: snapshot.at,
		cpu: snapshot.cpu,
		memUsed: snapshot.memUsed,
		memTotal: snapshot.memTotal,
		tempC: snapshot.tempC,
		diskUsed: snapshot.diskUsed,
		diskTotal: snapshot.diskTotal,
		load1: snapshot.load1,
	};
}

// appendLivePoint дописывает замер, сохраняя окно в час и не дублируя точку,
// которую сервер повторно присылает при переподписке.
function appendLivePoint(prev: Point[], point: Point): Point[] {
	const last = prev[prev.length - 1];
	if (last !== undefined && last.at === point.at) {
		return [...prev.slice(0, -1), point];
	}
	const lastAt = last === undefined ? Number.NaN : Date.parse(last.at);
	const cutoff = Number.isFinite(lastAt)
		? lastAt - liveWindowMs
		: Date.now() - liveWindowMs;
	const kept = prev.filter((item) => Date.parse(item.at) >= cutoff);

	return [...kept, point];
}

export function useMetrics(): {
	latest: Snapshot | null;
	series: Point[];
	range: MetricsRange;
	setRange: (r: MetricsRange) => void;
	offline: boolean;
	error: string | null;
	retry: () => void;
} {
	const [latest, setLatest] = useState<Snapshot | null>(null);
	const [series, setSeries] = useState<Point[]>([]);
	const [range, setRange] = useState<MetricsRange>("1h");
	const [error, setError] = useState<string | null>(null);
	const online = useOnline();
	const requestGeneration = useRef(0);

	// Актуальный диапазон для SSE-колбэка: колбэк читается через ref в useSSE,
	// но диапазон берём из собственного ref, чтобы фильтрация живых точек не
	// зависела от свежести замыкания при смене диапазона туда-обратно.
	const rangeRef = useRef(range);
	useEffect(() => {
		rangeRef.current = range;
	});

	const refetch = useCallback(async () => {
		// Скрытая вкладка не должна тратить трафик: догоняющий запрос сделает
		// onReconnect, когда вкладка снова станет видимой.
		if (document.hidden) {
			return;
		}
		const generation = requestGeneration.current + 1;
		requestGeneration.current = generation;
		const [history, now] = await Promise.allSettled([
			api.get<Point[]>(`/api/metrics/history?range=${range}`),
			api.get<Snapshot>("/api/metrics/now"),
		]);
		// Ответ устаревшего диапазона не должен затирать свежий.
		if (requestGeneration.current !== generation) {
			return;
		}
		// Ответ должен быть массивом: тестовый или прокси-ответ другого вида
		// не должен ронять рендер на series.map.
		setSeries(
			history.status === "fulfilled" && Array.isArray(history.value)
				? history.value
				: [],
		);
		if (now.status === "fulfilled") {
			setLatest(now.value);
		}
		const failure: unknown =
			now.status === "rejected"
				? now.reason
				: history.status === "rejected"
					? history.reason
					: undefined;
		// no_data — штатное «замеров ещё нет», а не ошибка экрана.
		if (
			failure === undefined ||
			(failure instanceof ApiError && failure.code === "no_data")
		) {
			setError(null);
		} else {
			setError(humanizeError(failure));
		}
	}, [range]);

	useEffect(() => {
		// Обёртка с await: синхронный вызов refetch в теле эффекта линтер
		// считает setState в эффекте даже при асинхронной загрузке.
		const run = async () => {
			await refetch();
		};
		void run();
	}, [refetch]);

	// Поток — единственный источник «живых» обновлений: отдельного polling нет.
	useSSE<Snapshot>("/api/stream/metrics", {
		eventName: "metrics",
		onMessage: (snapshot) => {
			setLatest(snapshot);
			setError(null);
			if (rangeRef.current !== "1h") {
				return;
			}
			setSeries((prev) => appendLivePoint(prev, pointFromSnapshot(snapshot)));
		},
		onReconnect: refetch,
	});

	return {
		latest,
		series,
		range,
		setRange,
		offline: !online,
		error,
		retry: () => {
			void refetch();
		},
	};
}
