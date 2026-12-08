import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { type UIEvent, useCallback, useEffect, useRef, useState } from "react";

import { humanizeError } from "../../../api/client";
import { dockerApi } from "../../../api/docker";
import type { Container } from "../../../api/types";
import { ConfirmDialog } from "../../../components/ConfirmDialog";
import { ContainerBadges } from "../../../components/ContainerBadges";
import { useOnline } from "../../../hooks/useOnline";
import { useSSE } from "../../../hooks/useSSE";
import { formatBytes, formatNumber } from "../../../lib/format";

export const Route = createFileRoute("/_authed/docker/$id")({
	component: DockerContainerPage,
});

// Журнал контейнера растёт без предела: показываем последние 2000 строк, а при
// следующем переполнении оставляем 1500, чтобы память не текла.
const maxLines = 2000;
const keepLines = 1500;
// initialTail — снимок для мгновенного заполнения буфера; поток затем
// повторяет последние replayOverlapLines строк, и первое событие схлопывает
// этот нахлёст, чтобы строки не задвоились. Значение зеркалит
// dockerReplayLines в internal/httpapi/docker.go: менять парой.
const initialTail = 200;
const replayOverlapLines = 100;
// returnDelayMs — короткая пауза, чтобы пользователь увидел всплывший статус
// действия перед возвратом к списку.
const returnDelayMs = 800;
const lineBreak = /\r?\n/;
const activeStates = new Set(["running", "paused", "restarting"]);

type ContainerAction = "stop" | "restart";

type HeaderState =
	| { kind: "loading" }
	| { kind: "missing" }
	| { kind: "error"; message: string }
	| { kind: "ready"; container: Container };

const actionLabels = new Map<ContainerAction, string>([
	["stop", "Остановить"],
	["restart", "Перезапустить"],
]);

const actionDescriptions = new Map<ContainerAction, string>([
	["stop", "Контейнер будет остановлен."],
	["restart", "Контейнер будет перезапущен."],
]);

const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-3 py-2 text-sm text-slate-200 hover:border-slate-500 disabled:opacity-40";

function capLines(lines: string[]): string[] {
	return lines.length > maxLines ? lines.slice(-keepLines) : lines;
}

function splitLines(text: string): string[] {
	const trimmed = text.endsWith("\n") ? text.slice(0, -1) : text;
	if (trimmed === "") {
		return [];
	}
	return trimmed.split(lineBreak);
}

// startPositions — все позиции в окне повтора, с которых мог начаться
// повтор: повтор покрывает до replayOverlapLines строк, поэтому более
// древние вхождения снимка не рассматриваем.
function startPositions(anchor: string[], line: string): number[] {
	const starts: number[] = [];
	const windowStart = Math.max(0, anchor.length - replayOverlapLines);
	for (let i = windowStart; i < anchor.length; i += 1) {
		if (anchor[i] === line) {
			starts.push(i);
		}
	}
	return starts;
}

