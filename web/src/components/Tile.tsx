import type { ReactNode } from "react";

export type TileTone = "ok" | "warn" | "danger";

const toneClasses = new Map<TileTone, string>([
	["ok", "text-emerald-300"],
	["warn", "text-amber-300"],
	["danger", "text-rose-400"],
]);

const neutralValueClass = "text-slate-100";

export type TileProps = {
	label: string;
	value: string;
	hint?: string;
	tone?: TileTone;
	children?: ReactNode;
};

// Tile — базовая плитка обзора: подпись, крупное значение, подсказка и
// необязательный тон (ok/warn/danger) для значений, требующих внимания.
export function Tile({ label, value, hint, tone, children }: TileProps) {
	const valueClass =
		tone === undefined
			? neutralValueClass
			: (toneClasses.get(tone) ?? neutralValueClass);
	return (
		<section
			data-tone={tone ?? "neutral"}
			className="rounded-xl border border-slate-800 bg-slate-900/60 p-4"
		>
			<h2 className="text-xs uppercase tracking-wide text-slate-400">
				{label}
			</h2>
			<p className={`mt-1 text-2xl font-semibold tabular-nums ${valueClass}`}>
				{value}
			</p>
			{hint === undefined ? null : (
				<p className="mt-0.5 text-xs text-slate-500">{hint}</p>
			)}
			{children}
		</section>
	);
}
