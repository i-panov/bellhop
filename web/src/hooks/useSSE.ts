import { useEffect, useRef, useState } from "react";

import { ApiError } from "../api/client";
import { getSession, invalidateSession } from "../api/session";

export type SSEStatus = "idle" | "connecting" | "open" | "closed";

export type SSEOptions<T> = {
	onMessage: (data: T) => void;
	/**
	 * Дополнительные именованные события: поток запуска шлёт и строки лога
	 * (`line`), и итог (`done`). Как и eventName, набор имён считается
	 * постоянным для url — его смена не пересоздаёт соединение; сам обработчик
	 * читается из актуальных опций.
	 */
	events?: Record<string, (data: unknown) => void>;
	/** Догоняющая загрузка после паузы: скрытая вкладка, офлайн, pagehide. */
	onReconnect?: () => void | Promise<void>;
	/** Выключает поток, например пока журнал ещё не выбран. */
	enabled?: boolean;
	/** Задержка закрытия при скрытии вкладки, мс. */
	hiddenDebounceMs?: number;
	/**
	 * Имя именованного SSE-события. Бэкенд всегда шлёт кадры с именем
	 * (`event: metrics`, `event: line`), поэтому потребителю нужно его указать;
	 * без имени слушается только безымянное `message`. Имя считается
	 * постоянным для url: его смена не пересоздаёт соединение.
	 */
	eventName?: string;
};

const defaultHiddenDebounceMs = 10_000;
// Пауза перед повтором после фатального ответа: EventSource в состоянии
// CLOSED не переподключается сам, а мгновенный цикл только нагрузил бы сервер.
const reconnectDelayMs = 3_000;

// Битое сообщение пропускаем: поток не должен ронять экран.
function parseSSEData<T>(event: MessageEvent): T | undefined {
	const raw: unknown = event.data;
	if (typeof raw !== "string") {
		return;
	}
	try {
		return JSON.parse(raw) as T;
	} catch {
		return;
	}
}

