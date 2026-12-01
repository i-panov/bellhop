import { api } from "./client";
import type { Container } from "./types";

// dockerApi собирает контракт Docker в одном месте: экраны не знают ни URL,
// ни формы ответа. Список уже отсортирован бэкендом по проекту и имени.
export const dockerApi = {
	list: () => api.get<Container[]>("/api/docker/containers"),
	action: (id: string, action: "start" | "stop" | "restart") =>
		api.post<void>(`/api/docker/containers/${id}/${action}`),
	logs: (id: string, tail = 200) =>
		api.get<string>(`/api/docker/containers/${id}/logs?tail=${tail}`),
};
