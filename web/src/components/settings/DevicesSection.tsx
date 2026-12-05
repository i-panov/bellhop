import { Pencil } from "lucide-react";
import { useState } from "react";

import type { Device } from "../../api/types";
import type {
	DeviceManagement,
	DeviceRenameActions,
	RevokeOthersActions,
} from "../../hooks/useDeviceManagement";
import { useOnline } from "../../hooks/useOnline";
import { formatStartedAt } from "../../lib/format";
import { ConfirmDialog } from "../ConfirmDialog";

const cardClass =
	"space-y-3 rounded-xl border border-slate-800 bg-slate-900/60 p-4";
const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-3 py-2 text-sm text-slate-200 hover:border-slate-500 disabled:opacity-40";
const smallButtonClass =
	"rounded-lg border border-slate-700 px-2 py-1 text-xs text-slate-200 hover:border-slate-500 disabled:opacity-40";

function SectionTitle({ id, children }: { id: string; children: string }) {
	return (
		<h2 id={id} className="text-sm font-semibold text-slate-200">
			{children}
		</h2>
	);
}

function RenameForm({
	device,
	rename,
}: {
	device: Device;
	rename: DeviceRenameActions;
}) {
	const online = useOnline();
	const [draft, setDraft] = useState(device.name);

	return (
		<div className="space-y-1">
			<input
				aria-label={`Новое имя устройства «${device.name}»`}
				value={draft}
				onChange={(event) => setDraft(event.target.value)}
				disabled={rename.busy}
				autoComplete="off"
				className="w-full rounded-lg border border-slate-700 bg-slate-950 px-2 py-1 text-sm text-slate-100 outline-none focus:border-emerald-500 disabled:opacity-40"
			/>
			{rename.error === null ? null : (
				<p role="alert" className="text-xs text-rose-400">
					{rename.error}
				</p>
			)}
			<div className="flex gap-2">
				<button
					type="button"
					onClick={() => rename.submit(device, draft)}
					disabled={rename.busy || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className={smallButtonClass}
				>
					{rename.busy ? "Сохраняю…" : "Сохранить"}
				</button>
				<button
					type="button"
					onClick={rename.cancel}
					disabled={rename.busy}
					className={smallButtonClass}
				>
					Отмена
				</button>
			</div>
		</div>
	);
}

function DeviceRow({
	device,
	revoking,
	onRevoke,
	rename,
}: {
	device: Device;
	revoking: boolean;
	onRevoke: (device: Device) => void;
	rename: DeviceRenameActions;
}) {
	const online = useOnline();
	const editing = rename.editingId === device.id;
	const [confirming, setConfirming] = useState(false);

	return (
		<tr className="border-t border-slate-800">
			<td className="py-2 pr-2">
				{editing ? (
					<RenameForm device={device} rename={rename} />
				) : (
					<span className="flex flex-wrap items-center gap-2">
						<span className="min-w-0 break-all text-slate-100">
							{device.name}
						</span>
						{device.self ? (
							<span className="rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] text-emerald-300">
								это устройство
							</span>
						) : null}
						<button
							type="button"
							onClick={() => {
								rename.start(device);
							}}
							disabled={!online || rename.busy}
							aria-label="Переименовать"
							title={online ? "Переименовать" : "Нет сети"}
							aria-disabled={online ? undefined : true}
							className="rounded p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200 disabled:opacity-40"
						>
							<Pencil size={14} aria-hidden />
						</button>
					</span>
				)}
			</td>
			<td className="hidden py-2 pr-2 text-xs whitespace-nowrap text-slate-500 sm:table-cell">
				{formatStartedAt(device.lastSeen)}
			</td>
			<td className="py-2 text-right">
				<button
					type="button"
					onClick={() => {
						// Своё устройство теряет доступ сразу: спрашиваем подтверждение.
						if (device.self) {
							setConfirming(true);
							return;
						}
						onRevoke(device);
					}}
					disabled={revoking || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className={`${secondaryButtonClass} text-rose-300 hover:border-rose-500`}
				>
					{revoking ? "Отзываю…" : "Отозвать"}
				</button>
				{device.self ? (
					<ConfirmDialog
						open={confirming}
						title="Отозвать это устройство?"
						description="Сессия завершится сразу, и для возврата понадобится новый QR-код или passkey."
						confirmLabel="Отозвать"
						tone="danger"
						busy={revoking}
						onCancel={() => setConfirming(false)}
						onConfirm={() => {
							setConfirming(false);
							onRevoke(device);
						}}
					/>
				) : null}
			</td>
		</tr>
	);
}

function RevokeOthersButton({ actions }: { actions: RevokeOthersActions }) {
	const online = useOnline();
	return (
		<button
			type="button"
			onClick={actions.request}
			disabled={actions.busy || !online}
			title={online ? undefined : "Нет сети"}
			aria-disabled={online ? undefined : true}
			className={`${smallButtonClass} text-rose-300 hover:border-rose-500`}
		>
			{actions.busy ? "Отзываю…" : "Отозвать остальные"}
		</button>
	);
}

export function DevicesSection({
	devices,
	revokingId,
	error,
	onRevoke,
	management,
}: {
	devices: Device[];
	revokingId: number | null;
	error: string | null;
	onRevoke: (device: Device) => void;
	management: DeviceManagement;
}) {
	return (
		<section aria-labelledby="settings-devices" className={cardClass}>
			<div className="flex flex-wrap items-center justify-between gap-2">
				<SectionTitle id="settings-devices">Устройства</SectionTitle>
				<RevokeOthersButton actions={management.revokeOthers} />
			</div>
			<p className="text-xs text-slate-500">
				Активные устройства. Отзыв чужого устройства требует подтверждения
				passkey.
			</p>
			{error === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{error}
				</p>
			)}
			{management.revokeOthers.notice === null ? null : (
				<output className="block text-sm text-emerald-400">
					{management.revokeOthers.notice}
				</output>
			)}
			{devices.length === 0 ? (
				<p className="text-sm text-slate-500">Подключённых устройств нет.</p>
			) : (
				<table className="w-full text-left text-sm">
					<thead>
						<tr className="text-[11px] uppercase tracking-wide text-slate-500">
							<th scope="col" className="pr-2 pb-1 font-medium">
								Устройство
							</th>
							<th
								scope="col"
								className="hidden pr-2 pb-1 font-medium whitespace-nowrap sm:table-cell"
							>
								Последняя активность
							</th>
							<th scope="col" className="pb-1 text-right font-medium">
								Действие
							</th>
						</tr>
					</thead>
					<tbody>
						{devices.map((device) => (
							<DeviceRow
								key={device.id}
								device={device}
								revoking={revokingId === device.id}
								onRevoke={onRevoke}
								rename={management.rename}
							/>
						))}
					</tbody>
				</table>
			)}
		</section>
	);
}