// useSSE держит SSE-поток открытым только пока вкладка/приложение видимы.
// Скрытие закрывает соединение (никакого трафика и пробуждений радио) после
// короткого дебаунса, возврат — переподключает и зовёт onReconnect для
// догоняющей загрузки.
// eslint-disable-next-line max-lines-per-function -- состояние потока и его переподключение живут в одном хуке.
export function useSSE<T>(
	url: string,
	options: SSEOptions<T>,
): { status: SSEStatus } {
	const { enabled = true, hiddenDebounceMs = defaultHiddenDebounceMs } =
		options;

	const [status, setStatus] = useState<SSEStatus>(() =>
		enabled && !document.hidden ? "connecting" : "idle",
	);

	// Актуальные колбэки живут в ref: смена набора опций не должна
	// пересоздавать EventSource. Запись ref во время рендера запрещена
	// правилами React, поэтому обновляем его эффектом.
	const optionsRef = useRef(options);
	useEffect(() => {
		optionsRef.current = options;
	});

	// eslint-disable-next-line max-lines-per-function -- жизненный цикл EventSource, переподключение и догоняющая загрузка неразделимы.
	useEffect(() => {
		let source: EventSource | null = null;
		let hideTimer: ReturnType<typeof setTimeout> | undefined;
		let disposed = false;
		const eventName = optionsRef.current.eventName;
		const extraEvents = Object.keys(optionsRef.current.events ?? {});

		const updateStatus = (next: SSEStatus) => {
			if (!disposed) {
				setStatus(next);
			}
		};

		// Тело эффекта не вправе менять состояние синхронно
		// (react-hooks/set-state-in-effect), поэтому переходы из него
		// откладываем на микрозадачу.
		const deferStatus = (next: SSEStatus) => {
			queueMicrotask(() => {
				if (!disposed) {
					setStatus(next);
				}
			});
		};

		const handleMessage = (event: MessageEvent) => {
			const data = parseSSEData<T>(event);
			if (data !== undefined) {
				optionsRef.current.onMessage(data);
			}
		};

		// Дополнительные события различаются по event.type; обработчик берём
		// из актуальных опций, чтобы смена колбэка не требовала reconnect.
		const handleExtraMessage = (event: Event) => {
			const data = parseSSEData<T>(event as MessageEvent);
			if (data === undefined) {
				return;
			}
			optionsRef.current.events?.[event.type]?.(data);
		};

		let retryTimer: ReturnType<typeof setTimeout> | undefined;
		// needsCatchUp — соединение было потеряно после первого открытия:
		// следующий onopen обязан перечитать данные (поток live-only).
		let needsCatchUp = false;

		const clearRetry = () => {
			if (retryTimer !== undefined) {
				clearTimeout(retryTimer);
				retryTimer = undefined;
			}
		};

		const closeSource = () => {
			clearRetry();
			if (source === null) {
				return;
			}
			source.onopen = null;
			source.onerror = null;
			source.onmessage = null;
			if (eventName !== undefined) {
				source.removeEventListener(eventName, handleMessage as EventListener);
			}
			for (const name of extraEvents) {
				source.removeEventListener(name, handleExtraMessage);
			}
			source.close();
			source = null;
		};

		const runReconnect = () => {
			const result = optionsRef.current.onReconnect?.();
			if (result !== undefined) {
				void Promise.resolve(result).catch(() => undefined);
			}
		};

		const connect = () => {
			if (disposed || source !== null || !enabled || document.hidden) {
				return;
			}
			const eventSource = new EventSource(url);
			source = eventSource;
			eventSource.onopen = () => {
				if (source !== eventSource) {
					return;
				}
				updateStatus("open");
				// Переподключение после обрыва: поток live-only, поэтому
				// недостающие данные нужно догрузить.
				if (needsCatchUp) {
					needsCatchUp = false;
					runReconnect();
				}
			};
			eventSource.onerror = () => {
				handleError(eventSource);
			};
			eventSource.onmessage = handleMessage;
			if (eventName !== undefined) {
				eventSource.addEventListener(eventName, handleMessage as EventListener);
			}
			for (const name of extraEvents) {
				eventSource.addEventListener(name, handleExtraMessage);
			}
		};

		// scheduleReconnect повторяет подключение после фатального ответа,
		// когда EventSource уже закрыт и сам не поднимется.
		const scheduleReconnect = () => {
			if (
				disposed ||
				!enabled ||
				document.hidden ||
				source !== null ||
				retryTimer !== undefined
			) {
				return;
			}
			retryTimer = setTimeout(() => {
				retryTimer = undefined;
				connect();
			}, reconnectDelayMs);
		};

		// EventSource не показывает статус ответа: при фатальной ошибке
		// проверяем сессию вручную. 401 из getSession сам вызовет
		// unauthorized-обработчик в api/client, после чего поток закрываем,
		// чтобы браузер не переподключался к мёртвой сессии вечно.
		const probeSession = async (eventSource: EventSource) => {
			try {
				// Кеш сессии мог пережить её смерть на сервере.
				invalidateSession();
				await getSession();
			} catch (error) {
				if (error instanceof ApiError && error.status === 401) {
					if (source === eventSource) {
						closeSource();
						updateStatus("closed");
					}
					return;
				}
			}
			if (source !== eventSource) {
				return;
			}
			// Сессия жива (или сеть недоступна): мёртвый источник закрываем и
			// пробуем снова. Без этого поток молчал бы до перезагрузки.
			closeSource();
			needsCatchUp = true;
			updateStatus("connecting");
			scheduleReconnect();
		};

		const handleError = (eventSource: EventSource) => {
			if (source !== eventSource) {
				return;
			}
			// CONNECTING — браузер переподключится сам, догоняющую загрузку
			// сделает onopen. CLOSED — фатальный ответ: проверяем сессию.
			if (eventSource.readyState !== EventSource.CLOSED) {
				needsCatchUp = true;
				updateStatus("connecting");
				return;
			}
			void probeSession(eventSource);
		};

		// Возврат видимости: переподключаемся только если соединения нет, и
		// только тогда просим догоняющую загрузку — быстрый hide/show не
		// должен ни рвать поток, ни дёргать сеть.
		const resume = () => {
			if (disposed || !enabled || document.hidden) {
				return;
			}
			const wasClosed = source === null;
			if (wasClosed) {
				updateStatus("connecting");
			}
			connect();
			if (wasClosed) {
				// Догоняющая загрузка уже здесь: onopen не должен повторить её.
				needsCatchUp = false;
				runReconnect();
			}
		};

		const handleVisibility = () => {
			if (!enabled) {
				return;
			}
			if (document.hidden) {
				if (hideTimer !== undefined) {
					return;
				}
				hideTimer = setTimeout(() => {
					hideTimer = undefined;
					closeSource();
					updateStatus("closed");
				}, hiddenDebounceMs);
				return;
			}
			if (hideTimer !== undefined) {
				clearTimeout(hideTimer);
				hideTimer = undefined;
			}
			resume();
		};

		// pagehide закрывает сразу, без дебаунса: вкладку могут заморозить.
		const handlePageHide = () => {
			if (!enabled) {
				return;
			}
			if (hideTimer !== undefined) {
				clearTimeout(hideTimer);
				hideTimer = undefined;
			}
			closeSource();
			updateStatus("closed");
		};

		const handlePageShow = () => {
			resume();
		};

		const handleOffline = () => {
			if (!enabled) {
				return;
			}
			closeSource();
			updateStatus("closed");
		};

		const handleOnline = () => {
			resume();
		};

		document.addEventListener("visibilitychange", handleVisibility);
		window.addEventListener("pagehide", handlePageHide);
		window.addEventListener("pageshow", handlePageShow);
		window.addEventListener("offline", handleOffline);
		window.addEventListener("online", handleOnline);

		if (!enabled) {
			deferStatus("idle");
		} else if (!document.hidden) {
			connect();
		}

		return () => {
			disposed = true;
			if (hideTimer !== undefined) {
				clearTimeout(hideTimer);
			}
			closeSource();
			document.removeEventListener("visibilitychange", handleVisibility);
			window.removeEventListener("pagehide", handlePageHide);
			window.removeEventListener("pageshow", handlePageShow);
			window.removeEventListener("offline", handleOffline);
			window.removeEventListener("online", handleOnline);
		};
		// Имена событий намеренно вне зависимостей: все вызовы статичны, а смена
		// eventName/extraEvents без смены url/enabled соединение не пересоздаёт
		// (см. инвариант-тест «keeps the documented behaviour…»). Если наборам
		// понадобится динамика — добавлять имена в deps с пересозданием
		// соединения, а не тихой подпиской поверх живого потока.
	}, [url, enabled, hiddenDebounceMs]);

	return { status };
}
