import {
	createContext,
	createElement,
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useRef,
	useState,
} from "react";

import { scriptsApi } from "../api/scripts";
import type { ActiveRun } from "../api/types";
import { useSSE } from "./useSSE";

type LiveVersions = {
	runs: number;
	scripts: number;
	settings: number;
	devices: number;
};

type LiveRunEvent = {
	action: "started" | "finished";
	runId: number;
	scriptId: number;
	scriptName: string;
	status?: string;
	exitCode?: number;
};

export type LiveState = {
	/** Запуски, которые выполняются прямо сейчас. */
	active: ActiveRun[];
	/**
	 * Счётчики изменений: экраны перечитывают свои данные, когда меняется
	 * нужный счётчик. Данные в зависимостях эффектов не участвуют — иначе
	 * обновление ответа само запускало бы следующий запрос.
	 */
	versions: LiveVersions;
	/** Последнее событие run: страница запуска ловит по нему свой запуск. */
	lastRunEvent: LiveRunEvent | null;
};

const initialVersions: LiveVersions = {
	runs: 0,
	scripts: 0,
	settings: 0,
	devices: 0,
};

// asRunEvent проверяет кадр run: поток не должен падать на неожиданной форме.
function asRunEvent(data: unknown): LiveRunEvent | null {
	if (typeof data !== "object" || data === null) {
		return null;
	}
	const { action, runId, scriptId, scriptName, status, exitCode } = data as {
		action?: unknown;
		runId?: unknown;
		scriptId?: unknown;
		scriptName?: unknown;
		status?: unknown;
		exitCode?: unknown;
	};
	if (
		(action !== "started" && action !== "finished") ||
		typeof runId !== "number" ||
		typeof scriptId !== "number" ||
		typeof scriptName !== "string"
	) {
		return null;
	}
	return {
		action,
		runId,
		scriptId,
		scriptName,
		status: typeof status === "string" ? status : undefined,
		exitCode: typeof exitCode === "number" ? exitCode : undefined,
	};
}

// useLiveEvents держит единственный на вкладку поток синхронизации
// (/api/stream/events) и превращает его события в счётчики версий и снимок
// активных запусков. Список активных перечитывается на монтировании, после
// каждого run и при reconnect скрытой вкладки.
function useLiveEvents(): LiveState {
	const [active, setActive] = useState<ActiveRun[]>([]);
	const [versions, setVersions] = useState<LiveVersions>(initialVersions);
	const [lastRunEvent, setLastRunEvent] = useState<LiveRunEvent | null>(null);

	const mountedRef = useRef(true);
	const activeRequestRef = useRef(0);

	const loadActive = useCallback(async () => {
		const request = activeRequestRef.current + 1;
		activeRequestRef.current = request;
		try {
			const runs = await scriptsApi.activeRuns();
			// Поздний ответ не должен перетирать более свежий снимок.
			if (!mountedRef.current || request !== activeRequestRef.current) {
				return;
			}
			setActive(Array.isArray(runs) ? runs : []);
		} catch {
			// Список активных вспомогательный: его ошибка не роняет экран.
		}
	}, []);

	const bump = useCallback((key: keyof LiveVersions) => {
		setVersions((previous) => ({
			...previous,
			[key]: previous[key] + 1,
		}));
	}, []);

	// После reconnect перечитываем не только активные запуски, но и списки:
	// события, пропущенные пока поток был закрыт, не воспроизводятся.
	const reconnect = useCallback(() => {
		bump("scripts");
		bump("settings");
		bump("devices");
		bump("runs");
		void loadActive();
	}, [bump, loadActive]);

	useEffect(() => {
		mountedRef.current = true;
		return () => {
			mountedRef.current = false;
		};
	}, []);

	useEffect(() => {
		const task = async () => {
			await loadActive();
		};
		void task();
	}, [loadActive]);

	useSSE("/api/stream/events", {
		onMessage: () => undefined,
		events: {
			run: (data) => {
				bump("runs");
				setLastRunEvent(asRunEvent(data));
				void loadActive();
			},
			script_changed: () => {
				bump("scripts");
			},
			settings_changed: () => {
				bump("settings");
			},
			devices_changed: () => {
				bump("devices");
			},
		},
		onReconnect: reconnect,
	});

	return { active, versions, lastRunEvent };
}

const LiveContext = createContext<LiveState | null>(null);

// LiveProvider поднимает поток один раз на всё авторизованное дерево: сколько
// бы компонентов ни звали useLive(), EventSource остаётся один.
export function LiveProvider({ children }: { children: ReactNode }) {
	const live = useLiveEvents();
	// Файл с хуком остаётся .ts, поэтому провайдер собирается createElement.
	return createElement(LiveContext.Provider, { value: live }, children);
}

export function useLive(): LiveState {
	const live = useContext(LiveContext);
	if (live === null) {
		throw new Error("useLive должен вызываться внутри LiveProvider");
	}
	return live;
}
