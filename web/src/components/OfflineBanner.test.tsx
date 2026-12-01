import { act, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { OfflineBanner } from "./OfflineBanner";

function setOnline(value: boolean): void {
	Object.defineProperty(navigator, "onLine", {
		value,
		configurable: true,
	});
}

describe("OfflineBanner", () => {
	afterEach(() => {
		setOnline(true);
	});

	it("appears on the offline event and disappears on online", () => {
		setOnline(true);
		render(<OfflineBanner />);
		expect(screen.queryByRole("status")).not.toBeInTheDocument();

		setOnline(false);
		act(() => {
			window.dispatchEvent(new Event("offline"));
		});
		expect(screen.getByRole("status")).toHaveTextContent("Нет сети");

		setOnline(true);
		act(() => {
			window.dispatchEvent(new Event("online"));
		});
		expect(screen.queryByRole("status")).not.toBeInTheDocument();
	});
});
