import { Link } from "@tanstack/react-router";

import type { Device, Health, Session, SubsystemStatus } from "../../api/types";
import type { MetricsIntervalScreen } from "../../hooks/useMetricsInterval";
import { useOnline } from "../../hooks/useOnline";
import type { NotificationPermissionState } from "../../hooks/usePush";
import { formatStartedAt } from "../../lib/format";
import { ConfirmDialog } from "../ConfirmDialog";
import { MonitoringSection } from "./MonitoringSection";

const cardClass =
	"space-y-3 rounded-xl border border-slate-800 bg-slate-900/60 p-4";
const primaryButtonClass =
	"rounded-lg bg-emerald-600 px-3 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40";
const secondaryButtonClass =
	"rounded-lg border border-slate-700 px-3 py-2 text-sm text-slate-200 hover:border-slate-500 disabled:opacity-40";

const httpsHint = "доступно только по HTTPS на домене";
const iosHint = "на iOS добавляйте PWA на домашний экран (iOS 16.4+)";

const permissionLabels = new Map<NotificationPermissionState, string>([
	["granted", "разрешены"],
	["denied", "запрещены в настройках браузера"],
	["default", "не запрошены"],
	["unsupported", "не поддерживаются"],
]);

export type SecurityNotice =
	| { kind: "registered" }
	| { kind: "unavailable" }
	| { kind: "no_passkey" }
	| { kind: "error"; message: string };

export function LoadingState() {
	return (
		<div className="space-y-4">
			<h1 className="text-lg font-semibold">Настройки</h1>
			<div
				data-testid="settings-skeleton"
				aria-busy="true"
				className="space-y-2"
			>
				<div className="h-28 animate-pulse rounded-xl bg-slate-900/60" />
				<div className="h-28 animate-pulse rounded-xl bg-slate-900/60" />
				<div className="h-28 animate-pulse rounded-xl bg-slate-900/60" />
			</div>
		</div>
	);
}

export function SettingsErrorView({
	message,
	onRetry,
}: {
	message: string;
	onRetry: () => void;
}) {
	return (
		<div className="mx-auto mt-16 max-w-sm space-y-4 text-center">
			<h1 className="text-lg font-semibold">Настройки</h1>
			<p role="alert" className="text-sm text-rose-400">
				{message}
			</p>
			<button type="button" onClick={onRetry} className={primaryButtonClass}>
				Повторить
			</button>
		</div>
	);
}

function SectionTitle({ id, children }: { id: string; children: string }) {
	return (
		<h2 id={id} className="text-sm font-semibold text-slate-200">
			{children}
		</h2>
	);
}

function DeviceSection({
	session,
	busy,
	error,
	onLogout,
}: {
	session: Session;
	busy: boolean;
	error: string | null;
	onLogout: () => void;
}) {
	const online = useOnline();
	return (
		<section aria-labelledby="settings-device" className={cardClass}>
			<SectionTitle id="settings-device">Устройство</SectionTitle>
			<p className="text-sm text-slate-300">
				Текущее устройство:{" "}
				<span className="font-medium text-slate-100">{session.deviceName}</span>
			</p>
			<p className="text-xs text-slate-500">
				Выход удалит сессию на сервере; чтобы вернуться, понадобится новый
				QR-код.
			</p>
			{error === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{error}
				</p>
			)}
			<button
				type="button"
				onClick={onLogout}
				disabled={busy || !online}
				title={online ? undefined : "Нет сети"}
				aria-disabled={online ? undefined : true}
				className={`${secondaryButtonClass} text-rose-300 hover:border-rose-500`}
			>
				{busy ? "Выхожу…" : "Выйти"}
			</button>
		</section>
	);
}

function SecurityNoticeText({ notice }: { notice: SecurityNotice | null }) {
	if (notice === null) {
		return null;
	}
	if (notice.kind === "registered") {
		return (
			<output className="block text-sm text-emerald-400">
				passkey добавлен на это устройство
			</output>
		);
	}
	if (notice.kind === "unavailable") {
		return (
			<output className="block text-sm text-amber-300">
				Добавление passkey сейчас недоступно — {httpsHint}.
			</output>
		);
	}
	if (notice.kind === "no_passkey") {
		return (
			<output className="block text-sm text-amber-300">
				Подтверждение невозможно: {httpsHint}; сначала добавьте passkey.
			</output>
		);
	}
	return (
		<p role="alert" className="text-sm text-rose-400">
			{notice.message}
		</p>
	);
}

