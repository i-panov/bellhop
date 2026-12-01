import type { MetricsIntervalScreen } from "../../hooks/useMetricsInterval";

const cardClass =
	"space-y-3 rounded-xl border border-slate-800 bg-slate-900/60 p-4";
const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-3 py-2 text-sm text-slate-200 hover:border-slate-500 disabled:opacity-40";

function SectionTitle({ id, children }: { id: string; children: string }) {
	return (
		<h2 id={id} className="text-sm font-semibold text-slate-200">
			{children}
		</h2>
	);
}

const intervalOptions = [2, 5, 10, 30, 60] as const;

function IntervalPicker({ state }: { state: MetricsIntervalScreen }) {
	return (
		<fieldset
			aria-busy={state.busy}
			className="flex flex-wrap items-center gap-2"
		>
			<legend className="sr-only">Интервал обновления метрик</legend>
			<div className="flex gap-1 rounded-lg bg-slate-950/60 p-1 text-xs">
				{intervalOptions.map((seconds) => {
					const selected = state.value === seconds;
					return (
						// Нативный radio прячется визуально, но остаётся доступным
						// для клавиатуры и скринридеров: кликабельна вся метка.
						<label
							key={seconds}
							className={`cursor-pointer rounded px-2 py-1 transition-colors focus-within:ring-2 focus-within:ring-emerald-400 ${
								state.busy ? "opacity-60" : ""
							} ${
								selected
									? "bg-emerald-600 text-white"
									: "text-slate-400 hover:text-slate-200"
							}`}
						>
							<input
								type="radio"
								name="metrics-interval"
								value={seconds}
								checked={selected}
								disabled={state.busy}
								onChange={() => state.select(seconds)}
								className="sr-only"
							/>
							{seconds}
						</label>
					);
				})}
			</div>
			<span className="text-xs text-slate-500">секунд</span>
		</fieldset>
	);
}

export function MonitoringSection({ state }: { state: MetricsIntervalScreen }) {
	return (
		<section aria-labelledby="settings-monitoring" className={cardClass}>
			<SectionTitle id="settings-monitoring">Мониторинг</SectionTitle>
			<p className="text-sm text-slate-300">Интервал обновления метрик</p>
			{state.loading ? (
				<p className="text-xs text-slate-500">Загружаю…</p>
			) : null}
			{state.loadError === null ? null : (
				<div className="space-y-2">
					<p role="alert" className="text-sm text-rose-400">
						{state.loadError}
					</p>
					<button
						type="button"
						onClick={state.retry}
						className={secondaryButtonClass}
					>
						Повторить
					</button>
				</div>
			)}
			{!state.loading && state.loadError === null ? (
				<IntervalPicker state={state} />
			) : null}
			{state.saved ? (
				<output className="block text-sm text-emerald-400">Сохранено</output>
			) : null}
			{state.saveError === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{state.saveError}
				</p>
			)}
			<p className="text-xs text-slate-500">
				Влияет на частоту обновления метрик и трафик; история не меняется.
			</p>
		</section>
	);
}
