import { useCallback, useEffect, useRef, useState } from "react";

import { humanizeError } from "../api/client";
import { settingsApi } from "../api/settings";
import { useLive } from "./useLiveEvents";

export type MetricsIntervalScreen = {
	loading: boolean;
	loadError: string | null;
	value: number | null;
	busy: boolean;
	saved: boolean;
	saveError: string | null;
	select: (seconds: number) => void;
	retry: () => void;
};

// useMetricsInterval читает период опроса метрик на монтирование и после
// события settings_changed (настройку могли поменять на другом устройстве).
// Выбор применяется оптимистично (контрол сразу показывает новое значение),
// а при ошибке сохранения возвращается последнее подтверждённое сервером.
export function useMetricsInterval(): MetricsIntervalScreen {
	const [loading, setLoading] = useState(true);
	const [loadError, setLoadError] = useState<string | null>(null);
	const [value, setValue] = useState<number | null>(null);
	const [busy, setBusy] = useState(false);
	const [saved, setSaved] = useState(false);
	const [saveError, setSaveError] = useState<string | null>(null);

	const savedRef = useRef<number | null>(null);
	const busyRef = useRef(false);
	const mountedRef = useRef(true);
	const { versions } = useLive();

	const load = useCallback(async () => {
		try {
			const panel = await settingsApi.panel();
			const seconds = panel.metricsIntervalSec;
			// Пока запрос летел, пользователь мог начать сохранение: его
			// оптимистичный выбор важнее фонового ответа.
			if (!mountedRef.current || busyRef.current) {
				return;
			}
			if (typeof seconds !== "number" || !Number.isFinite(seconds)) {
				setLoadError("Не удалось загрузить интервал");
				return;
			}
			setLoadError(null);
			savedRef.current = seconds;
			setValue(seconds);
		} catch (cause) {
			if (mountedRef.current) {
				setLoadError(humanizeError(cause));
			}
		} finally {
			if (mountedRef.current) {
				setLoading(false);
			}
		}
	}, []);

	useEffect(() => {
		mountedRef.current = true;
		const task = async () => {
			await load();
		};
		void task();
		return () => {
			mountedRef.current = false;
		};
	}, [load]);

	// Настройки изменились на другом устройстве: перечитываем период. Пока
	// пользователь сам сохраняет значение, ответ не должен перебивать выбор.
	useEffect(() => {
		if (versions.settings === 0) {
			return;
		}
		const task = async () => {
			if (busyRef.current) {
				return;
			}
			await load();
		};
		void task();
	}, [versions.settings, load]);

	function retry() {
		setLoading(true);
		setLoadError(null);
		void load();
	}

	function select(seconds: number) {
		if (busyRef.current || seconds === value) {
			return;
		}
		busyRef.current = true;
		setBusy(true);
		setSaved(false);
		setSaveError(null);
		setValue(seconds);
		void (async () => {
			try {
				await settingsApi.setMetricsInterval(seconds);
				savedRef.current = seconds;
				setSaved(true);
			} catch (cause) {
				setValue(savedRef.current);
				setSaveError(humanizeError(cause));
			} finally {
				busyRef.current = false;
				setBusy(false);
			}
		})();
	}

	return {
		loading,
		loadError,
		value,
		busy,
		saved,
		saveError,
		select,
		retry,
	};
}
