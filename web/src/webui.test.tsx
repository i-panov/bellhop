import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "./api/session";
import { createAppRouter } from "./router";

function jsonResponse(body: unknown, status = 200) {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function unauthorizedFetch() {
	return vi
		.fn()
		.mockResolvedValue(
			jsonResponse({ code: "unauthorized", message: "No session" }, 401),
		);
}

beforeEach(() => {
	invalidateSession();
});

afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("createAppRouter", () => {
	it("resolves the initial location from the provided history", () => {
		const router = createAppRouter(
			createMemoryHistory({ initialEntries: ["/"] }),
		);

		expect(router.state.location.pathname).toBe("/");
	});

	it("mounts into jsdom with jest-dom matchers wired", () => {
		render(<div data-testid="app-root" />);

		expect(screen.getByTestId("app-root")).toBeInTheDocument();
	});

	it("sends an unauthenticated / to /login with the redirect path", async () => {
		vi.stubGlobal("fetch", unauthorizedFetch());

		const router = createAppRouter(
			createMemoryHistory({ initialEntries: ["/"] }),
		);
		await router.load();

		expect(router.state.location.pathname).toBe("/login");
		expect(router.state.location.search).toEqual({ redirect: "/" });
	});

	it("keeps a live session on /login: the route has no dashboard guard", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn().mockResolvedValue(jsonResponse({ deviceName: "Pixel" })),
		);

		const router = createAppRouter(
			createMemoryHistory({ initialEntries: ["/login"] }),
		);
		await router.load();

		// Guard-логика живёт только в _authed.beforeLoad (401 → /login) и в
		// unauthorized-хендлере router.tsx: у /login нет beforeLoad, который
		// уводил бы залогиненного пользователя на дашборд. Тест фиксирует
		// фактическое поведение: живой сессии хватает, чтобы остаться на
		// экране входа и при желании перепривязать passkey.
		expect(router.state.location.pathname).toBe("/login");

		render(<RouterProvider router={router} />);
		expect(
			await screen.findByRole("heading", { name: "Вход в панель" }),
		).toBeInTheDocument();
	});
});
