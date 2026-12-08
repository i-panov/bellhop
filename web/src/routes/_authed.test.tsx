import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { createAppRouter } from "../router";

// Перехватываем аргументы redirect(), чтобы проверить, что _authed не
// передаёт хэш (с токеном пейринга) в query-параметр redirect.
const { capturedRedirectSearches } = vi.hoisted(() => ({
	capturedRedirectSearches: [] as Array<unknown>,
}));

vi.mock("@tanstack/react-router", async (importOriginal) => {
	const actual =
		await importOriginal<typeof import("@tanstack/react-router")>();
	return {
		...actual,
		redirect: (opts: Parameters<typeof actual.redirect>[0]) => {
			capturedRedirectSearches.push(opts.search);
			return actual.redirect(opts);
		},
	};
});

function jsonResponse(body: unknown, status = 200) {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function routerAt(path: string) {
	return createAppRouter(createMemoryHistory({ initialEntries: [path] }));
}

describe("authed layout", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	it("redirects to /login with the redirect path on 401", async () => {
		vi.stubGlobal(
			"fetch",
			vi
				.fn()
				.mockResolvedValue(
					jsonResponse({ code: "unauthorized", message: "No session" }, 401),
				),
		);

		const router = routerAt("/");
		await router.load();

		expect(router.state.location.pathname).toBe("/login");
		expect(router.state.location.search).toEqual({ redirect: "/" });
	});

	it("does not leak the pair token from the hash into the redirect param", async () => {
		vi.stubGlobal(
			"fetch",
			vi
				.fn()
				.mockResolvedValue(
					jsonResponse({ code: "unauthorized", message: "No session" }, 401),
				),
		);
		capturedRedirectSearches.length = 0;

		const router = routerAt("/?a=1#t=secret-token");
		await router.load();

		// _authed передаёт в redirect() путь + query без хэша с токеном.
		expect(capturedRedirectSearches).toEqual([{ redirect: "/?a=1" }]);
		// И в итоговом URL токена нет нигде.
		expect(router.state.location.pathname).toBe("/login");
		expect(router.state.location.hash).toBe("");
		expect(router.state.location.href).not.toContain("secret-token");
	});

	it("shows the retry UI on a server error instead of logging out", async () => {
		vi.spyOn(console, "error").mockImplementation(() => undefined);
		vi.spyOn(console, "warn").mockImplementation(() => undefined);
		vi.stubGlobal(
			"fetch",
			vi
				.fn()
				.mockResolvedValue(
					jsonResponse({ code: "internal", message: "boom" }, 500),
				),
		);

		const router = routerAt("/");
		render(<RouterProvider router={router} />);

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Что-то пошло не так, попробуйте позже",
		);
		expect(
			screen.getByRole("button", { name: "Повторить" }),
		).toBeInTheDocument();
		expect(router.state.location.pathname).toBe("/");
	});

	it("shows the retry UI on a network failure", async () => {
		vi.spyOn(console, "error").mockImplementation(() => undefined);
		vi.spyOn(console, "warn").mockImplementation(() => undefined);
		vi.stubGlobal(
			"fetch",
			vi.fn().mockRejectedValue(new TypeError("network down")),
		);

		const router = routerAt("/");
		render(<RouterProvider router={router} />);

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Не удалось выполнить запрос",
		);
		expect(router.state.location.pathname).toBe("/");
	});

	it("renders the shell with navigation on an authed page", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn().mockResolvedValue(jsonResponse({ deviceName: "Pixel" })),
		);

		const router = routerAt("/");
		await router.load();
		render(<RouterProvider router={router} />);

		expect(await screen.findByTestId("app-shell")).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "Обзор" })).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "Настройки" })).toBeInTheDocument();
		// Активный пункт навигации виден и скринридеру.
		expect(screen.getByRole("link", { name: "Обзор" })).toHaveAttribute(
			"aria-current",
			"page",
		);
		expect(screen.getByRole("link", { name: "Настройки" })).not.toHaveAttribute(
			"aria-current",
		);
	});
});