function SecuritySection({
	notice,
	busy,
	onAdd,
}: {
	notice: SecurityNotice | null;
	busy: boolean;
	onAdd: () => void;
}) {
	const unavailable = notice?.kind === "unavailable";
	const online = useOnline();
	return (
		<section aria-labelledby="settings-security" className={cardClass}>
			<SectionTitle id="settings-security">Безопасность</SectionTitle>
			<p className="text-xs text-slate-500">
				Passkey заменяет пароль и подтверждает опасные действия (например, отзыв
				чужого устройства).
			</p>
			<button
				type="button"
				onClick={onAdd}
				disabled={busy || unavailable || !online}
				title={online ? undefined : "Нет сети"}
				aria-disabled={online ? undefined : true}
				className={primaryButtonClass}
			>
				{busy ? "Добавляю passkey…" : "Добавить passkey"}
			</button>
			<SecurityNoticeText notice={notice} />
		</section>
	);
}

function DeviceRow({
	device,
	self,
	revoking,
	onRevoke,
}: {
	device: Device;
	self: boolean;
	revoking: boolean;
	onRevoke: (device: Device) => void;
}) {
	const online = useOnline();
	return (
		<tr className="border-t border-slate-800">
			<td className="py-2 pr-2">
				<span className="text-slate-100">{device.name}</span>
				{self ? (
					<span className="ml-2 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] text-emerald-300">
						это устройство
					</span>
				) : null}
			</td>
			<td className="py-2 pr-2 text-xs text-slate-500">
				{formatStartedAt(device.lastSeen)}
			</td>
			<td className="py-2 text-right">
				<button
					type="button"
					onClick={() => onRevoke(device)}
					disabled={revoking || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className={`${secondaryButtonClass} text-rose-300 hover:border-rose-500`}
				>
					{revoking ? "Отзываю…" : "Отозвать"}
				</button>
			</td>
		</tr>
	);
}

function DevicesSection({
	devices,
	revokingId,
	error,
	onRevoke,
}: {
	devices: Device[];
	revokingId: number | null;
	error: string | null;
	onRevoke: (device: Device) => void;
}) {
	return (
		<section aria-labelledby="settings-devices" className={cardClass}>
			<SectionTitle id="settings-devices">Устройства</SectionTitle>
			<p className="text-xs text-slate-500">
				Активные устройства. Отзыв чужого устройства требует подтверждения
				passkey.
			</p>
			{error === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{error}
				</p>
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
							<th scope="col" className="pr-2 pb-1 font-medium">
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
								self={device.self}
								revoking={revokingId === device.id}
								onRevoke={onRevoke}
							/>
						))}
					</tbody>
				</table>
			)}
		</section>
	);
}

function PushSection({
	supported,
	permission,
	subscribed,
	busy,
	error,
	onEnable,
	onDisable,
}: {
	supported: boolean;
	permission: NotificationPermissionState;
	subscribed: boolean;
	busy: boolean;
	error: string | null;
	onEnable: () => void;
	onDisable: () => void;
}) {
	const online = useOnline();
	return (
		<section aria-labelledby="settings-push" className={cardClass}>
			<SectionTitle id="settings-push">Уведомления</SectionTitle>
			<p className="text-sm text-slate-300">
				Разрешение: {permissionLabels.get(permission) ?? "неизвестно"}
				{subscribed ? " · подписка включена" : ""}
			</p>
			{supported ? (
				<button
					type="button"
					onClick={subscribed ? onDisable : onEnable}
					disabled={busy || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className={subscribed ? secondaryButtonClass : primaryButtonClass}
				>
					{busy
						? "Применяю…"
						: subscribed
							? "Выключить"
							: "Включить уведомления"}
				</button>
			) : (
				<p className="text-xs text-amber-300">{iosHint}.</p>
			)}
			{permission === "denied" ? (
				<p className="text-xs text-amber-300">
					Разрешите уведомления в настройках браузера для этого сайта.
				</p>
			) : null}
			{error === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{error}
				</p>
			)}
			{/* TODO(interval): выбор интервала/расписания уведомлений появится,
			    когда бэкенд начнёт отдавать эту настройку. */}
		</section>
	);
}

