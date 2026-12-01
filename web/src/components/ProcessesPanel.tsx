import { useState } from "react";

import type { ProcessEntry } from "../api/types";
import { useProcesses } from "../hooks/useProcesses";
import { formatBytes, formatClock, formatNumber } from "../lib/format";

const cardClass =
	"space-y-3 rounded-xl border border-slate-800 bg-slate-900/60 p-4";
const primaryButtonClass =
	"rounded-lg bg-emerald-600 px-3 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40";
const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-200 hover:border-slate-500 disabled:opacity-40";

type ProcessSort = "cpu" | "ram";

const sortOptions: readonly { value: ProcessSort; label: string }[] = [
	{ value: "cpu", label: "По CPU" },
	{ value: "ram", label: "По памяти" },
];

function ProcessRow({ entry }: { entry: ProcessEntry }) {
	// У потоков ядра cmdline пуст: в подсказке остаётся хотя бы имя.
	const command = entry.cmdline === "" ? entry.name : entry.cmdline;
	return (
		<tr className="border-t border-slate-800 align-top">
			<td
				className="max-w-0 truncate py-1.5 pr-2 text-slate-100"
				title={command}
			>
				{entry.name}
			</td>
			<td className="py-1.5 pr-2 font-mono text-slate-500">{entry.pid}</td>
			<td className="py-1.5 pr-2 tabular-nums text-slate-300">
				{formatNumber(entry.cpu, 1)}%
			</td>
			<td className="py-1.5 pr-2 tabular-nums text-slate-400">
				{formatBytes(entry.rss)}
			</td>
			{/* На узком экране колонка скрыта, но команда остаётся в title. */}
			<td
				className="hidden max-w-0 truncate py-1.5 text-slate-500 sm:table-cell"
				title={command}
			>
				{entry.cmdline === "" ? "—" : entry.cmdline}
			</td>
		</tr>
	);
}

function ProcessTable({ entries }: { entries: ProcessEntry[] }) {
	if (entries.length === 0) {
		return <p className="text-sm text-slate-500">Процессов нет.</p>;
	}
	return (
		<table className="w-full table-fixed text-left text-xs">
			<thead>
				<tr className="text-[11px] uppercase tracking-wide text-slate-500">
					<th scope="col" className="pb-1 pr-2 font-medium">
						Процесс
					</th>
					<th scope="col" className="w-14 pb-1 pr-2 font-medium">
						PID
					</th>
					<th scope="col" className="w-16 pb-1 pr-2 font-medium">
						CPU
					</th>
					<th scope="col" className="w-24 pb-1 pr-2 font-medium">
						Память
					</th>
					<th scope="col" className="hidden pb-1 font-medium sm:table-cell">
						Команда
					</th>
				</tr>
			</thead>
			<tbody>
				{entries.map((entry) => (
					<ProcessRow key={`${entry.pid}-${entry.name}`} entry={entry} />
				))}
			</tbody>
		</table>
	);
}

function SortSwitch({
	sort,
	onChange,
}: {
	sort: ProcessSort;
	onChange: (sort: ProcessSort) => void;
}) {
	return (
		<div
			role="tablist"
			aria-label="Сортировка процессов"
			className="flex w-fit gap-1 rounded-lg bg-slate-950/60 p-1 text-xs"
		>
			{sortOptions.map((option) => {
				const selected = option.value === sort;
				return (
					<button
						key={option.value}
						type="button"
						role="tab"
						aria-selected={selected}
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
	const [sort, setSort] = useState<ProcessSort>("cpu");
	const list = processes.list;
	const entries =
		list === null ? [] : sort === "cpu" ? list.topCPU : list.topRAM;

	return (
		<section aria-labelledby="processes-title" className={cardClass}>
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

			{list === null && !processes.busy && processes.error === null ? (
				<p className="text-sm text-slate-500">Нажмите „Обновить“</p>
			) : null}

			{list === null ? null : (
				<>
					<SortSwitch sort={sort} onChange={setSort} />
					<ProcessTable entries={entries} />
				</>
			)}
		</section>
	);
}
