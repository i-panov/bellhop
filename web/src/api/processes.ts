import { api } from "./client";
import type { ProcessList } from "./types";

// processesApi — контракт списка процессов. Он считается на сервере по
// запросу, поэтому вызывается только по действию пользователя.
export const processesApi = {
	list: () => api.get<ProcessList>("/api/processes"),
	terminate: (pid: number, startTicks: number) =>
		api.post<void>(`/api/processes/${pid}/terminate`, { startTicks }),
	kill: (pid: number, startTicks: number) =>
		api.post<void>(`/api/processes/${pid}/kill`, { startTicks }),
};