const subsystemLabels = new Map<SubsystemStatus, string>([
	["ok", "работает"],
	["unavailable", "недоступен"],
	["disabled", "выключен"],
]);

const subsystemTones = new Map<SubsystemStatus, string>([
	["ok", "text-emerald-400"],
	["unavailable", "text-amber-300"],
	["disabled", "text-slate-400"],
]);

function SubsystemRow({
	label,
	status,
}: {
	label: string;
	status: SubsystemStatus | undefined;
}) {
	const text =
		status === undefined ? "—" : (subsystemLabels.get(status) ?? "—");
	const tone =
		status === undefined
			? "text-slate-400"
			: (subsystemTones.get(status) ?? "text-slate-400");
	return (
		<div className="flex items-center justify-between gap-2">
			<dt className="text-slate-400">{label}</dt>
			<dd className={tone}>{text}</dd>
		</div>
	);
}

function AboutSection({ health }: { health: Health | null }) {
	return (
		<section aria-labelledby="settings-about" className={cardClass}>
			<SectionTitle id="settings-about">О панели</SectionTitle>
			<p className="text-sm text-slate-300">
				Версия:{" "}
				<span className="font-mono text-slate-100">
					{health === null || health.version === "" ? "—" : health.version}
				</span>
			</p>
			<dl className="space-y-1 text-sm">
				<SubsystemRow label="Docker" status={health?.subsystems?.docker} />
				<SubsystemRow label="Push" status={health?.subsystems?.push} />
				<SubsystemRow label="Passkey" status={health?.subsystems?.passkey} />
			</dl>
			<p className="text-xs text-slate-500">
				Чтобы добавить ещё одно устройство, откройте ссылку пейринга на нём —
				она действует 10 минут.
			</p>
			<Link
				to="/pair"
				className="text-sm text-emerald-400 underline-offset-2 hover:text-emerald-300 hover:underline"
			>
				Подключить новое устройство
			</Link>
		</section>
	);
}

export type SettingsViewProps = {
	data: { session: Session; devices: Device[]; health: Health | null };
	device: { busy: boolean; error: string | null; onLogout: () => void };
	security: {
		notice: SecurityNotice | null;
		busy: boolean;
		onAdd: () => void;
	};
	devices: {
		revokingId: number | null;
		error: string | null;
		onRevoke: (device: Device) => void;
	};
	push: {
		supported: boolean;
		permission: NotificationPermissionState;
		subscribed: boolean;
		busy: boolean;
		error: string | null;
		onEnable: () => void;
		onDisable: () => void;
	};
	monitoring: MetricsIntervalScreen;
	logoutDialog: {
		open: boolean;
		busy: boolean;
		onCancel: () => void;
		onConfirm: () => void;
	};
};

export function SettingsView({
	data,
	device,
	security,
	devices,
	push,
	monitoring,
	logoutDialog,
}: SettingsViewProps) {
	return (
		<>
			<div className="space-y-4">
				<h1 className="text-lg font-semibold">Настройки</h1>
				<DeviceSection
					session={data.session}
					busy={device.busy}
					error={device.error}
					onLogout={device.onLogout}
				/>
				<SecuritySection
					notice={security.notice}
					busy={security.busy}
					onAdd={security.onAdd}
				/>
				<DevicesSection
					devices={data.devices}
					revokingId={devices.revokingId}
					error={devices.error}
					onRevoke={devices.onRevoke}
				/>
				<PushSection
					supported={push.supported}
					permission={push.permission}
					subscribed={push.subscribed}
					busy={push.busy}
					error={push.error}
					onEnable={push.onEnable}
					onDisable={push.onDisable}
				/>
				<MonitoringSection state={monitoring} />
				<AboutSection health={data.health} />
			</div>

			<ConfirmDialog
				open={logoutDialog.open}
				title="Выйти с этого устройства?"
				description="Сессия будет удалена на сервере. Для возврата понадобится новый QR-код."
				confirmLabel="Выйти"
				tone="danger"
				busy={logoutDialog.busy}
				onCancel={logoutDialog.onCancel}
				onConfirm={logoutDialog.onConfirm}
			/>
		</>
	);
}
