import { type KeyboardEvent, useState } from "react";

import { humanizeError } from "../api/client";
import { processesApi } from "../api/processes";
import type { ProcessEntry } from "../api/types";
import { usePasskey } from "../hooks/usePasskey";
import { useProcesses } from "../hooks/useProcesses";
import { formatBytes, formatClock, formatNumber } from "../lib/format";
import { cardSpacedClass } from "./Card";
import { ConfirmDialog } from "./ConfirmDialog";

const primaryButtonClass =
	"rounded-lg bg-emerald-600 px-3 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40";
const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-200 hover:border-slate-500 disabled:opacity-40";
const dangerButtonClass =
	"rounded-lg border border-rose-800 px-3 py-1.5 text-xs text-rose-300 hover:border-rose-500 disabled:opacity-40";

type ProcessSort = "cpu" | "ram";
type SignalAction = "terminate" | "kill";

const sortOptions: readonly { value: ProcessSort; label: string }[] = [
	{ value: "cpu", label: "По CPU" },
	{ value: "ram", label: "По памяти" },
];

type SignalTarget = { entry: ProcessEntry; action: SignalAction };

function ProcessCard({
	entry,
	busy,
	onSignal,
}: {
	entry: ProcessEntry;
	busy: boolean;
	onSignal: (entry: ProcessEntry, action: SignalAction) => void;
}) {
	// У потоков ядра cmdline пуст: в подсказке остаётся хотя бы имя.
	const command = entry.cmdline === "" ? entry.name : entry.cmdline;
	return (
		<article className="rounded-lg border border-slate-800 bg-slate-950/40 p-2.5">
			<div className="flex items-start justify-between gap-2">
				<div className="min-w-0 flex-1">
					<p className="truncate text-sm text-slate-100" title={command}>
						{entry.name}
						{entry.self ? (
							<span className="ml-2 rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-medium text-emerald-300">
								панель
							</span>
						) : null}
					</p>
					<p className="mt-0.5 text-xs tabular-nums text-slate-400">
						PID {entry.pid} · {formatNumber(entry.cpu, 1)}% ·{" "}
						{formatBytes(entry.rss)}
					</p>
				</div>
				<span className="shrink-0 rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-slate-400">
					{entry.state}
				</span>
			</div>
			<p
				className="mt-1 line-clamp-2 break-all text-xs text-slate-500"
				title={command}
			>
				{entry.cmdline === "" ? "—" : entry.cmdline}
			</p>
			{entry.killable ? (
				<div className="mt-2 flex flex-wrap gap-2">
					<button
						type="button"
						onClick={() => onSignal(entry, "terminate")}
						disabled={busy}
						className={secondaryButtonClass}
					>
						Завершить
					</button>
					<button
						type="button"
						onClick={() => onSignal(entry, "kill")}
						disabled={busy}
						className={dangerButtonClass}
					>
						Убить
					</button>
				</div>
			) : null}
		</article>
	);
}

// SortSwitch — взаимоисключающий переключатель сортировки, поэтому
// радиогруппа, а не табы: табов-панелей здесь нет, меняется один и тот же
// список. Стрелки гоняют выбор по кругу, Tab уходит из группы целиком.
function SortSwitch({
	sort,
	onChange,
}: {
	sort: ProcessSort;
	onChange: (sort: ProcessSort) => void;
}) {
	function handleKeyDown(event: KeyboardEvent<HTMLDivElement>) {
		const forward = event.key === "ArrowRight" || event.key === "ArrowDown";
		const backward = event.key === "ArrowLeft" || event.key === "ArrowUp";
		if (!forward && !backward) {
			return;
		}
		event.preventDefault();
		const current = sortOptions.findIndex((option) => option.value === sort);
		const delta = forward ? 1 : -1;
		const next =
			sortOptions[(current + delta + sortOptions.length) % sortOptions.length];
		onChange(next.value);
		document.getElementById(`process-sort-${next.value}`)?.focus();
	}

	return (
		<div
			role="radiogroup"
			aria-label="Сортировка процессов"
			onKeyDown={handleKeyDown}
			className="flex w-fit gap-1 rounded-lg bg-slate-950/60 p-1 text-xs"
		>
			{sortOptions.map((option) => {
				const selected = option.value === sort;
				return (
					// biome-ignore lint/a11y/useSemanticElements: сегментированный переключатель — кнопки с ролью radio в радиогруппе со стрелками; нативный input сломал бы стилизацию.
					<button
						key={option.value}
						id={`process-sort-${option.value}`}
						type="button"
						role="radio"
						aria-checked={selected}
						tabIndex={selected ? 0 : -1}
						onClick={() => onChange(option.value)}
						className={`rounded px-2 py-1 transition-colors ${
							selected
								? "bg-emerald-600 text-white"
								: "text-slate-400 hover:text-slate-200"
						}`}
					>
						{option.label}
					</button>
				);
			})}
		</div>
	);
}

