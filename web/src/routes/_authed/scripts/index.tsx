import * as Switch from "@radix-ui/react-switch";
import { createFileRoute, Link } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import { humanizeError } from "../../../api/client";
import { scriptsApi } from "../../../api/scripts";
import type { Script } from "../../../api/types";
import { ConfirmDialog } from "../../../components/ConfirmDialog";
import { ScriptRunButton } from "../../../components/ScriptRunButton";
import { useLive } from "../../../hooks/useLiveEvents";
import { useOnline } from "../../../hooks/useOnline";
import { usePasskey } from "../../../hooks/usePasskey";
import { mapPasskeyProblem } from "../../../lib/confirmDangerous";

export const Route = createFileRoute("/_authed/scripts/")({
	component: ScriptsPage,
});

type ListState =
	| { kind: "loading" }
	| { kind: "error"; message: string }
	| { kind: "ready"; items: Script[] };

const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-2.5 py-2 text-sm text-slate-200 hover:border-slate-500 sm:px-3";

function ScriptRow({
	script,
	busy,
	error,
	onToggle,
	onDelete,
}: {
	script: Script;
	busy: boolean;
	error: string | null;
	onToggle: (script: Script, enabled: boolean) => void;
	onDelete: (script: Script) => void;
}) {
	const command = script.path;
	const online = useOnline();
	return (
		<li className="rounded-xl border border-slate-800 bg-slate-900/60 p-3">
			<div className="flex items-start gap-3">
				<div className="min-w-0 flex-1 space-y-1">
					<div className="flex flex-wrap items-center gap-2">
						<Link
							to="/scripts/$id"
							params={{ id: String(script.id) }}
							className="font-medium hover:text-emerald-300"
						>
							{script.name}
						</Link>
						<span className="rounded-full border border-slate-700 px-2 py-0.5 text-[11px] text-slate-400">
							файл
						</span>
						{script.group === "" ? null : (
							<span className="rounded-full bg-slate-800 px-2 py-0.5 text-[11px] text-slate-300">
								{script.group}
							</span>
						)}
						{script.dangerous ? (
							<span className="rounded-full border border-rose-800 bg-rose-500/10 px-2 py-0.5 text-[11px] text-rose-300">
								опасный
							</span>
						) : null}
					</div>
					{script.description === "" ? null : (
						<p className="truncate text-xs text-slate-500">
							{script.description}
						</p>
					)}
					<p
						className="truncate font-mono text-xs text-slate-400"
						title={command}
					>
						{command}
					</p>
				</div>
				<Switch.Root
					checked={script.enabled}
					onCheckedChange={(checked) => onToggle(script, checked)}
					disabled={busy}
					aria-label={
						script.enabled
							? `Выключить «${script.name}»`
							: `Включить «${script.name}»`
					}
					className="mt-1 h-6 w-10 shrink-0 rounded-full bg-slate-700 data-[state=checked]:bg-emerald-600 disabled:opacity-40"
				>
					<Switch.Thumb className="block h-5 w-5 translate-x-0.5 rounded-full bg-white transition-transform data-[state=checked]:translate-x-4" />
				</Switch.Root>
			</div>
			<div className="mt-2 flex flex-wrap items-center gap-2">
				<ScriptRunButton script={script} />
				{/* Пара вторичных действий переносится целиком: на узком экране
				    «Удалить» не должно отрываться от «Изменить». */}
				<div className="flex items-center gap-2">
					<Link
						to="/scripts/$id"
						params={{ id: String(script.id) }}
						className={secondaryButtonClass}
					>
						Изменить
					</Link>
					<button
						type="button"
						onClick={() => onDelete(script)}
						disabled={!online}
						title={online ? undefined : "Нет сети"}
						aria-disabled={online ? undefined : true}
						className={`${secondaryButtonClass} text-rose-300 hover:border-rose-500`}
					>
						Удалить
					</button>
				</div>
			</div>
			{error === null ? null : (
				<p role="alert" className="mt-2 text-xs text-rose-400">
					{error}
				</p>
			)}
		</li>
	);
}

