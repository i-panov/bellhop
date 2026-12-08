import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { createAppRouter } from "../router";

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

	it("redirects to /pair with the current href on 401", async () => {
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
	});
});
