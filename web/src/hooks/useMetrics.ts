import { useCallback, useEffect, useRef, useState } from "react";

import { api } from "../api/client";
import type { Point, Snapshot } from "../api/types";
import { useSSE } from "./useSSE";

export type MetricsRange = "1h" | "8h" | "24h" | "7d" | "30d";

// Живой часовой ряд растёт с шагом 10 секунд; 720 точек — два часа подряд,
// дальше старые точки прореживаются с начала.
const maxLivePoints = 720;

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

export function useMetrics(): {
	latest: Snapshot | null;
	series: Point[];
	range: MetricsRange;
	setRange: (r: MetricsRange) => void;
	offline: boolean;
} {
	const [latest, setLatest] = useState<Snapshot | null>(null);
	const [series, setSeries] = useState<Point[]>([]);
	const [range, setRange] = useState<MetricsRange>("1h");
	const [offline, setOffline] = useState(() => !navigator.onLine);
	const requestGeneration = useRef(0);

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
	}, [range]);

	useEffect(() => {
		// Обёртка с await: синхронный вызов refetch в теле эффекта линтер
		// считает setState в эффекте даже при асинхронной загрузке.
		const run = async () => {
			await refetch();
		};
		void run();
	}, [refetch]);

	useEffect(() => {
		const goOnline = () => setOffline(false);
		const goOffline = () => setOffline(true);
		window.addEventListener("online", goOnline);
		window.addEventListener("offline", goOffline);
		return () => {
			window.removeEventListener("online", goOnline);
			window.removeEventListener("offline", goOffline);
		};
	}, []);

	// Поток — единственный источник «живых» обновлений: отдельного polling нет.
	useSSE<Snapshot>("/api/stream/metrics", {
		eventName: "metrics",
		onMessage: (snapshot) => {
			setLatest(snapshot);
			if (range !== "1h") {
				return;
			}
			setSeries((prev) =>
				[...prev, pointFromSnapshot(snapshot)].slice(-maxLivePoints),
			);
		},
		onReconnect: refetch,
	});

	return { latest, series, range, setRange, offline };
}
