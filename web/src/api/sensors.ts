import { api } from "./client";
import type { SensorPoint, SensorsSnapshot } from "./types";

export type SensorRange = "1h" | "8h" | "24h" | "7d" | "30d";

// sensorsApi — контракт датчиков. Имена серий содержат пробелы и слэши
// («temp.coretemp.Package id 0», «disk./.used_bytes»), поэтому их передают
// только через encodeURIComponent: иначе query развалится на части.
export function getSensors(): Promise<SensorsSnapshot> {
	return api.get<SensorsSnapshot>("/api/sensors");
}

export async function getSeriesList(): Promise<string[]> {
	const body = await api.get<{ series?: unknown }>("/api/sensors/series");
	const raw = body?.series;
	if (!Array.isArray(raw)) {
		return [];
	}
	return raw.filter((name): name is string => typeof name === "string");
}

export function getHistory(
	series: string,
	range: SensorRange,
): Promise<SensorPoint[]> {
	return api.get<SensorPoint[]>(
		`/api/sensors/history?series=${encodeURIComponent(series)}&range=${range}`,
	);
}
