import type { KeyboardEvent } from "react";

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

// RangeSwitch — взаимоисключающий переключатель диапазона истории, поэтому
// радиогруппа, а не табы: таб-панелей здесь нет, меняется один и тот же
// график. Стрелки гоняют выбор по кругу, Tab уходит из группы целиком.
export function RangeSwitch({ range, onChange }: RangeSwitchProps) {
	function handleKeyDown(event: KeyboardEvent<HTMLDivElement>) {
		const forward = event.key === "ArrowRight" || event.key === "ArrowDown";
		const backward = event.key === "ArrowLeft" || event.key === "ArrowUp";
		if (!forward && !backward) {
			return;
		}
		event.preventDefault();
		const current = rangeOptions.findIndex((option) => option.value === range);
		const delta = forward ? 1 : -1;
		const next =
			rangeOptions[
				(current + delta + rangeOptions.length) % rangeOptions.length
			];
		onChange(next.value);
		document.getElementById(`metrics-range-${next.value}`)?.focus();
	}

	return (
		<div
			role="radiogroup"
			aria-label="Диапазон графика"
			onKeyDown={handleKeyDown}
			className="flex gap-1 rounded-lg bg-slate-950/60 p-1 text-xs"
		>
			{rangeOptions.map((option) => {
				const selected = option.value === range;
				return (
					// biome-ignore lint/a11y/useSemanticElements: сегментированный переключатель — кнопки с ролью radio в радиогруппе со стрелками; нативный input сломал бы стилизацию.
					<button
						key={option.value}
						id={`metrics-range-${option.value}`}
						type="button"
						role="radio"
						aria-checked={selected}
						tabIndex={selected ? 0 : -1}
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
