import { createFileRoute, Link } from "@tanstack/react-router";
import { useCallback, useEffect, useRef, useState } from "react";

import { humanizeError } from "../../../api/client";
import { scriptsApi } from "../../../api/scripts";
import type { Run } from "../../../api/types";
import { useLive } from "../../../hooks/useLiveEvents";
import { useOnline } from "../../../hooks/useOnline";
import { useRunStream } from "../../../hooks/useRunStream";
import {
	formatDuration,
	formatStartedAt,
	runStatusLabel,
	runStatusTone,
} from "../../../lib/format";

export const Route = createFileRoute("/_authed/runs/$runId")({
	component: RunPage,
});

function BackLink() {
	return (
		<Link to="/scripts" className="text-sm text-slate-400 hover:text-slate-200">
			← Все скрипты
		</Link>
	);
}

function RunPage() {
	const { runId } = Route.useParams();
	const id = Number(runId);
	if (!Number.isInteger(id) || id <= 0) {
		return (
			<div className="space-y-3">
				<BackLink />
				<p className="text-sm text-slate-400">Запуск не найден.</p>
			</div>
		);
	}
	return <RunView key={id} runId={id} />;
}

function RunView({ runId }: { runId: number }) {
	const [run, setRun] = useState<Run | null>(null);
	const [metaError, setMetaError] = useState<string | null>(null);
	const [cancelError, setCancelError] = useState<string | null>(null);
	const [cancelling, setCancelling] = useState(false);
	const online = useOnline();
	const { lastRunEvent } = useLive();
	const {
		lines,
		done,
		error: streamError,
		status: streamStatus,
	} = useRunStream(runId);

	const loadMeta = useCallback(async () => {
		try {
			setRun(await scriptsApi.runById(runId));
			setMetaError(null);
		} catch (cause) {
			setMetaError(humanizeError(cause));
		}
	}, [runId]);

	useEffect(() => {
		const task = async () => {
			await loadMeta();
		};
		void task();
	}, [loadMeta]);

	// done пришёл из потока — подтягиваем метаданные, чтобы показать точное
	// время завершения и обновлённый статус запуска.
	useEffect(() => {
		if (done === null) {
			return;
		}
		const task = async () => {
			await loadMeta();
		};
		void task();
	}, [done, loadMeta]);

	// Запуск мог стартовать на другом устройстве: общий поток сообщает о нём
	// раньше, чем собственный поток запуска успевает открыться. Если своего
	// соединения нет, метаданные перечитываем по событию.
	useEffect(() => {
		if (lastRunEvent === null || lastRunEvent.runId !== runId) {
			return;
		}
		if (streamStatus === "open" || streamStatus === "connecting") {
			return;
		}
		const task = async () => {
			await loadMeta();
		};
		void task();
	}, [lastRunEvent, loadMeta, runId, streamStatus]);

	const status = done?.status ?? run?.status ?? "running";
	const finished = status !== "running";
	const exitCode = done?.exitCode ?? run?.exitCode ?? 0;
	const startedAt = run?.startedAt ?? "";

	const logRef = useRef<HTMLPreElement>(null);
	const atBottomRef = useRef(true);

	function handleScroll() {
		const element = logRef.current;
		if (element === null) {
			return;
		}
		atBottomRef.current =
			element.scrollHeight - element.scrollTop - element.clientHeight < 48;
	}

	// Автоскролл только пока пользователь у нижней кромки журнала: иначе
	// чтение середины вывода постоянно дёргалось бы вниз.
	// biome-ignore lint/correctness/useExhaustiveDependencies: эффект читает DOM, который меняется вместе с lines; lines — намеренный триггер, а не используемая переменная.
	useEffect(() => {
		const element = logRef.current;
		if (element !== null && atBottomRef.current) {
			element.scrollTop = element.scrollHeight;
		}
	}, [lines]);

	async function cancel() {
		setCancelling(true);
		setCancelError(null);
		try {
			await scriptsApi.cancel(runId);
			await loadMeta();
		} catch (cause) {
			setCancelError(humanizeError(cause));
		} finally {
			setCancelling(false);
		}
	}

	return (
		<div className="space-y-3">
			<div className="flex items-start justify-between gap-3">
				<div className="min-w-0 space-y-1">
					<Link
						to="/scripts"
						className="text-sm text-slate-400 hover:text-slate-200"
					>
						← Все скрипты
					</Link>
					<h1 className="text-lg font-semibold">Запуск #{runId}</h1>
					{run === null ? null : (
						<>
							<p className="text-xs text-slate-500">
								Скрипт{" "}
								<Link
									to="/scripts/$id"
									params={{ id: String(run.scriptId) }}
									className="text-emerald-400 hover:text-emerald-300"
								>
									#{run.scriptId}
								</Link>
								{" · "}
								{formatStartedAt(startedAt)}
							</p>
							<p
								className="truncate font-mono text-xs text-slate-500"
								title={run.device}
							>
								{run.device}
							</p>
						</>
					)}
				</div>
				{finished ? null : (
					<button
						type="button"
						onClick={() => {
							void cancel();
						}}
						disabled={cancelling || !online}
						title={online ? undefined : "Нет сети"}
						aria-disabled={online ? undefined : true}
						className="rounded-lg bg-rose-600 px-4 py-2 text-sm font-medium disabled:opacity-40"
					>
						{cancelling ? "Останавливаем…" : "Стоп"}
					</button>
				)}
			</div>

			{metaError === null ? null : (
				<div className="space-y-2 rounded-xl border border-slate-800 p-3">
					<p role="alert" className="text-sm text-rose-400">
						{metaError}
					</p>
					<button
						type="button"
						onClick={() => {
							void loadMeta();
						}}
						className="rounded-lg bg-emerald-600 px-3 py-1 text-sm"
					>
						Повторить
					</button>
				</div>
			)}

			{cancelError === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{cancelError}
				</p>
			)}

			{streamError === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{streamError}
				</p>
			)}

			<div className="overflow-hidden rounded-xl border border-slate-800 bg-slate-950/60">
				<div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 px-3 py-2 text-xs">
					<output className={runStatusTone(status)}>
						{runStatusLabel(status)}
					</output>
					<span className="text-slate-400">
						{finished
							? `код ${exitCode} · ${
									run === null
										? "—"
										: formatDuration(run.startedAt, run.finishedAt)
								}`
							: `идёт ${
									run === null
										? "—"
										: formatDuration(run.startedAt, new Date().toISOString())
								}`}
					</span>
				</div>
				<pre
					ref={logRef}
					onScroll={handleScroll}
					data-testid="run-log"
					role="log"
					aria-label="Журнал запуска"
					className="max-h-[60dvh] min-h-40 overflow-auto whitespace-pre-wrap break-words p-3 font-mono text-xs text-slate-200"
				>
					{lines.length === 0
						? finished
							? "Журнал пуст."
							: "Ожидаем вывод…"
						: lines.join("\n")}
				</pre>
			</div>
		</div>
	);
}
