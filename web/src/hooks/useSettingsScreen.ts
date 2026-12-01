import { useNavigate } from "@tanstack/react-router";
import { useCallback, useEffect, useRef, useState } from "react";

import { ApiError, humanizeError } from "../api/client";
import { getSession, invalidateSession } from "../api/session";
import { settingsApi } from "../api/settings";
import type { Device, Health, Session } from "../api/types";
import type { SecurityNotice } from "../components/settings/SettingsSections";
import { usePasskey } from "./usePasskey";
import { PushError, type PushState, usePush } from "./usePush";

type SettingsLoadState =
	| { kind: "loading" }
	| { kind: "error"; message: string }
	| {
			kind: "ready";
			session: Session;
			devices: Device[];
			health: Health | null;
	  };

export type SettingsScreen = {
	state: SettingsLoadState;
	retry: () => void;
	logoutOpen: boolean;
	logoutBusy: boolean;
	logoutError: string | null;
	requestLogout: () => void;
	cancelLogout: () => void;
	confirmLogout: () => void;
	securityNotice: SecurityNotice | null;
	passkeyBusy: boolean;
	addPasskey: () => void;
	revokingId: number | null;
	devicesError: string | null;
	revoke: (device: Device) => void;
	push: PushState;
	pushBusy: boolean;
	pushError: string | null;
	togglePush: (enable: boolean) => void;
};

// useSettingsScreen держит загрузку и все действия экрана настроек в одном
// месте, чтобы маршрут оставался разметкой. Каждое действие защищено ref:
// повторный клик до перерисовки не должен отправить второй запрос.
export function useSettingsScreen(): SettingsScreen {
	const navigate = useNavigate();
	const [state, setState] = useState<SettingsLoadState>({ kind: "loading" });
	const [logoutOpen, setLogoutOpen] = useState(false);
	const [logoutBusy, setLogoutBusy] = useState(false);
	const [logoutError, setLogoutError] = useState<string | null>(null);
	const [securityNotice, setSecurityNotice] = useState<SecurityNotice | null>(
		null,
	);
	const [passkeyBusy, setPasskeyBusy] = useState(false);
	const [revokingId, setRevokingId] = useState<number | null>(null);
	const [devicesError, setDevicesError] = useState<string | null>(null);
	const [pushBusy, setPushBusy] = useState(false);
	const [pushError, setPushError] = useState<string | null>(null);

	const logoutRef = useRef(false);
	const passkeyRef = useRef(false);
	const revokeRef = useRef(false);
	const pushRef = useRef(false);

	const { registerPasskey, withStepUp } = usePasskey();
	const push = usePush();

	const loadData = useCallback(async (): Promise<SettingsLoadState> => {
		try {
			const [session, devices, health] = await Promise.all([
				getSession(),
				settingsApi.devices(),
				settingsApi.health().catch(() => null),
			]);
			return {
				kind: "ready",
				session,
				devices: Array.isArray(devices) ? devices : [],
				health,
			};
		} catch (cause) {
			return { kind: "error", message: humanizeError(cause) };
		}
	}, []);

	useEffect(() => {
		let active = true;
		const task = async () => {
			const next = await loadData();
			if (active) {
				setState(next);
			}
		};
		void task();
		return () => {
			active = false;
		};
	}, [loadData]);

	function retry() {
		setState({ kind: "loading" });
		void loadData().then((next) => setState(next));
	}

	async function refreshDevices() {
		const devices = await settingsApi.devices();
		setState((previous) =>
			previous.kind === "ready"
				? {
						...previous,
						devices: Array.isArray(devices) ? devices : [],
					}
				: previous,
		);
	}

	async function logout() {
		if (logoutRef.current) {
			return;
		}
		logoutRef.current = true;
		setLogoutBusy(true);
		setLogoutError(null);
		try {
			await settingsApi.logout();
			invalidateSession();
			await navigate({ to: "/pair", replace: true });
		} catch (cause) {
			setLogoutError(humanizeError(cause));
			setLogoutOpen(false);
		} finally {
			logoutRef.current = false;
			setLogoutBusy(false);
		}
	}

	function requestLogout() {
		setLogoutError(null);
		setLogoutOpen(true);
	}

	function cancelLogout() {
		if (!logoutBusy) {
			setLogoutOpen(false);
		}
	}

	async function addPasskey() {
		if (passkeyRef.current || securityNotice?.kind === "unavailable") {
			return;
		}
		passkeyRef.current = true;
		setPasskeyBusy(true);
		setSecurityNotice(null);
		try {
			await registerPasskey();
			setSecurityNotice({ kind: "registered" });
		} catch (cause) {
			if (cause instanceof ApiError && cause.code === "passkey_unavailable") {
				setSecurityNotice({ kind: "unavailable" });
			} else {
				setSecurityNotice({ kind: "error", message: humanizeError(cause) });
			}
		} finally {
			passkeyRef.current = false;
			setPasskeyBusy(false);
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
			// self приходит с бэкенда: своё устройство отзывается без
			// подтверждения, чужое — через прозрачный step-up.
			if (device.self) {
				await settingsApi.revokeDevice(device.id);
			} else {
				await withStepUp(() => settingsApi.revokeDevice(device.id));
			}
			await refreshDevices();
		} catch (cause) {
			if (cause instanceof ApiError && cause.code === "no_passkey") {
				setSecurityNotice({ kind: "no_passkey" });
			} else if (
				cause instanceof ApiError &&
				cause.code === "passkey_unavailable"
			) {
				setSecurityNotice({ kind: "unavailable" });
			} else {
				setDevicesError(humanizeError(cause));
			}
		} finally {
			revokeRef.current = false;
			setRevokingId(null);
		}
	}

	async function togglePush(enable: boolean) {
		if (pushRef.current) {
			return;
		}
		pushRef.current = true;
		setPushBusy(true);
		setPushError(null);
		try {
			if (enable) {
				await push.enablePush();
			} else {
				await push.disablePush();
			}
		} catch (cause) {
			setPushError(
				cause instanceof PushError ? cause.message : humanizeError(cause),
			);
		} finally {
			pushRef.current = false;
			setPushBusy(false);
		}
	}

	return {
		state,
		retry,
		logoutOpen,
		logoutBusy,
		logoutError,
		requestLogout,
		cancelLogout,
		confirmLogout: () => {
			void logout();
		},
		securityNotice,
		passkeyBusy,
		addPasskey: () => {
			void addPasskey();
		},
		revokingId,
		devicesError,
		revoke: (device) => {
			void revoke(device);
		},
		push,
		pushBusy,
		pushError,
		togglePush: (enable) => {
			void togglePush(enable);
		},
	};
}