// ContainerLogs держит журнал контейнера: снимок последних строк, затем живой
// SSE-поток. Следование за потоком можно выключить — новые строки всё равно
// дописываются, но экран не дёргается вниз.
function ContainerLogs({
	id,
	active = true,
}: {
	id: string;
	active?: boolean;
}) {
	const [lines, setLines] = useState<string[]>([]);
	const [ready, setReady] = useState(false);
	const [error, setError] = useState<string | null>(null);
	const [follow, setFollow] = useState(true);
	const mountedRef = useRef(true);
	const mergeRef = useRef(false);
	// Снимок строк на момент loadTail: повтор потока — суффикс именно его.
	const anchorRef = useRef<string[]>([]);
	// Строки, пришедшие после (пере)подключения, но ещё не показанные: ждём
	// конца повтора, чтобы схлопнуть его целиком, а не первым вхождением.
	const pendingRef = useRef<string[]>([]);
	// Позиции-кандидаты в снимке, с которых мог начаться повтор.
	const startsRef = useRef<number[]>([]);
	const atBottomRef = useRef(true);
	const endRef = useRef<HTMLDivElement>(null);

	const loadTail = useCallback(async () => {
		try {
			const text = await dockerApi.logs(id, initialTail);
			if (!mountedRef.current) {
				return;
			}
			const snapshot = capLines(splitLines(text));
			anchorRef.current = snapshot;
			pendingRef.current = [];
			startsRef.current = [];
			mergeRef.current = true;
			setLines(snapshot);
			setError(null);
		} catch (cause) {
			if (mountedRef.current) {
				setError(humanizeError(cause));
			}
		}
	}, [id]);

	useEffect(() => {
		mountedRef.current = true;
		const task = async () => {
			await loadTail();
			if (mountedRef.current) {
				setReady(true);
			}
		};
		void task();
		return () => {
			mountedRef.current = false;
		};
	}, [loadTail]);

	const appendLine = useCallback((line: string) => {
		if (!mergeRef.current) {
			setLines((prev) => capLines([...prev, line]));
			return;
		}
		// Режим слияния после (пере)подключения: поток сначала цельным
		// префиксом повторяет хвост снимка, затем шлёт живое. Одиночный
		// indexOf на повторяющихся строках находил первое вхождение и терял
		// данные, поэтому ведём все позиции-кандидаты, с которых мог начаться
		// повтор, и сверяем входящие с цепочкой снимка, а не с одной строкой.
		// Первая строка за пределами нахлёста — точно живая (повтор идёт
		// цельным префиксом): сшиваем префикс снимка до начала повтора со
		// всеми накопленными строками, слияние завершено. Короткий повтор при
		// тихом контейнере висит в накоплении до первой живой строки — это
		// дубли, их и так видно; следующий loadTail при переподключении всё
		// равно переснимает хвост.
		const anchor = anchorRef.current;
		const pending = [...pendingRef.current, line];
		const at = pending.length - 1;
		if (at === 0) {
			const firstStarts = startPositions(anchor, line);
			if (firstStarts.length === 0) {
				// Первая строка не из снимка — повтора нет, всё входящее живое.
				pendingRef.current = [];
				mergeRef.current = false;
				setLines((prev) => capLines([...prev, ...pending]));
				return;
			}
			startsRef.current = firstStarts;
			pendingRef.current = pending;
			return;
		}
		const starts = startsRef.current;
		const inBounds = starts.filter(
			(i) => i + at < anchor.length && anchor[i + at] === line,
		);
		const beyond = starts.filter((i) => i + at >= anchor.length);
		if (inBounds.length > 0) {
			// Нахлёст продолжается: это дубли уже видимых строк, ждём дальше.
			startsRef.current = [...inBounds, ...beyond];
			pendingRef.current = pending;
			return;
		}
		// Живая строка завершила повтор: дальше снимка ни одна гипотеза не
		// заглядывает впустую. Берём самую раннюю из уцелевших позиций
		// (самый длинный повтор), чтобы не потерять данные; если не уцелело
		// ничего — самую позднюю из погибших (самый короткий повтор), чтобы
		// не потерять данные и там. Пустой набор невозможен (гипотезы либо
		// живы, либо погибли именно на этой строке), но фолбэк страхует от
		// -Infinity в срезе: тогда повтор не схлопываем, только дописываем.
		const cut =
			beyond.length > 0
				? Math.min(...beyond)
				: starts.length > 0
					? Math.max(...starts)
					: anchor.length;
		startsRef.current = [];
		pendingRef.current = [];
		mergeRef.current = false;
		setLines(capLines([...anchor.slice(0, cut), ...pending]));
	}, []);

	useSSE<{ line?: string }>(`/api/stream/docker/${id}/logs`, {
		enabled: ready && active,
		eventName: "line",
		onMessage: (data) => {
			if (typeof data.line === "string") {
				appendLine(data.line);
			}
		},
		onReconnect: loadTail,
	});

	// Автоскролл только при включённом следовании и только когда пользователь
	// уже у нижней кромки: иначе чтение середины журнала дёргалось бы вниз.
	useEffect(() => {
		if (!follow || !atBottomRef.current || lines.length === 0) {
			return;
		}
		const end = endRef.current;
		if (end !== null && typeof end.scrollIntoView === "function") {
			end.scrollIntoView({ block: "end" });
		}
	}, [lines, follow]);

	function toggleFollow() {
		if (!follow) {
			atBottomRef.current = true;
		}
		setFollow(!follow);
	}

	function handleScroll(event: UIEvent<HTMLDivElement>) {
		const element = event.currentTarget;
		atBottomRef.current =
			element.scrollHeight - element.scrollTop - element.clientHeight < 48;
	}

	return (
		<div className="overflow-hidden rounded-xl border border-slate-800 bg-slate-950/60">
			<div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 px-3 py-2 text-xs">
				<button
					type="button"
					onClick={toggleFollow}
					aria-pressed={follow}
					className={
						follow
							? "rounded-lg bg-emerald-600 px-3 py-1 font-medium text-white"
							: "rounded-lg border border-slate-700 px-3 py-1 text-slate-300"
					}
				>
					Следовать
				</button>
				<span className="text-slate-500">
					{formatNumber(lines.length)} строк
				</span>
			</div>
			{error === null ? null : (
				<p role="alert" className="px-3 pt-2 text-sm text-rose-400">
					{error}
				</p>
			)}
			<div
				data-testid="container-log"
				role="log"
				aria-label="Журнал контейнера"
				onScroll={handleScroll}
				className="max-h-[60dvh] min-h-40 overflow-auto p-3"
			>
				<pre className="whitespace-pre-wrap break-words font-mono text-xs text-slate-200">
					{lines.length === 0
						? ready
							? "Журнал пуст."
							: "Загружаю журнал…"
						: lines.join("\n")}
				</pre>
				<div ref={endRef} aria-hidden />
			</div>
		</div>
	);
}

