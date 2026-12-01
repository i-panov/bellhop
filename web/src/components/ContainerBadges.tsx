const stateTones = new Map<string, string>([
	["running", "bg-emerald-500/15 text-emerald-300"],
	["exited", "bg-slate-700/60 text-slate-300"],
	["paused", "bg-amber-500/15 text-amber-300"],
	["restarting", "bg-sky-500/15 text-sky-300"],
	["created", "bg-slate-700/60 text-slate-300"],
	["dead", "bg-rose-500/15 text-rose-300"],
]);

const healthTones = new Map<string, string>([
	["healthy", "border-emerald-700 text-emerald-300"],
	["unhealthy", "border-rose-700 text-rose-300"],
	["starting", "border-amber-700 text-amber-300"],
]);

type ContainerBadgesProps = {
	state: string;
	health: string;
};

// ContainerBadges — единый вид статусов контейнера: состояние Docker и
// healthcheck, если он у контейнера есть. Неизвестное состояние показываем
// как есть: подменять его «неизвестно» значило бы прятать диагностику.
export function ContainerBadges({ state, health }: ContainerBadgesProps) {
	return (
		<span className="flex flex-wrap items-center gap-1">
			<span
				data-testid="container-state"
				className={`rounded-full px-2 py-0.5 text-[11px] ${
					stateTones.get(state) ?? "bg-slate-700/60 text-slate-300"
				}`}
			>
				{state}
			</span>
			{health === "" ? null : (
				<span
					data-testid="container-health"
					className={`rounded-full border px-2 py-0.5 text-[11px] ${
						healthTones.get(health) ?? "border-slate-700 text-slate-300"
					}`}
				>
					{health}
				</span>
			)}
		</span>
	);
}
