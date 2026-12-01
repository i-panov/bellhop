import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { render } from "@testing-library/react";
import { vi } from "vitest";

import { createAppRouter } from "../router";

export function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

export function textResponse(body: string, status = 200): Response {
	return new Response(body, {
		status,
		headers: { "Content-Type": "text/plain; charset=utf-8" },
	});
}

export type FetchHandler = (
	url: string,
	init?: RequestInit,
) => Response | Promise<Response>;

export function requestUrl(input: RequestInfo | URL): string {
	if (typeof input === "string") {
		return input;
	}
	return input instanceof URL ? input.href : input.url;
}

export function requestBody(init?: RequestInit): unknown {
	if (typeof init?.body !== "string") {
		return;
	}
	return JSON.parse(init.body);
}

// stubFetch подменяет глобальный fetch обработчиком по URL и методу.
export function stubFetch(handler: FetchHandler) {
	const mock = vi.fn((input: RequestInfo | URL, init?: RequestInit) =>
		handler(requestUrl(input), init),
	);
	vi.stubGlobal("fetch", mock);
	return mock;
}

// renderAt поднимает настоящее дерево маршрутов с memory-history.
export async function renderAt(path: string) {
	const router = createAppRouter(
		createMemoryHistory({ initialEntries: [path] }),
	);
	await router.load();
	render(<RouterProvider router={router} />);
	return router;
}
