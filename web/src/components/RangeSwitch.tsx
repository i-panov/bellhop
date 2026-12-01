import type { MetricsRange } from "../hooks/useMetrics";

type RangeOption = { value: MetricsRange; label: string };

const rangeOptions: readonly RangeOption[] = [
	{ value: "1h", label: "1ч" },
	{ value: "8h", label: "8ч" },
	{ value: "24h", label: "24ч" },
	{ value: "7d", label: "7д" },
	{ value: "30d", label: "30д" },
];

export function rangeLabel(range: MetricsRange): string {
	return rangeOptions.find((option) => option.value === range)?.label ?? range;
}

export type RangeSwitchProps = {
	range: MetricsRange;
	onChange: (range: MetricsRange) => void;
};

// RangeSwitch — сегментированный переключатель диапазона истории. Табы не
// управляют панелями, а меняют один и тот же график, поэтому роль tablist
// с aria-selected достаточно.
export function RangeSwitch({ range, onChange }: RangeSwitchProps) {
	return (
		<div
			role="tablist"
			aria-label="Диапазон графика"
			className="flex gap-1 rounded-lg bg-slate-950/60 p-1 text-xs"
		>
			{rangeOptions.map((option) => {
				const selected = option.value === range;
				return (
					<button
						key={option.value}
						type="button"
						role="tab"
						aria-selected={selected}
						onClick={() => onChange(option.value)}
						className={`rounded px-2 py-1 transition-colors ${
							selected
								? "bg-emerald-600 text-white"
								: "text-slate-400 hover:text-slate-200"
						}`}
					>
						{option.label}
					</button>
				);
			})}
		</div>
	);
}
