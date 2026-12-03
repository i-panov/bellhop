import { useCallback, useEffect, useRef, useState } from "react";

import { ApiError, humanizeError } from "../api/client";
import { settingsApi } from "../api/settings";
import type { Device } from "../api/types";
import type { SecurityNotice } from "../components/settings/SettingsSections";
import { useLive } from "./useLiveEvents";
import { usePasskey } from "./usePasskey";

export type DeviceRenameActions = {
	editingId: number | null;
	busy: boolean;
	error: string | null;
	start: (device: Device) => void;
	cancel: () => void;
	submit: (device: Device, name: string) => void;
};

export type RevokeOthersActions = {
	open: boolean;
	busy: boolean;
	notice: string | null;
	request: () => void;
	cancel: () => void;
	confirm: () => void;
};

export type DeviceManagement = {
	rename: DeviceRenameActions;
	revokeOthers: RevokeOthersActions;
	revokingId: number | null;
	revoke: (device: Device) => void;
};

type Options = {
	refreshDevices: () => Promise<void>;
	setDevicesError: (message: string | null) => void;
	setSecurityNotice: (notice: SecurityNotice | null) => void;
};

// noticeForError переводит провал passkey-церемонии в подсказку о безопасности,
// остальные ошибки экран покажет обычным сообщением.
function noticeForError(cause: unknown): SecurityNotice | null {
	if (cause instanceof ApiError && cause.code === "no_passkey") {
		return { kind: "no_passkey" };
	}
	if (cause instanceof ApiError && cause.code === "passkey_unavailable") {
		return { kind: "unavailable" };
	}
	return null;
}

const noOtherDevices = "Других устройств нет";

// useDeviceManagement держит инлайн-переименование и массовый отзыв устройств.
// Список перечитывается по devices_changed: событие приходит и на наши
// собственные действия, поэтому строки всегда совпадают с сервером.
export function useDeviceManagement({
	refreshDevices,
	setDevicesError,
	setSecurityNotice,
}: Options): DeviceManagement {
	const { withStepUp } = usePasskey();
	const { versions } = useLive();

	const [editingId, setEditingId] = useState<number | null>(null);
	const [renameBusy, setRenameBusy] = useState(false);
	const [renameError, setRenameError] = useState<string | null>(null);
	const [othersOpen, setOthersOpen] = useState(false);
	const [othersBusy, setOthersBusy] = useState(false);
	const [notice, setNotice] = useState<string | null>(null);
	const [revokingId, setRevokingId] = useState<number | null>(null);

	const renameRef = useRef(false);
	const othersRef = useRef(false);
	const revokeRef = useRef(false);

	const refreshWithError = useCallback(async () => {
		try {
			await refreshDevices();
		} catch (cause) {
			setDevicesError(humanizeError(cause));
		}
	}, [refreshDevices, setDevicesError]);

	useEffect(() => {
		if (versions.devices === 0) {
			return;
		}
		const task = async () => {
			await refreshWithError();
		};
		void task();
	}, [versions.devices, refreshWithError]);

	async function rename(device: Device, name: string) {
		if (renameRef.current) {
			return;
		}
		renameRef.current = true;
		setRenameBusy(true);
		setRenameError(null);
		setDevicesError(null);
		try {
			await settingsApi.renameDevice(device.id, name);
			setEditingId(null);
			await refreshWithError();
		} catch (cause) {
			if (cause instanceof ApiError && cause.status === 404) {
				// Устройство уже отозвано: форма бесполезна, показываем свежий список.
				setEditingId(null);
				await refreshWithError();
			} else {
				// 422 invalid_device_name приходит с человекочитаемым кодом.
				setRenameError(humanizeError(cause));
			}
		} finally {
			renameRef.current = false;
			setRenameBusy(false);
		}
	}

	async function revoke(device: Device) {
		if (revokeRef.current) {
			return;
		}
		revokeRef.current = true;
		setRevokingId(device.id);
		setDevicesError(null);
		try {
			// Своё устройство отзывается без подтверждения: потерянный доступ
			// иначе не закрыть. Чужое — опасное действие, нужен свежий ассерт.
			if (device.self) {
				await settingsApi.revokeDevice(device.id);
			} else {
				await withStepUp(() => settingsApi.revokeDevice(device.id));
			}
			await refreshWithError();
		} catch (cause) {
			const security = noticeForError(cause);
			if (security === null) {
				setDevicesError(humanizeError(cause));
			} else {
				setSecurityNotice(security);
			}
		} finally {
			revokeRef.current = false;
			setRevokingId(null);
		}
	}

	async function revokeOthers() {
		if (othersRef.current) {
			return;
		}
		othersRef.current = true;
		setOthersBusy(true);
		setNotice(null);
		setDevicesError(null);
		try {
			const result = await withStepUp(() => settingsApi.revokeOthers());
			const count = typeof result?.revoked === "number" ? result.revoked : 0;
			setNotice(count === 0 ? noOtherDevices : `Отозвано: ${count}`);
			setOthersOpen(false);
			await refreshWithError();
		} catch (cause) {
			setOthersOpen(false);
			const security = noticeForError(cause);
			if (security === null) {
				setDevicesError(humanizeError(cause));
			} else {
				setSecurityNotice(security);
			}
		} finally {
			othersRef.current = false;
			setOthersBusy(false);
		}
	}

	return {
		rename: {
			editingId,
			busy: renameBusy,
			error: renameError,
			start: (device) => {
				setEditingId(device.id);
				setRenameError(null);
			},
			cancel: () => {
				if (!renameBusy) {
					setEditingId(null);
					setRenameError(null);
				}
			},
			submit: (device, name) => {
				void rename(device, name);
			},
		},
		revokingId,
		revoke: (device) => {
			void revoke(device);
		},
		revokeOthers: {
			open: othersOpen,
			busy: othersBusy,
			notice,
			request: () => {
				setNotice(null);
				setDevicesError(null);
				setOthersOpen(true);
			},
			cancel: () => {
				if (!othersBusy) {
					setOthersOpen(false);
				}
			},
			confirm: () => {
				void revokeOthers();
			},
		},
	};
}
