import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { createAppRouter } from "../router";

const pairButtonName = "Подключить устройство";
const pairButtonPattern = /Подключ/;
const noTokenHint = /Откройте ссылку из QR-кода/;

function jsonResponse(body: unknown, status = 200) {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function requestURL(input: RequestInfo | URL): string {
	if (typeof input === "string") {
		return input;
	}
	return input instanceof URL ? input.href : input.url;
}

async function renderPair(path = "/pair") {
	const router = createAppRouter(
		createMemoryHistory({ initialEntries: [path] }),
	);
	await router.load();
	render(<RouterProvider router={router} />);
	return router;
}

async function dismissPasskeyPrompt() {
	fireEvent.click(await screen.findByRole("button", { name: "Позже" }));
}

function pairFetchMock() {
	return vi.fn((input: RequestInfo | URL, _init?: RequestInit) => {
		const url = requestURL(input);
		if (url === "/api/pair") {
			return Promise.resolve(jsonResponse({}));
		}
		return Promise.resolve(jsonResponse({ deviceName: "Pixel" }));
	});
}

describe("pair screen", () => {
	afterEach(() => {
		window.history.replaceState(null, "", "/pair");
		vi.unstubAllGlobals();
	});

	it("exchanges the hash token, confirms the session and navigates home", async () => {
		window.history.replaceState(null, "", "/pair#t=secret-token");
		const fetchMock = pairFetchMock();
		vi.stubGlobal("fetch", fetchMock);

		const router = await renderPair();
		await dismissPasskeyPrompt();

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/");
		});

		const pairCall = fetchMock.mock.calls.find(
			([path]) => requestURL(path) === "/api/pair",
		);
		expect(pairCall).toBeDefined();
		expect(
			fetchMock.mock.calls.filter(([path]) => requestURL(path) === "/api/pair"),
		).toHaveLength(1);
		expect(pairCall?.[1]?.body).toBe(JSON.stringify({ token: "secret-token" }));
		expect(
			fetchMock.mock.calls.some(
				([path]) => requestURL(path) === "/api/session",
			),
		).toBe(true);
		expect(router.state.location.hash).toBe("");
	});

	it("honours a safe redirect from the search string", async () => {
		window.history.replaceState(null, "", "/pair#t=secret-token");
		vi.stubGlobal("fetch", pairFetchMock());

		const router = await renderPair("/pair?redirect=%2Fdocker");
		await dismissPasskeyPrompt();

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/docker");
		});
	});

	it.each([
		"%2F%2Fevil.example",
		"%2F%5Cevil.example",
	])("ignores unsafe redirect %s", async (redirect) => {
		window.history.replaceState(null, "", "/pair#t=secret-token");
		vi.stubGlobal("fetch", pairFetchMock());

		const router = await renderPair(`/pair?redirect=${redirect}`);
		await dismissPasskeyPrompt();

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/");
		});
	});

	it("starts the exchange once and ignores extra clicks while it runs", async () => {
		window.history.replaceState(null, "", "/pair#t=secret-token");
		let resolvePair: (response: Response) => void = () => undefined;
		const pairResponse = new Promise<Response>((resolve) => {
			resolvePair = resolve;
		});
		const fetchMock = vi.fn((input: RequestInfo | URL, _init?: RequestInit) => {
			if (requestURL(input) === "/api/pair") {
				return pairResponse;
			}
			return Promise.resolve(jsonResponse({ deviceName: "Pixel" }));
		});
		vi.stubGlobal("fetch", fetchMock);

		const router = await renderPair();
		const button = screen.getByRole("button", { name: pairButtonPattern });
		act(() => {
			fireEvent.click(button);
			fireEvent.click(button);
		});

		const pairCalls = () =>
			fetchMock.mock.calls.filter(([path]) => requestURL(path) === "/api/pair");
		expect(pairCalls()).toHaveLength(1);

		resolvePair(jsonResponse({}));
		await dismissPasskeyPrompt();
		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/");
		});
		expect(pairCalls()).toHaveLength(1);
	});

	it("renders without the authenticated shell", async () => {
		await renderPair();

		expect(
			screen.getByRole("heading", { name: "Подключение устройства" }),
		).toBeInTheDocument();
		expect(screen.queryByTestId("app-shell")).toBeNull();
		expect(screen.queryByRole("link", { name: "Обзор" })).toBeNull();
	});

	it("shows an instruction instead of an error when the link has no token", async () => {
		window.history.replaceState(null, "", "/pair");
		const fetchMock = vi.fn();
		vi.stubGlobal("fetch", fetchMock);

		await renderPair();

		expect(await screen.findByText(noTokenHint)).toBeInTheDocument();
		expect(screen.queryByRole("alert")).toBeNull();
		expect(fetchMock).not.toHaveBeenCalled();
	});

	it("shows a Russian message for a known backend code", async () => {
		window.history.replaceState(null, "", "/pair#t=expired-token");
		vi.stubGlobal(
			"fetch",
			vi.fn().mockResolvedValue(
				jsonResponse(
					{
						code: "pair_failed",
						message: "token is invalid or expired",
					},
					410,
				),
			),
		);

		const router = await renderPair();

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Ссылка недействительна или истекла",
		);
		expect(router.state.location.pathname).toBe("/pair");
	});

	it("retries the exchange after an error", async () => {
		window.history.replaceState(null, "", "/pair#t=retry-token");
		let pairAttempts = 0;
		const fetchMock = vi.fn((input: RequestInfo | URL, _init?: RequestInit) => {
			if (requestURL(input) === "/api/pair") {
				pairAttempts++;
				if (pairAttempts === 1) {
					return Promise.resolve(
						jsonResponse(
							{ code: "pair_failed", message: "token is invalid or expired" },
							410,
						),
					);
				}
				return Promise.resolve(jsonResponse({}));
			}
			return Promise.resolve(jsonResponse({ deviceName: "Pixel" }));
		});
		vi.stubGlobal("fetch", fetchMock);

		await renderPair();
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Ссылка недействительна или истекла",
		);

		fireEvent.click(screen.getByRole("button", { name: pairButtonName }));

		expect(
			await screen.findByRole("heading", {
				name: "Добавить Face ID для входа без QR?",
			}),
		).toBeInTheDocument();
		expect(pairAttempts).toBe(2);
	});
});
