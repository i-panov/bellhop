import { api } from "./client";
import type { Device, Health, PanelSettings } from "./types";

// settingsApi собирает контракт экрана настроек: устройства, выход, версия
// панели и период опроса метрик. Форма ответов (включая bare-массив
// устройств) живёт здесь, чтобы экран не знал деталей HTTP-слоя.
export const settingsApi = {
	logout: () => api.del<void>("/api/session"),
	devices: () => api.get<Device[]>("/api/devices"),
	revokeDevice: (id: number) => api.del<void>(`/api/devices/${id}`),
	renameDevice: (id: number, name: string) =>
		api.patch<void>(`/api/devices/${id}`, { name }),
	revokeOthers: () =>
		api.post<{ revoked: number }>("/api/devices/revoke-others"),
	health: () => api.get<Health>("/api/health"),
	panel: () => api.get<PanelSettings>("/api/settings"),
	setMetricsInterval: (intervalSec: number) =>
		api.put<void>("/api/settings/metrics", { intervalSec }),
};
