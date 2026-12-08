import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Device } from "../api/types";
import { jsonResponse, requestUrl, stubFetch } from "../test/apiHarness";
import { FakeEventSource } from "../test/fakeEventSource";
import { useDeviceManagement } from "./useDeviceManagement";
import { LiveProvider } from "./useLiveEvents";

// Церемонию WebAuthn мокаем на границе @simplewebauthn/browser, а транспорт —
// на уровне fetch: хук ходит в сеть через api/client.
const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

const stepUpBegin = {
	challengeId: "challenge-step",
	publicKey: { challenge: "auth-challenge" },
};

const stepUpCredential = {
	id: "cred-auth",
	rawId: "cred-auth",
	type: "public-key",
	response: {
		clientDataJSON: "data",
		authenticatorData: "auth-data",
		signature: "signature",
		userHandle: null,
	},
	clientExtensionResults: {},
};

const pixel: Device = {
	id: 1,
	name: "Pixel",
	lastSeen: "2026-12-01T10:00:00Z",
	self: true,
};

const laptop: Device = {
	id: 2,
	name: "Laptop",
	lastSeen: "2026-11-30T08:30:00Z",
	self: false,
};

function noContent(): Response {
	return new Response(null, { status: 204 });
}

type ServerOptions = {
	revoke?: (id: number, attempt: number) => Response | Promise<Response>;
	revokeOthers?: (attempt: number) => Response | Promise<Response>;
	stepUpBegin?: () => Response;
};

function deviceFetch(options: ServerOptions = {}) {
	let revokeAttempts = 0;
	let revokeOthersAttempts = 0;
	return stubFetch((url, init) => {
		const method = init?.method ?? "GET";
		if (url === "/api/runs/active") {
			return jsonResponse([]);
		}
		if (url.startsWith("/api/devices/") && method === "DELETE") {
			const id = Number(url.slice("/api/devices/".length));
			revokeAttempts += 1;
			return options.revoke?.(id, revokeAttempts) ?? noContent();
		}
		if (url === "/api/devices/revoke-others" && method === "POST") {
			revokeOthersAttempts += 1;
			return (
				options.revokeOthers?.(revokeOthersAttempts) ??
				jsonResponse({ revoked: 1 })
			);
		}
		if (url === "/api/stepup/begin") {
			return options.stepUpBegin?.() ?? jsonResponse(stepUpBegin);
		}
		if (url === "/api/stepup/finish") {
			return noContent();
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function stepUpRequired(): Response {
	return jsonResponse(
		{ code: "step_up_required", message: "step-up required" },
		403,
	);
}

function setup(options: ServerOptions = {}) {
	const fetchMock = deviceFetch(options);
	const refreshDevices = vi.fn().mockResolvedValue(undefined);
	const setDevicesError = vi.fn();
	const setSecurityNotice = vi.fn();
	const { result } = renderHook(
		() =>
			useDeviceManagement({
				refreshDevices,
				setDevicesError,
				setSecurityNotice,
			}),
		{ wrapper: LiveProvider },
	);
	return {
		fetchMock,
		refreshDevices,
		setDevicesError,
		setSecurityNotice,
		result,
	};
}

beforeEach(() => {
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
	webauthn.startRegistration.mockReset();
	webauthn.startAuthentication.mockReset();
	webauthn.startAuthentication.mockResolvedValue(stepUpCredential);
});

afterEach(() => {
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("useDeviceManagement", () => {
	it("отзывает своё устройство без step-up", async () => {
		const { fetchMock, refreshDevices, setDevicesError, result } = setup();

		act(() => result.current.revoke(pixel));

		await waitFor(() => expect(refreshDevices).toHaveBeenCalledTimes(1));
		expect(result.current.revokingId).toBeNull();
		expect(setDevicesError).toHaveBeenCalledWith(null);
		const deletes = fetchMock.mock.calls.filter(
			([input, init]) =>
				input === "/api/devices/1" && init?.method === "DELETE",
		);
		expect(deletes).toHaveLength(1);
		expect(
			fetchMock.mock.calls.some(([input]) =>
				requestUrl(input).startsWith("/api/stepup/"),
			),
		).toBe(false);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("отзывает чужое устройство через step-up с ровно одним повтором", async () => {
		const { fetchMock, refreshDevices, result } = setup({
			revoke: (_id, attempt) =>
				attempt === 1 ? stepUpRequired() : noContent(),
		});

		act(() => result.current.revoke(laptop));

		await waitFor(() => expect(refreshDevices).toHaveBeenCalledTimes(1));
		expect(result.current.revokingId).toBeNull();
		const deletes = fetchMock.mock.calls.filter(
			([input, init]) =>
				input === "/api/devices/2" && init?.method === "DELETE",
		);
		expect(deletes).toHaveLength(2);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
		expect(webauthn.startAuthentication).toHaveBeenCalledWith({
			optionsJSON: stepUpBegin.publicKey,
		});
	});

	it("кладёт серверную ошибку отзыва в devicesError и сбрасывает revokingId", async () => {
		const { setDevicesError, setSecurityNotice, result } = setup({
			revoke: () => jsonResponse({ code: "internal", message: "boom" }, 500),
		});

		act(() => result.current.revoke(laptop));

		await waitFor(() =>
			expect(setDevicesError).toHaveBeenCalledWith(
				"Что-то пошло не так, попробуйте позже",
			),
		);
		expect(result.current.revokingId).toBeNull();
		expect(setSecurityNotice).not.toHaveBeenCalled();
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("переводит отсутствие passkey в security-подсказку, а не в ошибку", async () => {
		const { setDevicesError, setSecurityNotice, result } = setup({
			revoke: () => stepUpRequired(),
			stepUpBegin: () =>
				jsonResponse({ code: "no_passkey", message: "no passkey" }, 409),
		});

		act(() => result.current.revoke(laptop));

		await waitFor(() =>
			expect(setSecurityNotice).toHaveBeenCalledWith({ kind: "no_passkey" }),
		);
		expect(result.current.revokingId).toBeNull();
		expect(
			setDevicesError.mock.calls.filter(([message]) => message !== null),
		).toHaveLength(0);
	});

	it("отзывает остальные устройства через step-up и показывает счётчик", async () => {
		const { fetchMock, refreshDevices, result } = setup({
			revokeOthers: (attempt) =>
				attempt === 1 ? stepUpRequired() : jsonResponse({ revoked: 2 }),
		});

		act(() => result.current.revokeOthers.request());
		expect(result.current.revokeOthers.open).toBe(true);

		act(() => result.current.revokeOthers.confirm());

		await waitFor(() =>
			expect(result.current.revokeOthers.notice).toBe("Отозвано: 2"),
		);
		expect(result.current.revokeOthers.open).toBe(false);
		expect(refreshDevices).toHaveBeenCalledTimes(1);
		const posts = fetchMock.mock.calls.filter(
			([input, init]) =>
				input === "/api/devices/revoke-others" && init?.method === "POST",
		);
		expect(posts).toHaveLength(2);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
	});

	it("говорит, что других устройств нет, когда отзывать нечего", async () => {
		const { result } = setup({
			revokeOthers: () => jsonResponse({ revoked: 0 }),
		});

		act(() => result.current.revokeOthers.request());
		act(() => result.current.revokeOthers.confirm());

		await waitFor(() =>
			expect(result.current.revokeOthers.notice).toBe("Других устройств нет"),
		);
		expect(result.current.revokeOthers.open).toBe(false);
	});
});
