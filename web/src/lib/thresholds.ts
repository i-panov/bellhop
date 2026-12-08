import type { TileTone } from "../components/Tile";

// percentOf и toneAbove — общие пороги дашборда и датчиков: сначала
// предупреждение (warn), потом опасность (danger).
export function percentOf(used: number, total: number): number {
	if (!Number.isFinite(used) || !Number.isFinite(total) || total <= 0) {
		return 0;
	}
	return Math.min(100, Math.max(0, (used / total) * 100));
}

export function toneAbove(
	value: number,
	warn: number,
	danger: number,
): TileTone | undefined {
	if (value > danger) {
		return "danger";
	}
	if (value > warn) {
		return "warn";
	}
	return;
}