function ScriptsPage() {
	const [state, setState] = useState<ListState>({ kind: "loading" });
	const [busyId, setBusyId] = useState<number | null>(null);
	const [toggleError, setToggleError] = useState<{
		id: number;
		message: string;
	} | null>(null);
	const [deleting, setDeleting] = useState<Script | null>(null);
	const [deleteError, setDeleteError] = useState<string | null>(null);
	const mountedRef = useRef(true);
	const loadGenerationRef = useRef(0);
	const { versions } = useLive();
	const { withStepUp } = usePasskey();

	const load = useCallback(async () => {
		const generation = loadGenerationRef.current;
		try {
			const items = await scriptsApi.list();
			if (mountedRef.current && generation === loadGenerationRef.current) {
				setState({ kind: "ready", items });
			}
		} catch (cause) {
			if (mountedRef.current && generation === loadGenerationRef.current) {
				setState({ kind: "error", message: humanizeError(cause) });
			}
		}
	}, []);

	// Список перечитывается и при монтировании, и на каждое изменение
	// реестра скриптов: эффект зависит только от счётчика версии и стабильной
	// загрузки, поэтому ответ сервера не запускает следующий запрос.
	useEffect(() => {
		// Счётчик — единственный повод перезапуска: смена данных не должна
		// становиться зависимостью эффекта.
		void versions.scripts;
		mountedRef.current = true;
		loadGenerationRef.current += 1;
		const task = async () => {
			await load();
		};
		void task();
		return () => {
			mountedRef.current = false;
		};
	}, [load, versions.scripts]);

	function retry() {
		setState({ kind: "loading" });
		void load();
	}

	function updateItems(updater: (items: Script[]) => Script[]) {
		setState((prev) =>
			prev.kind === "ready"
				? { kind: "ready", items: updater(prev.items) }
				: prev,
		);
	}

	async function toggle(script: Script, enabled: boolean) {
		setBusyId(script.id);
		setToggleError(null);
		const previous = script.enabled;
		// Оптимистично: тумблер переключается сразу, а не после ответа сервера.
		updateItems((items) =>
			items.map((item) =>
				item.id === script.id ? { ...item, enabled } : item,
			),
		);
		try {
			// Правка опасного скрипта требует step-up даже при выключении флага.
			await withStepUp(() => scriptsApi.update(script.id, { enabled }));
		} catch (cause) {
			// Откат и ошибка рядом со строкой: список длинный, верх страницы
			// при прокрутке не виден.
			updateItems((items) =>
				items.map((item) =>
					item.id === script.id ? { ...item, enabled: previous } : item,
				),
			);
			setToggleError({ id: script.id, message: humanizeError(cause) });
		} finally {
			setBusyId(null);
		}
	}

	function askDelete(script: Script) {
		setDeleteError(null);
		setDeleting(script);
	}

	async function confirmDelete(script: Script) {
		setBusyId(script.id);
		setDeleteError(null);
		try {
			// Удаление скрипта защищено step-up так же, как правка и запуск.
			await withStepUp(() => scriptsApi.remove(script.id));
			setDeleting(null);
			updateItems((items) => items.filter((item) => item.id !== script.id));
		} catch (cause) {
			const problem = mapPasskeyProblem(cause);
			setDeleteError(problem === null ? humanizeError(cause) : problem.message);
		} finally {
			setBusyId(null);
		}
	}

	return (
		<div className="space-y-4">
			<div className="flex items-center justify-between">
				<h1 className="text-lg font-semibold">Скрипты</h1>
				<Link
					to="/scripts/new"
					className="flex items-center gap-1 rounded-lg bg-emerald-600 px-3 py-2 text-sm font-medium"
				>
					<Plus size={16} aria-hidden />
					Добавить
				</Link>
			</div>

			{state.kind === "loading" ? (
				<div
					data-testid="scripts-skeleton"
					aria-busy="true"
					className="space-y-2"
				>
					<div className="h-20 animate-pulse rounded-xl bg-slate-900/60" />
					<div className="h-20 animate-pulse rounded-xl bg-slate-900/60" />
					<div className="h-20 animate-pulse rounded-xl bg-slate-900/60" />
				</div>
			) : null}

			{state.kind === "error" ? (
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
			) : null}

			{state.kind === "ready" && state.items.length === 0 ? (
				<div className="space-y-2 rounded-xl border border-dashed border-slate-800 p-6 text-center">
					<p className="text-sm text-slate-400">Скриптов пока нет.</p>
					<Link
						to="/scripts/new"
						className="inline-block rounded-lg border border-slate-700 px-3 py-2 text-sm"
					>
						Добавить скрипт
					</Link>
				</div>
			) : null}

			{state.kind === "ready" && state.items.length > 0 ? (
				<ul className="space-y-2">
					{state.items.map((script) => (
						<ScriptRow
							key={script.id}
							script={script}
							busy={busyId === script.id}
							error={toggleError?.id === script.id ? toggleError.message : null}
							onToggle={(item, enabled) => {
								void toggle(item, enabled);
							}}
							onDelete={askDelete}
						/>
					))}
				</ul>
			) : null}

			<ConfirmDialog
				open={deleting !== null}
				title={
					deleting === null ? "Удалить скрипт?" : `Удалить «${deleting.name}»?`
				}
				description={
					deleteError ??
					"Скрипт исчезнет из реестра. История запусков и файлы логов будут удалены."
				}
				confirmLabel="Удалить"
				tone="danger"
				busy={busyId !== null}
				onCancel={() => {
					if (busyId === null) {
						setDeleting(null);
					}
				}}
				onConfirm={() => {
					if (deleting !== null) {
						void confirmDelete(deleting);
					}
				}}
			/>
		</div>
	);
}
