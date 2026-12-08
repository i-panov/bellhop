import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useCallback, useEffect, useRef, useState } from "react";

import { humanizeError } from "../../../api/client";
import { type ScriptInput, scriptsApi } from "../../../api/scripts";
import type { Run, Script } from "../../../api/types";
import { ConfirmDialog } from "../../../components/ConfirmDialog";
import { ScriptForm } from "../../../components/ScriptForm";
import { ScriptRunButton } from "../../../components/ScriptRunButton";
import { useOnline } from "../../../hooks/useOnline";
import { usePasskey } from "../../../hooks/usePasskey";
import { mapPasskeyProblem } from "../../../lib/confirmDangerous";
import {
	formatDuration,
	formatStartedAt,
	runStatusLabel,
	runStatusTone,
} from "../../../lib/format";

export const Route = createFileRoute("/_authed/scripts/$id")({
	component: ScriptDetailPage,
});

type DetailState =
	| { kind: "loading" }
	| { kind: "missing" }
	| { kind: "error"; message: string }
	| { kind: "ready"; script: Script; runs: Run[] };

function RunRow({ run }: { run: Run }) {
	return (
		<li className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-slate-900/60 px-3 py-2 text-xs">
			<span className="flex items-center gap-2">
				<Link
					to="/runs/$runId"
					params={{ runId: String(run.id) }}
					className="text-emerald-400 hover:text-emerald-300"
				>
					#{run.id}
				</Link>
				<span className={runStatusTone(run.status)}>
					{runStatusLabel(run.status)}
				</span>
			</span>
			<span className="text-slate-500">
				{run.status === "running" ? "выполняется" : `код ${run.exitCode}`} ·{" "}
				{formatDuration(run.startedAt, run.finishedAt)} ·{" "}
				{formatStartedAt(run.startedAt)}
			</span>
			<p
				className="w-full truncate font-mono text-slate-500"
				title={run.device}
			>
				{run.device}
			</p>
		</li>
	);
}

function RunsList({ runs }: { runs: Run[] }) {
	return (
		<section className="space-y-2">
			<h2 className="text-sm font-semibold text-slate-300">
				Последние запуски
			</h2>
			{runs.length === 0 ? (
				<p className="text-sm text-slate-500">Запусков пока нет.</p>
			) : (
				<ul className="space-y-1">
					{runs.map((run) => (
						<RunRow key={run.id} run={run} />
					))}
				</ul>
			)}
		</section>
	);
}

function ScriptDetailView({
	script,
	runs,
	onSave,
	onDelete,
}: {
	script: Script;
	runs: Run[];
	onSave: (input: ScriptInput) => Promise<void>;
	onDelete: () => void;
}) {
	const command = script.path;
	const online = useOnline();
	return (
		<div className="space-y-5">
			<div className="flex items-start justify-between gap-3">
				<div className="min-w-0 space-y-1">
					<Link
						to="/scripts"
						className="text-sm text-slate-400 hover:text-slate-200"
					>
						← Все скрипты
					</Link>
					<h1 className="text-lg font-semibold">{script.name}</h1>
					<p className="truncate font-mono text-xs text-slate-500">{command}</p>
				</div>
				<ScriptRunButton script={script} />
			</div>

			<ScriptForm
				key={script.id}
				initial={script}
				submitLabel="Сохранить"
				onSubmit={onSave}
			/>

			<div>
				<button
					type="button"
					onClick={onDelete}
					disabled={!online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className="rounded-lg border border-rose-900 px-3 py-2 text-sm text-rose-300 hover:border-rose-600"
				>
					Удалить скрипт
				</button>
			</div>

			<RunsList runs={runs} />
		</div>
	);
}

function ScriptDetailPage() {
	const { id } = Route.useParams();
	const navigate = useNavigate();
	const { withStepUp } = usePasskey();
	const scriptId = Number(id);
	const [state, setState] = useState<DetailState>({ kind: "loading" });
	const [deleteOpen, setDeleteOpen] = useState(false);
	const [deleting, setDeleting] = useState(false);
	const [deleteError, setDeleteError] = useState<string | null>(null);
	const mountedRef = useRef(true);

	const load = useCallback(async () => {
		if (!Number.isInteger(scriptId) || scriptId <= 0) {
			if (mountedRef.current) {
				setState({ kind: "missing" });
			}
			return;
		}
		try {
			const [items, runs] = await Promise.all([
				scriptsApi.list(),
				scriptsApi.runs.forScript(scriptId),
			]);
			if (!mountedRef.current) {
				return;
			}
			const found = items.find((item) => item.id === scriptId);
			setState(
				found === undefined
					? { kind: "missing" }
					: { kind: "ready", script: found, runs },
			);
		} catch (cause) {
			if (mountedRef.current) {
				setState({ kind: "error", message: humanizeError(cause) });
			}
		}
	}, [scriptId]);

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

	function retry() {
		setState({ kind: "loading" });
		void load();
	}

	async function save(input: ScriptInput) {
		// PATCH dangerous-скрипта защищён step-up так же, как запуск.
		const updated = await withStepUp(() => scriptsApi.update(scriptId, input));
		setState((prev) =>
			prev.kind === "ready"
				? {
						kind: "ready",
						script: { ...prev.script, ...input, ...updated },
						runs: prev.runs,
					}
				: prev,
		);
	}

	async function remove() {
		setDeleting(true);
		setDeleteError(null);
		try {
			// Удаление скрипта защищено step-up так же, как сохранение.
			await withStepUp(() => scriptsApi.remove(scriptId));
			await navigate({ to: "/scripts" });
		} catch (cause) {
			const problem = mapPasskeyProblem(cause);
			setDeleteError(problem === null ? humanizeError(cause) : problem.message);
		} finally {
			setDeleting(false);
		}
	}

	if (state.kind === "loading") {
		return (
			<div
				data-testid="script-skeleton"
				aria-busy="true"
				className="h-40 animate-pulse rounded-xl bg-slate-900/60"
			/>
		);
	}

	if (state.kind === "missing") {
		return <p className="text-sm text-slate-400">Скрипт не найден.</p>;
	}

	if (state.kind === "error") {
		return (
			<div className="space-y-3 rounded-xl border border-slate-800 p-4 text-center">
				<p role="alert" className="text-sm text-rose-400">
					{state.message}
				</p>
				<button
					type="button"
					onClick={retry}
					className="rounded-lg bg-emerald-600 px-4 py-2 text-sm font-medium"
				>
					Повторить
				</button>
			</div>
		);
	}

	return (
		<>
			<ScriptDetailView
				script={state.script}
				runs={state.runs}
				onSave={save}
				onDelete={() => {
					setDeleteError(null);
					setDeleteOpen(true);
				}}
			/>
			<ConfirmDialog
				open={deleteOpen}
				title={`Удалить «${state.script.name}»?`}
				description={
					deleteError ??
					"Скрипт исчезнет из реестра. История запусков и файлы логов будут удалены."
				}
				confirmLabel="Удалить"
				tone="danger"
				busy={deleting}
				onCancel={() => {
					if (!deleting) {
						setDeleteOpen(false);
					}
				}}
				onConfirm={() => {
					void remove();
				}}
			/>
		</>
	);
}
