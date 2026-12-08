import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { useVisible } from "./useVisible";

function setHidden(value: boolean) {
	Object.defineProperty(document, "hidden", {
		configurable: true,
		get: () => value,
	});
	Object.defineProperty(document, "visibilityState", {
		configurable: true,
		get: () => (value ? "hidden" : "visible"),
	});
}

afterEach(() => {
	Reflect.deleteProperty(document, "hidden");
	Reflect.deleteProperty(document, "visibilityState");
});

describe("useVisible", () => {
	it("видима по умолчанию, когда вкладка открыта", () => {
		setHidden(false);

		const { result } = renderHook(() => useVisible());

		expect(result.current).toBe(true);
	});

	it("переключается по visibilitychange", () => {
		setHidden(false);
		const { result } = renderHook(() => useVisible());
		expect(result.current).toBe(true);

		act(() => {
			setHidden(true);
			document.dispatchEvent(new Event("visibilitychange"));
		});
		expect(result.current).toBe(false);

		act(() => {
			setHidden(false);
			document.dispatchEvent(new Event("visibilitychange"));
		});
		expect(result.current).toBe(true);
	});

	it("отписывается при размонтировании", () => {
		setHidden(false);
		const { result, unmount } = renderHook(() => useVisible());

		unmount();

		act(() => {
			setHidden(true);
			document.dispatchEvent(new Event("visibilitychange"));
		});
		// Состояние отмонтированного хука не меняется и не падает.
		expect(result.current).toBe(true);
	});
});
