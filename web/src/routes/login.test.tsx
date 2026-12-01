import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../api/session";
import {
	jsonResponse,
	renderAt,
	requestBody,
	requestUrl,
	stubFetch,
} from "../test/apiHarness";

const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

const loginBegin = {
	challengeId: "challenge-login",
	publicKey: { challenge: "login-challenge" },
};

const loginCredential = {
	id: "cred-login",
	rawId: "cred-login",
	type: "public-key",
	response: {
		clientDataJSON: "data",
		authenticatorData: "auth-data",
		signature: "signature",
		userHandle: null,
	},
	clientExtensionResults: {},
};

function noContent(): Response {
	return new Response(null, { status: 204 });
}

type ServerOptions = {
	finish?: () => Response;
	begin?: () => Response;
};

function server(options: ServerOptions = {}) {
	return stubFetch((url, init) => {
		const method = init?.method ?? "GET";
		if (url === "/api/auth/login/begin" && method === "POST") {
			return options.begin?.() ?? jsonResponse(loginBegin);
		}
		if (url === "/api/auth/login/finish" && method === "POST") {
			return options.finish?.() ?? noContent();
		}
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel", deviceId: 1 });
		}
		if (url === "/api/scripts") {
			return jsonResponse([]);
		}
		if (url === "/api/runs?limit=5") {
			return jsonResponse([]);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function loginButton() {
	return screen.getByRole("button", { name: "Войти по отпечатку / Face ID" });
}

beforeEach(() => {
	invalidateSession();
	webauthn.startAuthentication.mockReset();
	webauthn.startAuthentication.mockResolvedValue(loginCredential);
});

afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("login screen", () => {
	it("authenticates and navigates to the redirect target", async () => {
		const fetchMock = server();
		const router = await renderAt("/login?redirect=%2Fscripts");

		fireEvent.click(loginButton());

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/scripts"),
		);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);

		const finish = fetchMock.mock.calls.find(
			([input, init]) =>
				requestUrl(input) === "/api/auth/login/finish" &&
				init?.method === "POST",
		);
		expect(finish).toBeDefined();
		expect(requestBody(finish?.[1])).toMatchObject({
			challengeId: "challenge-login",
			credential: loginCredential,
		});
	});

	it("shows «Не удалось войти» for login_failed", async () => {
		server({
			finish: () =>
				jsonResponse({ code: "login_failed", message: "login failed" }, 401),
		});
		const router = await renderAt("/login");

		fireEvent.click(loginButton());

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Не удалось войти",
		);
		expect(router.state.location.pathname).toBe("/login");
	});

	it("offers QR pairing when passkeys are unavailable", async () => {
		server({
			begin: () =>
				jsonResponse(
					{ code: "passkey_unavailable", message: "passkeys need https" },
					403,
				),
		});
		await renderAt("/login");

		fireEvent.click(loginButton());

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Passkey доступны только по HTTPS на домене",
		);
		const fallback = screen.getByRole("link", { name: "Подключить по QR" });
		expect(fallback).toHaveAttribute("href", "/pair");
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("always offers QR pairing as a secondary path", async () => {
		server();
		await renderAt("/login");

		expect(
			screen.getByRole("link", { name: "Подключить новое устройство по QR" }),
		).toHaveAttribute("href", "/pair");
	});
});
