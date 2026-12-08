import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../api/session";
import type { Device } from "../api/types";
import { jsonResponse, stubFetch } from "../test/apiHarness";
import { PushError } from "./usePush";
import { useSettingsScreen } from "./useSettingsScreen";

// useDeviceManagement и usePush мокаем на уровне хуков: экран делегирует им
// действия, а транспорт для загрузки тестируем через fetch-стаб, как везде.
const deviceManagementHandle = vi.hoisted(() => ({
	hook: vi.fn(),
	revoke: vi.fn(),
}));

vi.mock("./useDeviceManagement", () => ({
	useDeviceManagement: deviceManagementHandle.hook,
}));

const pushHandle = vi.hoisted(() => ({
	enablePush: vi.fn(),
	disablePush: vi.fn(),
}));

vi.mock("./usePush", async (importOriginal) => {
	const actual = await importOriginal<typeof import("./usePush")>();
	return {
		...actual,
		usePush: () => ({
			supported: true,
			permission: "granted",
			subscribed: false,
			enablePush: pushHandle.enablePush,
			disablePush: pushHandle.disablePush,
		}),
	};
});

const navigateMock = vi.hoisted(() => vi.fn());

vi.mock("@tanstack/react-router", async (importOriginal) => {
	const actual =
		await importOriginal<typeof import("@tanstack/react-router")>();
	return { ...actual, useNavigate: () => navigateMock };
});

// Церемония registerPasskey идёт через настоящий usePasskey: мокаем только
// границу @simplewebauthn/browser.
const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

const pixel: Device = {
	id: 1,
	name: "Pixel",
	lastSeen: "2026-12-01T10:00:00Z",
	self: true,
};

const registrationBegin = {
	challengeId: "challenge-reg",
	publicKey: { challenge: "reg-challenge", rp: { name: "Bellhop" } },
};

const registrationCredential = {
	id: "cred-reg",
	rawId: "cred-reg",
	type: "public-key",
	response: { clientDataJSON: "data", attestationObject: "attestation" },
	clientExtensionResults: {},
};

function noContent(): Response {
	return new Response(null, { status: 204 });
}

type ServerOptions = {
	session?: () => Response | Promise<Response>;
	devices?: () => Response | Promise<Response>;
	logout?: () => Response | Promise<Response>;
	registerBegin?: () => Response | Promise<Response>;
};

