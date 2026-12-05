import * as Switch from "@radix-ui/react-switch";
import { createFileRoute, Link } from "@tanstack/react-router";
import { RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import { ApiError, humanizeError } from "../../../api/client";
import { dockerApi } from "../../../api/docker";
import type { Container } from "../../../api/types";
import { ConfirmDialog } from "../../../components/ConfirmDialog";
import { ContainerBadges } from "../../../components/ContainerBadges";
import { useOnline } from "../../../hooks/useOnline";
import { useVisible } from "../../../hooks/useVisible";
import { formatBytes, formatNumber } from "../../../lib/format";

export const Route = createFileRoute("/_authed/docker/")({
	component: DockerPage,
});

const autoRefreshIntervalMs = 5000;
const noProjectLabel = "Без проекта";
const dockerUnavailableCode = "docker_unavailable";

type ContainerAction = "start" | "stop" | "restart";

type ListState =
	| { kind: "loading" }
	| { kind: "error"; message: string; unavailable: boolean }
	| { kind: "ready"; items: Container[] };

type PendingAction = { container: Container; action: ContainerAction };

type ProjectGroup = { project: string; items: Container[] };

const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-3 py-2 text-sm text-slate-200 hover:border-slate-500 disabled:opacity-40";

const actionLabels = new Map<ContainerAction, string>([
	["start", "Запустить"],
	["stop", "Остановить"],
	["restart", "Перезапустить"],
]);

const actionDescriptions = new Map<ContainerAction, string>([
	["start", "Контейнер будет запущен."],
	["stop", "Контейнер будет остановлен."],
	["restart", "Контейнер будет перезапущен."],
]);

function toErrorState(cause: unknown): ListState {
	return {
		kind: "error",
		message: humanizeError(cause),
		unavailable:
			cause instanceof ApiError && cause.code === dockerUnavailableCode,
	};
}

// groupByProject сохраняет порядок бэкенда: группы идут по первому вхождению,
// а контейнеры внутри уже отсортированы. Пустой проект — отдельная группа.
function groupByProject(items: Container[]): ProjectGroup[] {
	const groups = new Map<string, Container[]>();
	for (const item of items) {
		const key = item.project === "" ? noProjectLabel : item.project;
		const bucket = groups.get(key);
		if (bucket === undefined) {
			groups.set(key, [item]);
		} else {
			bucket.push(item);
		}
	}
	return Array.from(groups, ([project, groupItems]) => ({
		project,
		items: groupItems,
	}));
}

function ContainerPorts({ ports }: { ports: string[] }) {
	if (ports.length === 0) {
		return <p className="text-xs text-slate-500">Порты не проброшены</p>;
	}
	return (
		<ul aria-label="Порты" className="flex flex-wrap gap-1">
			{ports.map((port) => (
				<li
					key={port}
					className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-slate-300"
				>
					{port}
				</li>
			))}
		</ul>
	);
}

function ContainerCard({
	container,
	busy,
	onAction,
}: {
	container: Container;
	busy: boolean;
	onAction: (container: Container, action: ContainerAction) => void;
}) {
	const running = container.state === "running";
	const online = useOnline();
	return (
		<li className="rounded-xl border border-slate-800 bg-slate-900/60 p-3">
			<div className="flex flex-wrap items-center gap-2">
				<Link
					to="/docker/$id"
					params={{ id: container.id }}
					className="font-medium hover:text-emerald-300"
				>
					{container.name}
				</Link>
				<ContainerBadges state={container.state} health={container.health} />
			</div>
			<p
				className="mt-0.5 truncate font-mono text-xs text-slate-500"
				title={container.image}
			>
				{container.image}
			</p>

			<p className="mt-2 text-xs text-slate-300">
				CPU {formatNumber(container.cpu, 1)}% · RAM{" "}
				{formatBytes(container.memUsed)} из {formatBytes(container.memMax)}
			</p>
			<div className="mt-2">
				<ContainerPorts ports={container.ports} />
			</div>

			<div className="mt-3 flex flex-wrap gap-2">
				<button
					type="button"
					onClick={() => onAction(container, "start")}
					disabled={running || busy || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className={secondaryButtonClass}
				>
					Запустить
				</button>
				<button
					type="button"
					onClick={() => onAction(container, "stop")}
					disabled={!running || busy || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className={`${secondaryButtonClass} text-rose-300 hover:border-rose-500`}
				>
					Остановить
				</button>
				<button
					type="button"
					onClick={() => onAction(container, "restart")}
					disabled={!running || busy || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className={secondaryButtonClass}
				>
					Перезапустить
				</button>
			</div>
		</li>
	);
}

function UnavailableCard({ onRetry }: { onRetry: () => void }) {
	return (
		<div
			data-testid="docker-unavailable"
			className="space-y-2 rounded-xl border border-slate-800 p-5 text-center"
		>
			<p className="font-medium">Docker недоступен</p>
			<p className="text-sm text-slate-400">
				на хосте не запущен демон или нет доступа к сокету
			</p>
			<button
				type="button"
				onClick={onRetry}
				className="rounded-lg bg-emerald-600 px-4 py-2 text-sm font-medium"
			>
				Повторить
			</button>
		</div>
	);
}

function DockerToolbar({
	summary,
	autoRefresh,
	refreshing,
	onAutoRefreshChange,
	onRefresh,
}: {
	summary: string;
	autoRefresh: boolean;
	refreshing: boolean;
	onAutoRefreshChange: (value: boolean) => void;
	onRefresh: () => void;
}) {
	return (
		<header className="flex flex-wrap items-center justify-between gap-2">
			<div>
				<h1 className="text-lg font-semibold">Docker</h1>
				<p className="text-xs text-slate-500">{summary}</p>
			</div>
			<div className="flex items-center gap-3">
				<span className="flex items-center gap-2 text-xs text-slate-400">
					<Switch.Root
						checked={autoRefresh}
						onCheckedChange={onAutoRefreshChange}
						aria-label="Автообновление"
						className="h-6 w-10 rounded-full bg-slate-700 data-[state=checked]:bg-emerald-600"
					>
						<Switch.Thumb className="block h-5 w-5 translate-x-0.5 rounded-full bg-white transition-transform data-[state=checked]:translate-x-4" />
					</Switch.Root>
					Автообновление
				</span>
				<button
					type="button"
					onClick={onRefresh}
					disabled={refreshing}
					aria-label="Обновить"
					className="rounded-lg border border-slate-700 p-2 text-slate-200 hover:border-slate-500 disabled:opacity-40"
				>
					<RefreshCw
						size={16}
						aria-hidden
						className={refreshing ? "animate-spin" : undefined}
					/>
				</button>
			</div>
		</header>
	);
}

function DockerPage() {
	const [state, setState] = useState<ListState>({ kind: "loading" });
	const [refreshing, setRefreshing] = useState(false);
	const [autoRefresh, setAutoRefresh] = useState(false);
	const [pending, setPending] = useState<PendingAction | null>(null);
	const [busyId, setBusyId] = useState<string | null>(null);
	const [actionError, setActionError] = useState<string | null>(null);
	const online = useOnline();
	const visible = useVisible();
	const mountedRef = useRef(true);
	const loadingRef = useRef(false);

	const load = useCallback(async () => {
		if (loadingRef.current) {
			return;
		}
		loadingRef.current = true;
		try {
			const items = await dockerApi.list();
			if (mountedRef.current) {
				setState({ kind: "ready", items: Array.isArray(items) ? items : [] });
			}
		} catch (cause) {
			if (mountedRef.current) {
				setState(toErrorState(cause));
			}
		} finally {
			loadingRef.current = false;
			if (mountedRef.current) {
				setRefreshing(false);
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

	// Автообновление выключено по умолчанию: список опрашивается только по
	// явному включению тумблера, чтобы не будить радио без нужды.
	useEffect(() => {
		if (!autoRefresh || !online || !visible) {
			return;
		}
		// Возврат на вкладку или в сеть — сразу свежий снимок, дальше по таймеру.
		const task = async () => {
			await load();
		};
		void task();
		const timer = setInterval(() => {
			void load();
		}, autoRefreshIntervalMs);
		return () => clearInterval(timer);
	}, [autoRefresh, online, visible, load]);

	function refresh() {
		setRefreshing(true);
		void load();
	}

	async function runAction(container: Container, action: ContainerAction) {
		setBusyId(container.id);
		setActionError(null);
		try {
			await dockerApi.action(container.id, action);
			if (!mountedRef.current) {
				return;
			}
			setPending(null);
			await load();
		} catch (cause) {
			if (mountedRef.current) {
				setActionError(humanizeError(cause));
			}
		} finally {
			if (mountedRef.current) {
				setBusyId(null);
			}
		}
	}

	function requestAction(container: Container, action: ContainerAction) {
		setActionError(null);
		// Запуск безопасен и подтверждения не требует; остановка и перезапуск
		// прерывают работу сервиса, поэтому идут через модалку.
		if (action === "start") {
			void runAction(container, action);
			return;
		}
		setPending({ container, action });
	}

	function retry() {
		setState({ kind: "loading" });
		setRefreshing(true);
		void load();
	}

	const summary =
		state.kind === "ready"
			? `Контейнеров: ${formatNumber(state.items.length)}`
			: "Состояние контейнеров";

	return (
		<div className="space-y-4">
			<DockerToolbar
				summary={summary}
				autoRefresh={autoRefresh}
				refreshing={refreshing}
				onAutoRefreshChange={setAutoRefresh}
				onRefresh={refresh}
			/>

			{actionError !== null && pending === null ? (
				<p role="alert" className="text-sm text-rose-400">
					{actionError}
				</p>
			) : null}

			{state.kind === "loading" ? (
				<div
					data-testid="docker-skeleton"
					aria-busy="true"
					className="space-y-2"
				>
					<div className="h-24 animate-pulse rounded-xl bg-slate-900/60" />
					<div className="h-24 animate-pulse rounded-xl bg-slate-900/60" />
				</div>
			) : null}

			{state.kind === "error" ? (
				state.unavailable ? (
					<UnavailableCard onRetry={retry} />
				) : (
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
				)
			) : null}

			{state.kind === "ready" && state.items.length === 0 ? (
				<div className="rounded-xl border border-dashed border-slate-800 p-6 text-center">
					<p className="text-sm text-slate-400">Контейнеров нет</p>
				</div>
			) : null}

			{state.kind === "ready" && state.items.length > 0 ? (
				<div className="space-y-4">
					{groupByProject(state.items).map((group) => (
						<section key={group.project} className="space-y-2">
							<h2 className="text-sm font-semibold text-slate-300">
								{group.project}
							</h2>
							<ul className="space-y-2">
								{group.items.map((container) => (
									<ContainerCard
										key={container.id}
										container={container}
										busy={busyId === container.id}
										onAction={requestAction}
									/>
								))}
							</ul>
						</section>
					))}
				</div>
			) : null}

			<ConfirmDialog
				open={pending !== null}
				title={
					pending === null
						? ""
						: `${actionLabels.get(pending.action) ?? ""} «${pending.container.name}»?`
				}
				description={
					actionError ??
					(pending === null
						? "Подтвердите действие."
						: (actionDescriptions.get(pending.action) ??
							"Подтвердите действие."))
				}
				confirmLabel={
					pending === null
						? "Подтвердить"
						: (actionLabels.get(pending.action) ?? "")
				}
				tone={pending?.action === "stop" ? "danger" : "primary"}
				busy={busyId !== null}
				onCancel={() => {
					if (busyId === null) {
						setPending(null);
						setActionError(null);
					}
				}}
				onConfirm={() => {
					if (pending !== null) {
						void runAction(pending.container, pending.action);
					}
				}}
			/>
		</div>
	);
}