function DockerContainerPage() {
	const { id } = Route.useParams();
	const navigate = useNavigate();
	const online = useOnline();
	const [state, setState] = useState<HeaderState>({ kind: "loading" });
	const [pending, setPending] = useState<ContainerAction | null>(null);
	const [acting, setActing] = useState(false);
	const [actionError, setActionError] = useState<string | null>(null);
	const mountedRef = useRef(true);
	const returnTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

	const load = useCallback(async () => {
		try {
			const items = await dockerApi.list();
			if (!mountedRef.current) {
				return;
			}
			const found = items.find((item) => item.id === id);
			setState(
				found === undefined
					? { kind: "missing" }
					: { kind: "ready", container: found },
			);
		} catch (cause) {
			if (mountedRef.current) {
				setState({ kind: "error", message: humanizeError(cause) });
			}
		}
	}, [id]);

	useEffect(() => {
		mountedRef.current = true;
		const task = async () => {
			await load();
		};
		void task();
		return () => {
			mountedRef.current = false;
			if (returnTimerRef.current !== null) {
				clearTimeout(returnTimerRef.current);
			}
		};
	}, [load]);

	async function runAction(action: ContainerAction) {
		setActing(true);
		setActionError(null);
		try {
			await dockerApi.action(id, action);
			if (!mountedRef.current) {
				return;
			}
			setPending(null);
			// Возврат к списку отложен: пользователь должен увидеть, что действие
			// принято, а не мгновенную смену экрана.
			returnTimerRef.current = setTimeout(() => {
				void navigate({ to: "/docker" });
			}, returnDelayMs);
		} catch (cause) {
			if (mountedRef.current) {
				setActionError(humanizeError(cause));
			}
		} finally {
			if (mountedRef.current) {
				setActing(false);
			}
		}
	}

	if (state.kind === "loading") {
		return (
			<div
				data-testid="docker-detail-skeleton"
				aria-busy="true"
				className="h-40 animate-pulse rounded-xl bg-slate-900/60"
			/>
		);
	}

	if (state.kind === "missing") {
		return (
			<div className="space-y-3">
				<BackLink />
				<p className="text-sm text-slate-400">Контейнер не найден.</p>
			</div>
		);
	}

	if (state.kind === "error") {
		return (
			<div className="space-y-3">
				<BackLink />
				<div className="space-y-3 rounded-xl border border-slate-800 p-4 text-center">
					<p role="alert" className="text-sm text-rose-400">
						{state.message}
					</p>
					<button
						type="button"
						onClick={() => {
							void load();
						}}
						className="rounded-lg bg-emerald-600 px-4 py-2 text-sm font-medium"
					>
						Повторить
					</button>
				</div>
			</div>
		);
	}

	const { container } = state;
	const stoppable = activeStates.has(container.state);

	return (
		<div className="space-y-4">
			<BackLink />
			<header className="flex flex-wrap items-start justify-between gap-3">
				<div className="min-w-0 space-y-1">
					<h1 className="truncate text-lg font-semibold">{container.name}</h1>
					<p
						className="truncate font-mono text-xs text-slate-500"
						title={container.image}
					>
						{container.image}
					</p>
					<div className="flex flex-wrap items-center gap-2 text-xs text-slate-400">
						<ContainerBadges
							state={container.state}
							health={container.health}
						/>
						<span>
							CPU {formatNumber(container.cpu, 1)}% · RAM{" "}
							{formatBytes(container.memUsed)} из{" "}
							{formatBytes(container.memMax)}
						</span>
					</div>
				</div>
				<div className="flex flex-wrap gap-2">
					<button
						type="button"
						onClick={() => {
							setActionError(null);
							setPending("stop");
						}}
						disabled={!stoppable || acting || !online}
						title={online ? undefined : "Нет сети"}
						className={`${secondaryButtonClass} text-rose-300 hover:border-rose-500`}
					>
						Стоп
					</button>
					<button
						type="button"
						onClick={() => {
							setActionError(null);
							setPending("restart");
						}}
						disabled={!stoppable || acting || !online}
						title={online ? undefined : "Нет сети"}
						className={secondaryButtonClass}
					>
						Перезапустить
					</button>
				</div>
			</header>

			{actionError !== null && pending === null ? (
				<p role="alert" className="text-sm text-rose-400">
					{actionError}
				</p>
			) : null}

			<ContainerLogs
				key={container.id}
				id={container.id}
				active={activeStates.has(container.state)}
			/>

			<ConfirmDialog
				open={pending !== null}
				title={
					pending === null
						? ""
						: `${actionLabels.get(pending) ?? ""} «${container.name}»?`
				}
				description={
					actionError ??
					(pending === null
						? "Подтвердите действие."
						: (actionDescriptions.get(pending) ?? "Подтвердите действие."))
				}
				confirmLabel={
					pending === null ? "Подтвердить" : (actionLabels.get(pending) ?? "")
				}
				tone={pending === "stop" ? "danger" : "primary"}
				busy={acting}
				onCancel={() => {
					if (!acting) {
						setPending(null);
						setActionError(null);
					}
				}}
				onConfirm={() => {
					if (pending !== null) {
						void runAction(pending);
					}
				}}
			/>
		</div>
	);
}

function BackLink() {
	return (
		<Link to="/docker" className="text-sm text-slate-400 hover:text-slate-200">
			← Все контейнеры
		</Link>
	);
}
