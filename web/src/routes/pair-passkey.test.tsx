import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../api/session";
import { createAppRouter } from "../router";
import { requestUrl, stubFetch } from "../test/apiHarness";

const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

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

function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function noContent(): Response {
	return new Response(null, { status: 204 });
}

function server() {
	return stubFetch((url, init) => {
		const method = init?.method ?? "GET";
		if (url === "/api/pair" && method === "POST") {
			return jsonResponse({});
		}
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel", deviceId: 1 });
		}
		if (url === "/api/auth/passkey/register/begin") {
			return jsonResponse(registrationBegin);
		}
		if (url === "/api/auth/passkey/register/finish") {
			return noContent();
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

async function renderPair() {
	const router = createAppRouter(
		createMemoryHistory({ initialEntries: ["/pair"] }),
	);
	await router.load();
	render(<RouterProvider router={router} />);
	return router;
}

async function pairAndPrompt() {
	fireEvent.click(
		screen.getByRole("button", { name: "Подключить устройство" }),
	);
	expect(
		await screen.findByRole("heading", {
			name: "Добавить Face ID для входа без QR?",
		}),
	).toBeInTheDocument();
}

beforeEach(() => {
	invalidateSession();
	window.history.replaceState(null, "", "/pair#t=secret-token");
	webauthn.startRegistration.mockReset();
	webauthn.startRegistration.mockResolvedValue(registrationCredential);
});

afterEach(() => {
	invalidateSession();
	window.history.replaceState(null, "", "/pair");
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("post-pair passkey prompt", () => {
	it("registers a passkey and then continues to the app", async () => {
		const fetchMock = server();
		const router = await renderPair();
		await pairAndPrompt();

		fireEvent.click(screen.getByRole("button", { name: "Добавить" }));

		await waitFor(() => expect(router.state.location.pathname).toBe("/"));
		expect(webauthn.startRegistration).toHaveBeenCalledTimes(1);
		const urls = fetchMock.mock.calls.map(([input]) => requestUrl(input));
		expect(urls).toContain("/api/auth/passkey/register/begin");
		expect(urls).toContain("/api/auth/passkey/register/finish");
	});

	it("skips registration when the user chooses Позже", async () => {
		const fetchMock = server();
		const router = await renderPair();
		await pairAndPrompt();

		fireEvent.click(screen.getByRole("button", { name: "Позже" }));

		await waitFor(() => expect(router.state.location.pathname).toBe("/"));
		expect(webauthn.startRegistration).not.toHaveBeenCalled();
		expect(
			fetchMock.mock.calls.some(([input]) =>
				requestUrl(input).startsWith("/api/auth/passkey/register"),
			),
		).toBe(false);
	});
});
