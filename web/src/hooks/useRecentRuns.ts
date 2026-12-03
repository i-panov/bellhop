import { useEffect, useState } from "react";

import { humanizeError } from "../api/client";
import { scriptsApi } from "../api/scripts";
import type { Run } from "../api/types";

export type RecentRunsState =
	| { kind: "loading" }
	| { kind: "error"; message: string }
	| { kind: "ready"; runs: Run[]; names: Map<number, string> };

// useRecentRuns загружает последние запуски и имена скриптов. Кроме
// монтирования список перечитывается, когда меняется refetchKey — счётчик
// событий run из общего потока. Эффект зависит только от ключа: загруженные
// данные не должны становиться поводом для следующего запроса.
export function useRecentRuns(refetchKey: number): RecentRunsState {
	const [state, setState] = useState<RecentRunsState>({ kind: "loading" });

	useEffect(() => {
		// Ключ читается только как зависимость эффекта.
		void refetchKey;
		let active = true;
		const load = async () => {
			const [runsResult, scriptsResult] = await Promise.allSettled([
				scriptsApi.runs.recent(),
				scriptsApi.list(),
			]);
			if (!active) {
				return;
			}
			if (runsResult.status === "rejected") {
				setState({
					kind: "error",
					message: humanizeError(runsResult.reason),
				});
				return;
			}
			const names = new Map<number, string>();
			if (
				scriptsResult.status === "fulfilled" &&
				Array.isArray(scriptsResult.value)
			) {
				for (const script of scriptsResult.value) {
					names.set(script.id, script.name);
				}
			}
			const recentRuns = Array.isArray(runsResult.value)
				? runsResult.value
				: [];
			setState({ kind: "ready", runs: recentRuns, names });
		};
		// Обёртка с await: setState после загрузки не должен выглядеть для
		// react-hooks/set-state-in-effect синхронным изменением состояния.
		const task = async () => {
			await load();
		};
		void task();
		return () => {
			active = false;
		};
	}, [refetchKey]);

	return state;
}