function settingsFetch(options: ServerOptions = {}) {
	return stubFetch((url, init) => {
		const method = init?.method ?? "GET";
		if (url === "/api/session" && method === "GET") {
			return (
				options.session?.() ??
				jsonResponse({ deviceName: "Pixel", deviceId: 1, hasPasskey: false })
			);
		}
		if (url === "/api/session" && method === "DELETE") {
			return options.logout?.() ?? noContent();
		}
		if (url === "/api/devices") {
			return options.devices?.() ?? jsonResponse([pixel]);
		}
		if (url === "/api/health") {
			return jsonResponse({ status: "ok", version: "1.4.2" });
		}
		if (url === "/api/auth/passkey/register/begin") {
			return options.registerBegin?.() ?? jsonResponse(registrationBegin);
		}
		if (url === "/api/auth/passkey/register/finish") {
			return noContent();
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

beforeEach(() => {
	invalidateSession();
	navigateMock.mockReset().mockResolvedValue(undefined);
	webauthn.startRegistration.mockReset();
	webauthn.startAuthentication.mockReset();
	pushHandle.enablePush.mockReset().mockResolvedValue(undefined);
	pushHandle.disablePush.mockReset().mockResolvedValue(undefined);
	deviceManagementHandle.revoke.mockReset();
	deviceManagementHandle.hook.mockReturnValue({
		rename: {
			editingId: null,
			busy: false,
			error: null,
			start: () => undefined,
			cancel: () => undefined,
			submit: () => undefined,
		},
		revokingId: null,
		revoke: deviceManagementHandle.revoke,
		revokeOthers: {
			open: false,
			busy: false,
			notice: null,
			request: () => undefined,
			cancel: () => undefined,
			confirm: () => undefined,
		},
	});
});

afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("useSettingsScreen", () => {
	it("загружает сессию, устройства и здоровье", async () => {
		settingsFetch();
		const { result } = renderHook(() => useSettingsScreen());

		await waitFor(() => expect(result.current.state.kind).toBe("ready"));
		expect(result.current.state).toEqual({
			kind: "ready",
			session: { deviceName: "Pixel", deviceId: 1, hasPasskey: false },
			devices: [pixel],
			health: { status: "ok", version: "1.4.2" },
		});
	});

	it("показывает ошибку загрузки и повторяет по retry", async () => {
		let attempts = 0;
		settingsFetch({
			session: () => {
				attempts += 1;
				return attempts === 1
					? jsonResponse({ code: "internal", message: "boom" }, 500)
					: jsonResponse({ deviceName: "Pixel", deviceId: 1 });
			},
		});
		const { result } = renderHook(() => useSettingsScreen());

		await waitFor(() => expect(result.current.state.kind).toBe("error"));
		expect(result.current.state).toEqual({
			kind: "error",
			message: "Что-то пошло не так, попробуйте позже",
		});

		act(() => result.current.retry());

		await waitFor(() => expect(result.current.state.kind).toBe("ready"));
		expect(attempts).toBe(2);
	});

	it("разлогинивает и уходит на /login", async () => {
		settingsFetch();
		const { result } = renderHook(() => useSettingsScreen());
		await waitFor(() => expect(result.current.state.kind).toBe("ready"));

		act(() => result.current.requestLogout());
		expect(result.current.logoutOpen).toBe(true);

		act(() => result.current.confirmLogout());

		await waitFor(() => expect(navigateMock).toHaveBeenCalledTimes(1));
		expect(navigateMock).toHaveBeenCalledWith({ to: "/login", replace: true });
		expect(result.current.logoutBusy).toBe(false);
		expect(result.current.logoutError).toBeNull();
	});

	it("показывает ошибку выхода и закрывает диалог", async () => {
		settingsFetch({
			logout: () => jsonResponse({ code: "internal", message: "boom" }, 500),
		});
		const { result } = renderHook(() => useSettingsScreen());
		await waitFor(() => expect(result.current.state.kind).toBe("ready"));

		act(() => result.current.requestLogout());
		act(() => result.current.confirmLogout());

		await waitFor(() =>
			expect(result.current.logoutError).toBe(
				"Что-то пошло не так, попробуйте позже",
			),
		);
		expect(result.current.logoutOpen).toBe(false);
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("регистрирует passkey и помечает сессию", async () => {
		webauthn.startRegistration.mockResolvedValue(registrationCredential);
		settingsFetch();
		const { result } = renderHook(() => useSettingsScreen());
		await waitFor(() => expect(result.current.state.kind).toBe("ready"));

		act(() => result.current.addPasskey());

		await waitFor(() =>
			expect(result.current.securityNotice).toEqual({ kind: "registered" }),
		);
		expect(webauthn.startRegistration).toHaveBeenCalledWith({
			optionsJSON: registrationBegin.publicKey,
		});
		const state = result.current.state;
		expect(state.kind).toBe("ready");
		if (state.kind === "ready") {
			expect(state.session.hasPasskey).toBe(true);
		}
	});

	it("показывает HTTPS-подсказку, когда passkey недоступны", async () => {
		settingsFetch({
			registerBegin: () =>
				jsonResponse(
					{ code: "passkey_unavailable", message: "not configured" },
					503,
				),
		});
		const { result } = renderHook(() => useSettingsScreen());
		await waitFor(() => expect(result.current.state.kind).toBe("ready"));

		act(() => result.current.addPasskey());

		await waitFor(() =>
			expect(result.current.securityNotice).toEqual({ kind: "unavailable" }),
		);
		expect(webauthn.startRegistration).not.toHaveBeenCalled();
	});

	it("делегирует включение и выключение пушей хуку usePush", async () => {
		settingsFetch();
		const { result } = renderHook(() => useSettingsScreen());
		await waitFor(() => expect(result.current.state.kind).toBe("ready"));

		act(() => result.current.togglePush(true));

		await waitFor(() => expect(pushHandle.enablePush).toHaveBeenCalledTimes(1));
		expect(result.current.pushBusy).toBe(false);
		expect(result.current.pushError).toBeNull();

		act(() => result.current.togglePush(false));

		await waitFor(() =>
			expect(pushHandle.disablePush).toHaveBeenCalledTimes(1),
		);
	});

	it("показывает клиентскую ошибку включения пушей как есть", async () => {
		pushHandle.enablePush.mockRejectedValue(
			new PushError(
				"permission_denied",
				"Уведомления запрещены — разрешите их в настройках браузера",
			),
		);
		settingsFetch();
		const { result } = renderHook(() => useSettingsScreen());
		await waitFor(() => expect(result.current.state.kind).toBe("ready"));

		act(() => result.current.togglePush(true));

		await waitFor(() =>
			expect(result.current.pushError).toBe(
				"Уведомления запрещены — разрешите их в настройках браузера",
			),
		);
	});

	it("делегирует отзыв устройств хуку useDeviceManagement", async () => {
		deviceManagementHandle.hook.mockReturnValue({
			rename: {
				editingId: null,
				busy: false,
				error: null,
				start: () => undefined,
				cancel: () => undefined,
				submit: () => undefined,
			},
			revokingId: 2,
			revoke: deviceManagementHandle.revoke,
			revokeOthers: {
				open: false,
				busy: false,
				notice: null,
				request: () => undefined,
				cancel: () => undefined,
				confirm: () => undefined,
			},
		});
		settingsFetch();
		const { result } = renderHook(() => useSettingsScreen());
		await waitFor(() => expect(result.current.state.kind).toBe("ready"));

		expect(result.current.revokingId).toBe(2);

		act(() => result.current.revoke(pixel));

		expect(deviceManagementHandle.revoke).toHaveBeenCalledWith(pixel);
	});
});