// ProcessesPanel — ручной снимок процессов: список считается на сервере по
// клику, на монтирование запроса нет, автообновления тоже.
export function ProcessesPanel() {
	const processes = useProcesses();
	const { withStepUp } = usePasskey();
	const [sort, setSort] = useState<ProcessSort>("cpu");
	const [target, setTarget] = useState<SignalTarget | null>(null);
	const [sending, setSending] = useState(false);
	const [feedback, setFeedback] = useState<{
		tone: "ok" | "error";
		text: string;
	} | null>(null);

	const list = processes.list;
	const entries =
		list === null ? [] : sort === "cpu" ? list.topCPU : list.topRAM;

	async function sendSignal(entry: ProcessEntry, action: SignalAction) {
		setSending(true);
		setFeedback(null);
		try {
			await withStepUp(() =>
				action === "terminate"
					? processesApi.terminate(entry.pid, entry.startTicks)
					: processesApi.kill(entry.pid, entry.startTicks),
			);
			setTarget(null);
			setFeedback({
				tone: "ok",
				text:
					action === "terminate"
						? `SIGTERM отправлен процессу ${entry.name}`
						: `SIGKILL отправлен процессу ${entry.name}`,
			});
			// Панель после сигнала сама завершится/перезапустится: список не
			// обновляем, соединение всё равно оборвётся.
			if (!entry.self) {
				window.setTimeout(() => {
					processes.refresh();
				}, 400);
			}
		} catch (cause) {
			setTarget(null);
			setFeedback({ tone: "error", text: humanizeError(cause) });
		} finally {
			setSending(false);
		}
	}

	return (
		<section aria-labelledby="processes-title" className={cardSpacedClass}>
			<div className="flex flex-wrap items-start justify-between gap-2">
				<div>
					<h2 id="processes-title" className="text-sm font-semibold">
						Процессы
					</h2>
					{list === null ? null : (
						<p
							className="text-xs text-slate-500"
							data-testid="processes-updated"
						>
							обновлено в {formatClock(list.generatedAt)}
						</p>
					)}
				</div>
				<button
					type="button"
					onClick={processes.refresh}
					disabled={processes.busy}
					aria-busy={processes.busy}
					className={primaryButtonClass}
				>
					{processes.busy ? "Обновляю…" : "Обновить"}
				</button>
			</div>

			{processes.error?.kind === "unavailable" ? (
				<div className="space-y-2 rounded-lg bg-rose-500/10 px-3 py-2">
					<p role="alert" className="text-sm text-rose-300">
						Список процессов недоступен
					</p>
					<button
						type="button"
						onClick={processes.refresh}
						disabled={processes.busy}
						className={secondaryButtonClass}
					>
						Повторить
					</button>
				</div>
			) : null}

			{processes.error?.kind === "message" ? (
				<p role="alert" className="text-sm text-rose-400">
					{processes.error.message}
				</p>
			) : null}

			{feedback === null ? null : (
				<p
					role={feedback.tone === "error" ? "alert" : "status"}
					className={
						feedback.tone === "error"
							? "text-sm text-rose-400"
							: "text-sm text-emerald-400"
					}
				>
					{feedback.text}
				</p>
			)}

			{list === null && !processes.busy && processes.error === null ? (
				<p className="text-sm text-slate-500">Нажмите „Обновить“</p>
			) : null}

			{list === null ? null : (
				<>
					<SortSwitch sort={sort} onChange={setSort} />
					{entries.length === 0 ? (
						<p className="text-sm text-slate-500">Процессов нет.</p>
					) : (
						<div className="space-y-2">
							{entries.map((entry) => (
								<ProcessCard
									key={`${entry.pid}-${entry.name}`}
									entry={entry}
									busy={sending}
									onSignal={(selected, action) =>
										setTarget({ entry: selected, action })
									}
								/>
							))}
						</div>
					)}
				</>
			)}

			<ConfirmDialog
				open={target !== null}
				title={
					target === null
						? ""
						: `${target.action === "terminate" ? "Завершить" : "Убить"} «${target.entry.name}» (PID ${target.entry.pid})?`
				}
				description={
					target === null
						? undefined
						: [
								target.action === "terminate"
									? "Процесс получит SIGTERM и должен завершиться корректно."
									: "Процесс будет убит без корректного завершения.",
								target.entry.self
									? target.action === "terminate"
										? "Это сама панель: она остановится и не запустится автоматически. Включить можно только на сервере."
										: "Это сама панель: systemd перезапустит её через несколько секунд."
									: "",
							]
								.filter((part) => part !== "")
								.join(" ")
				}
				confirmLabel={target?.action === "terminate" ? "Завершить" : "Убить"}
				tone={target?.action === "kill" ? "danger" : "primary"}
				busy={sending}
				onCancel={() => {
					if (!sending) {
						setTarget(null);
					}
				}}
				onConfirm={() => {
					if (target !== null) {
						void sendSignal(target.entry, target.action);
					}
				}}
			/>
		</section>
	);
}
