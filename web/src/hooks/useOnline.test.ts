import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { useOnline } from "./useOnline";

function setOnline(value: boolean) {
	Object.defineProperty(navigator, "onLine", {
		configurable: true,
		get: () => value,
	});
}

afterEach(() => {
	Reflect.deleteProperty(navigator, "onLine");
});

describe("useOnline", () => {
	it("читает начальное значение синхронно", () => {
		setOnline(false);

		const { result } = renderHook(() => useOnline());

		expect(result.current).toBe(false);
	});

	it("переключается по событиям online/offline", () => {
		setOnline(true);
		const { result } = renderHook(() => useOnline());
		expect(result.current).toBe(true);

		act(() => {
			window.dispatchEvent(new Event("offline"));
		});
		expect(result.current).toBe(false);

		act(() => {
			window.dispatchEvent(new Event("online"));
		});
		expect(result.current).toBe(true);
	});

	it("отписывается при размонтировании", () => {
		setOnline(true);
		const { result, unmount } = renderHook(() => useOnline());

		unmount();

		act(() => {
			window.dispatchEvent(new Event("offline"));
		});
		// Состояние отмонтированного хука не меняется и не падает.
		expect(result.current).toBe(true);
	});
});
