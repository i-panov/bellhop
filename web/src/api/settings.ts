import { api } from "./client";
import type { Device, Health } from "./types";

// settingsApi собирает контракт экрана настроек: устройства, выход и версия
// панели. Форма ответов (включая bare-массив устройств) живёт здесь, чтобы
// экран не знал деталей HTTP-слоя.
export const settingsApi = {
	logout: () => api.del<void>("/api/session"),
	devices: () => api.get<Device[]>("/api/devices"),
	revokeDevice: (id: number) => api.del<void>(`/api/devices/${id}`),
	health: () => api.get<Health>("/api/health"),
};
