import { createMemoryHistory } from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { createAppRouter } from "./router";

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
});
