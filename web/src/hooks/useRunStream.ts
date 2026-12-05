import { useCallback, useEffect, useRef, useState } from "react";

import { humanizeError } from "../api/client";
import { scriptsApi } from "../api/scripts";
import { type SSEStatus, useSSE } from "./useSSE";

export type RunDone = { status: string; exitCode: number };

// Журнал длинного запуска растёт без предела: показываем последние 2000 строк,
// а при следующем переполнении оставляем 1500, чтобы память не текла.
const maxLines = 2000;
const keepLines = 1500;
const lineBreak = /\r?\n/;

function capLines(lines: string[]): string[] {
	return lines.length > maxLines ? lines.slice(-keepLines) : lines;
}

// asDoneEvent проверяет кадр done: бэкенд шлёт {status, exitCode}, но поток
// не должен падать на неожиданной форме.
function asDoneEvent(data: unknown): RunDone | null {
	if (typeof data !== "object" || data === null) {
		return null;
	}
	const { status, exitCode } = data as { status?: unknown; exitCode?: unknown };
	if (typeof status !== "string" || typeof exitCode !== "number") {
		return null;
	}
	return { status, exitCode };
}

function tailLines(text: string): string[] {
	const trimmed = text.endsWith("\n") ? text.slice(0, -1) : text;
	if (trimmed === "") {
		return [];
	}
	return trimmed.split(lineBreak);
}

/**
 * useRunStream держит живой журнал запуска. Хвост журнала читается из
 * /api/runs/{id}/log при монтировании и после каждого reconnect: поток
 * live-only, поэтому без догоняющей загрузки терялись бы строки, напечатанные
 * пока вкладка была скрыта. Загрузка хвоста заменяет буфер, а не дописывает
 * его — так повторная доставка не даёт дублей.
 *
 * Терминальный запуск поток не открывает (или закрывает уже открытый):
 * бэкенд для завершённых запусков отдаёт tail + done и повторял бы их на
 * каждом reconnect.
 */
export function useRunStream(runId: number): {
	lines: string[];
	done: RunDone | null;
	error: string | null;
	status: SSEStatus;
} {
	const [lines, setLines] = useState<string[]>([]);
	const [done, setDone] = useState<RunDone | null>(null);
	const [error, setError] = useState<string | null>(null);
	const [ready, setReady] = useState(false);
	const doneRef = useRef<RunDone | null>(null);

	const finish = useCallback((next: RunDone) => {
		doneRef.current = next;
		setDone(next);
	}, []);

	const appendLine = useCallback((line: string) => {
		// После done поток ещё может донести последний кадр; он уже учтён
		// в хвосте и не должен дублироваться.
		if (doneRef.current !== null) {
			return;
		}
		setLines((prev) => capLines([...prev, line]));
	}, []);

	const loadTail = useCallback(async () => {
		try {
			const text = await scriptsApi.log(runId);
			setLines(capLines(tailLines(text)));
		} catch {
			// Журнала может не быть (no_log) или он усечён — это не ошибка экрана.
		}
	}, [runId]);

	const reload = useCallback(
		async (withTail: boolean) => {
			try {
				const run = await scriptsApi.runById(runId);
				setError(null);
				if (run.status !== "running") {
					finish({ status: run.status, exitCode: run.exitCode });
				}
				if (withTail) {
					await loadTail();
				}
			} catch (cause) {
				setError(humanizeError(cause));
			}
		},
		[runId, loadTail, finish],
	);

	const reconnect = useCallback(async () => {
		await reload(true);
	}, [reload]);

	useEffect(() => {
		let mounted = true;
		const task = async () => {
			await reload(true);
			if (mounted) {
				setReady(true);
			}
		};
		void task();
		return () => {
			mounted = false;
		};
	}, [reload]);

	// done авторитетен, а line может быть потерян при переполнении буфера
	// подписчика: после завершения перечитываем журнал целиком.
	useEffect(() => {
		if (done === null) {
			return;
		}
		const task = async () => {
			await loadTail();
		};
		void task();
	}, [done, loadTail]);

	const { status } = useSSE<{ line?: string }>(`/api/stream/runs/${runId}`, {
		// Терминальный запуск не подписываем: повторов не будет.
		enabled: ready && done === null,
		eventName: "line",
		events: {
			done: (data) => {
				const parsed = asDoneEvent(data);
				if (parsed !== null) {
					finish(parsed);
				}
			},
		},
		onMessage: (data) => {
			if (typeof data.line === "string") {
				appendLine(data.line);
			}
		},
		onReconnect: reconnect,
	});

	// Поток закрылся без done (обрыв, pagehide): проверяем метаданные. Хвост
	// здесь не читаем — это работа reconnect/mount; скрытая вкладка и офлайн
	// молчат, чтобы не тратить трафик.
	useEffect(() => {
		if (status !== "closed" || document.hidden || !navigator.onLine) {
			return;
		}
		const task = async () => {
			await reload(false);
		};
		void task();
	}, [status, reload]);

	return { lines, done, error, status };
}
