import { useCallback, useEffect, useRef, useState } from "react";

import { ApiError, humanizeError } from "../api/client";
import { getSensors } from "../api/sensors";
import type { SensorsSnapshot } from "../api/types";
import { useOnline } from "./useOnline";
import { useVisible } from "./useVisible";

// Опрос датчиков: коллектор на сервере обновляется раз в 10 секунд, чаще
// спрашивать нет смысла. Скрытая вкладка и офлайн не опрашиваются вовсе.
const pollIntervalMs = 10_000;

// SensorsError различает выключенный коллектор (маленькая приглушённая
// пометка) и настоящую ошибку (сообщение с повтором).
type SensorsError =
	| { kind: "unavailable" }
	| { kind: "message"; message: string };

export type SensorsScreen = {
	data: SensorsSnapshot | null;
	error: SensorsError | null;
	refresh: () => void;
};

/**
 * useSensors читает снимок датчиков при монтировании и опрашивает его каждые
 * 10 секунд, пока вкладка видима и есть сеть. Возврат видимости или сети
 * сразу делает свежий запрос, а не ждёт конца интервала.
 */
export function useSensors(): SensorsScreen {
	const online = useOnline();
	const visible = useVisible();
	const [data, setData] = useState<SensorsSnapshot | null>(null);
	const [error, setError] = useState<SensorsError | null>(null);
	const generation = useRef(0);

	const refresh = useCallback(async () => {
		const current = generation.current + 1;
		generation.current = current;
		try {
			const snapshot = await getSensors();
			// Ответ устаревшего запроса не должен затирать свежий.
			if (generation.current !== current) {
				return;
			}
			setData(snapshot);
			setError(null);
		} catch (cause) {
			if (generation.current !== current) {
				return;
			}
			const unavailable =
				cause instanceof ApiError && cause.code === "sensors_unavailable";
			setError(
				unavailable
					? { kind: "unavailable" }
					: { kind: "message", message: humanizeError(cause) },
			);
		}
	}, []);

	useEffect(() => {
		if (!online || !visible) {
			return;
		}
		// Обёртка с await: синхронный вызов refresh в теле эффекта линтер
		// считает setState в эффекте даже при асинхронной загрузке.
		const run = async () => {
			await refresh();
		};
		void run();
		const timer = setInterval(() => {
			void refresh();
		}, pollIntervalMs);
		return () => {
			clearInterval(timer);
		};
	}, [online, visible, refresh]);

	return {
		data,
		error,
		refresh: () => {
			void refresh();
		},
	};
}
