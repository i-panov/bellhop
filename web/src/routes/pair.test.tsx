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

function clickPair() {
	fireEvent.click(
		screen.getByRole("button", { name: "Подключить устройство" }),
	);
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
		clickPair();
		await dismissPasskeyPrompt();

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/");
		});

		const pairCall = fetchMock.mock.calls.find(
			([path]) => requestURL(path) === "/api/pair",
		);
		expect(pairCall).toBeDefined();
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
		clickPair();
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
		clickPair();
		await dismissPasskeyPrompt();

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/");
		});
	});

	it("does not post twice on a double submit", async () => {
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
		const button = screen.getByRole("button", {
			name: "Подключить устройство",
		});
		act(() => {
			fireEvent.click(button);
			fireEvent.click(button);
		});

		expect(
			fetchMock.mock.calls.filter(([path]) => requestURL(path) === "/api/pair"),
		).toHaveLength(1);

		resolvePair(jsonResponse({}));
		await dismissPasskeyPrompt();
		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/");
		});
	});

	it("renders without the authenticated shell", async () => {
		await renderPair();

		expect(
			screen.getByRole("heading", { name: "Подключение устройства" }),
		).toBeInTheDocument();
		expect(screen.queryByTestId("app-shell")).toBeNull();
		expect(screen.queryByRole("link", { name: "Обзор" })).toBeNull();
	});

	it("explains that the link has no pairing token", async () => {
		window.history.replaceState(null, "", "/pair");
		const fetchMock = vi.fn();
		vi.stubGlobal("fetch", fetchMock);

		await renderPair();
		clickPair();

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"В ссылке нет токена пейринга",
		);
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
		clickPair();

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Ссылка недействительна или истекла",
		);
		expect(router.state.location.pathname).toBe("/pair");
	});
});
