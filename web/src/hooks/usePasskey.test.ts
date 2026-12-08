import { renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError, api } from "../api/client";
import { usePasskey } from "./usePasskey";

// Церемонии WebAuthn мокаем на границе @simplewebauthn/browser, а транспорт —
// на уровне fetch (как в client.test.ts): хук ходит в сеть через api/client.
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

const registrationBegin = {
	challengeId: "challenge-reg",
	publicKey: { challenge: "reg-challenge" },
};

const registrationCredential = {
	id: "cred-reg",
	rawId: "cred-reg",
	type: "public-key",
	response: { clientDataJSON: "data", attestationObject: "attestation" },
	clientExtensionResults: {},
};

function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function noContent(): Response {
	return new Response(null, { status: 204 });
}

function stepUpRequired(): Response {
	return jsonResponse(
		{ code: "step_up_required", message: "step-up required" },
		403,
	);
}

function requestUrl(input: RequestInfo | URL): string {
	if (typeof input === "string") {
		return input;
	}
	return input instanceof URL ? input.href : input.url;
}

beforeEach(() => {
	webauthn.startRegistration.mockReset();
	webauthn.startAuthentication.mockReset();
	webauthn.startAuthentication.mockResolvedValue(stepUpCredential);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("usePasskey().withStepUp", () => {
	it("лечит 403 step_up_required церемонией и ровно одним повтором", async () => {
		let runAttempts = 0;
		const fetchMock = vi.fn((input: RequestInfo | URL) => {
			const url = requestUrl(input);
			if (url === "/api/stepup/begin") {
				return Promise.resolve(jsonResponse(stepUpBegin));
			}
			if (url === "/api/stepup/finish") {
				return Promise.resolve(noContent());
			}
			if (url === "/api/scripts/1/run") {
				runAttempts += 1;
				return Promise.resolve(
					runAttempts === 1
						? stepUpRequired()
						: jsonResponse({ runId: 7 }, 202),
				);
			}
			return Promise.resolve(
				jsonResponse({ code: "not_found", message: "not found" }, 404),
			);
		});
		vi.stubGlobal("fetch", fetchMock);

		const { result } = renderHook(() => usePasskey());
		const action = vi.fn(() =>
			api.post<{ runId: number }>("/api/scripts/1/run"),
		);

		await expect(result.current.withStepUp(() => action())).resolves.toEqual({
			runId: 7,
		});

		expect(action).toHaveBeenCalledTimes(2);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
		expect(webauthn.startAuthentication).toHaveBeenCalledWith({
			optionsJSON: stepUpBegin.publicKey,
		});
		expect(fetchMock.mock.calls.map(([input]) => requestUrl(input))).toEqual([
			"/api/scripts/1/run",
			"/api/stepup/begin",
			"/api/stepup/finish",
			"/api/scripts/1/run",
		]);
	});

	it("не повторяет действие, если бэкенд снова просит step-up", async () => {
		const fetchMock = vi.fn((input: RequestInfo | URL) => {
			const url = requestUrl(input);
			if (url === "/api/stepup/begin") {
				return Promise.resolve(jsonResponse(stepUpBegin));
			}
			if (url === "/api/stepup/finish") {
				return Promise.resolve(noContent());
			}
			return Promise.resolve(stepUpRequired());
		});
		vi.stubGlobal("fetch", fetchMock);

		const { result } = renderHook(() => usePasskey());
		const action = vi.fn(() =>
			api.post<{ runId: number }>("/api/scripts/1/run"),
		);

		const error = await result.current
			.withStepUp(() => action())
			.catch((cause: unknown) => cause);

		expect(error).toBeInstanceOf(ApiError);
		expect(action).toHaveBeenCalledTimes(2);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
	});

	it("пробрасывает отказ passkey вызывающему без повтора", async () => {
		const fetchMock = vi.fn((input: RequestInfo | URL) => {
			const url = requestUrl(input);
			if (url === "/api/stepup/begin") {
				return Promise.resolve(jsonResponse(stepUpBegin));
			}
			if (url === "/api/stepup/finish") {
				return Promise.resolve(noContent());
			}
			return Promise.resolve(stepUpRequired());
		});
		vi.stubGlobal("fetch", fetchMock);
		const aborted = new DOMException("отмена", "NotAllowedError");
		webauthn.startAuthentication.mockRejectedValue(aborted);

		const { result } = renderHook(() => usePasskey());
		const action = vi.fn(() =>
			api.post<{ runId: number }>("/api/scripts/1/run"),
		);

		await expect(result.current.withStepUp(() => action())).rejects.toBe(
			aborted,
		);
		// Исходное действие вызвано один раз, повтора после отказа нет.
		expect(action).toHaveBeenCalledTimes(1);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
	});

	it("пропускает мимо церемонии ошибки без step_up_required", async () => {
		const { result } = renderHook(() => usePasskey());
		const forbidden = new ApiError(403, "forbidden", "forbidden");
		const offline = new TypeError("network down");

		await expect(
			result.current.withStepUp(() => Promise.reject(forbidden)),
		).rejects.toBe(forbidden);
		await expect(
			result.current.withStepUp(() => Promise.reject(offline)),
		).rejects.toBe(offline);

		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});
});

describe("usePasskey().stepUp", () => {
	it("проходит церемонию begin/finish напрямую", async () => {
		const fetchMock = vi.fn((input: RequestInfo | URL) => {
			const url = requestUrl(input);
			if (url === "/api/stepup/begin") {
				return Promise.resolve(jsonResponse(stepUpBegin));
			}
			if (url === "/api/stepup/finish") {
				return Promise.resolve(noContent());
			}
			return Promise.resolve(
				jsonResponse({ code: "not_found", message: "not found" }, 404),
			);
		});
		vi.stubGlobal("fetch", fetchMock);

		const { result } = renderHook(() => usePasskey());

		await result.current.stepUp();

		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
		expect(webauthn.startAuthentication).toHaveBeenCalledWith({
			optionsJSON: stepUpBegin.publicKey,
		});
		expect(fetchMock.mock.calls.map(([input]) => requestUrl(input))).toEqual([
			"/api/stepup/begin",
			"/api/stepup/finish",
		]);
	});
});

describe("usePasskey().registerPasskey", () => {
	it("пробрасывает отказ finish вызывающему", async () => {
		webauthn.startRegistration.mockResolvedValue(registrationCredential);
		const fetchMock = vi.fn((input: RequestInfo | URL) => {
			const url = requestUrl(input);
			if (url === "/api/auth/passkey/register/begin") {
				return Promise.resolve(jsonResponse(registrationBegin));
			}
			if (url === "/api/auth/passkey/register/finish") {
				return Promise.resolve(
					jsonResponse({ code: "internal", message: "boom" }, 500),
				);
			}
			return Promise.resolve(
				jsonResponse({ code: "not_found", message: "not found" }, 404),
			);
		});
		vi.stubGlobal("fetch", fetchMock);

		const { result } = renderHook(() => usePasskey());

		const error = await result.current
			.registerPasskey()
			.catch((cause: unknown) => cause);

		expect(error).toBeInstanceOf(ApiError);
		expect(webauthn.startRegistration).toHaveBeenCalledTimes(1);
		expect(webauthn.startRegistration).toHaveBeenCalledWith({
			optionsJSON: registrationBegin.publicKey,
		});
		expect(fetchMock.mock.calls.map(([input]) => requestUrl(input))).toEqual([
			"/api/auth/passkey/register/begin",
			"/api/auth/passkey/register/finish",
		]);
	});
});
