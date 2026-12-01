import { useCallback, useRef, useState } from "react";

import { ApiError, humanizeError } from "../api/client";
import { processesApi } from "../api/processes";
import type { ProcessList } from "../api/types";

type ProcessesError =
	| { kind: "unavailable" }
	| { kind: "message"; message: string };

type ProcessesState = {
	list: ProcessList | null;
	busy: boolean;
	error: ProcessesError | null;
};

export type ProcessesScreen = ProcessesState & { refresh: () => void };

// normalizeProcesses страхует разметку от неполного ответа: контракт обещает
// не-null срезы, но пустой массив вместо них не должен ронять экран.
function normalizeProcesses(list: ProcessList): ProcessList {
	return {
		generatedAt: typeof list.generatedAt === "string" ? list.generatedAt : "",
		topCPU: Array.isArray(list.topCPU) ? list.topCPU : [],
		topRAM: Array.isArray(list.topRAM) ? list.topRAM : [],
	};
}

// useProcesses держит список процессов, который считается только по действию
// пользователя: на монтирование запроса нет и автообновления тоже. ref
// защищает от второго запроса, пока первый ещё выполняется.
export function useProcesses(): ProcessesScreen {
	const [state, setState] = useState<ProcessesState>({
		list: null,
		busy: false,
		error: null,
	});
	const busyRef = useRef(false);

	const refresh = useCallback(async () => {
		if (busyRef.current) {
			return;
		}
		busyRef.current = true;
		setState((previous) => ({ ...previous, busy: true, error: null }));
		try {
			const list = await processesApi.list();
			setState({
				list: normalizeProcesses(list),
				busy: false,
				error: null,
			});
		} catch (cause) {
			const unavailable =
				cause instanceof ApiError && cause.code === "proc_unavailable";
			setState((previous) => ({
				...previous,
				busy: false,
				error: unavailable
					? { kind: "unavailable" }
					: { kind: "message", message: humanizeError(cause) },
			}));
		} finally {
			busyRef.current = false;
		}
	}, []);

	return {
		...state,
		refresh: () => {
			void refresh();
		},
	};
}
