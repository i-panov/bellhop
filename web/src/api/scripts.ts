import { api } from "./client";
import type { ActiveRun, Run, Script, ScriptFileList } from "./types";

/**
 * ScriptInput — записываемая часть Script. Сервер сам выдаёт id и createdAt,
 * поэтому форма отправляет только эти поля.
 */
export type ScriptInput = Pick<
	Script,
	| "name"
	| "description"
	| "kind"
	| "path"
	| "inline"
	| "args"
	| "workdir"
	| "envFile"
	| "timeoutSec"
	| "requireConfirm"
	| "dangerous"
	| "notify"
	| "group"
	| "enabled"
>;

// scriptsApi собирает контракт реестра скриптов и запусков в одном месте:
// экраны не знают ни URL, ни формы ответа.
export const scriptsApi = {
	list: () => api.get<Script[]>("/api/scripts"),
	files: () => api.get<ScriptFileList>("/api/scripts/files"),
	create: (script: ScriptInput) => api.post<Script>("/api/scripts", script),
	update: (id: number, script: Partial<ScriptInput>) =>
		api.patch<Script>(`/api/scripts/${id}`, script),
	remove: (id: number) => api.del<void>(`/api/scripts/${id}`),
	run: (id: number) => api.post<{ runId: number }>(`/api/scripts/${id}/run`),
	cancel: (runId: number) => api.post<void>(`/api/runs/${runId}/cancel`),
	runs: {
		forScript: (scriptId: number) =>
			api.get<Run[]>(`/api/runs?script_id=${scriptId}&limit=20`),
		recent: () => api.get<Run[]>("/api/runs?limit=5"),
	},
	runById: (runId: number) => api.get<Run>(`/api/runs/${runId}`),
	// Снимок активных запусков: в простое бэкенд отдаёт пустой массив.
	activeRuns: () => api.get<ActiveRun[]>("/api/runs/active"),
	// Хвост журнала: бэкенд отдаёт text/plain, а не JSON-конверт. tail
	// ограничивает ответ последними строками (2000), а не всем файлом до 10 МиБ.
	log: (runId: number, tail = 2000) =>
		api.get<string>(`/api/runs/${runId}/log?tail=${tail}`, {
			headers: { Accept: "text/plain" },
		}),
};
