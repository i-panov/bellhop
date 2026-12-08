import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { SensorsSnapshot } from "../api/types";
import { jsonResponse, requestUrl, stubFetch } from "../test/apiHarness";
import { useSensors } from "./useSensors";

const snapshot: SensorsSnapshot = {
	at: "2026-12-01T12:34:56Z",
	temperatures: [
		{
			series: "temp.coretemp.Package id 0",
			label: "Package id 0",
			value: 48.5,
		},
	],
	network: [{ iface: "eth0", rxBps: 2000, txBps: 2000 }],
	disks: [{ mount: "/", usedBytes: 22_560_768, totalBytes: 6_209_245_184 }],
	pings: [{ target: "1.1.1.1", rttMs: 12.5, ok: true }],
	smart: [{ device: "/dev/sda", tempC: 38, kind: "ssd" }],
	pi: { throttled: 0 },
};

let hidden = false;

function setHidden(value: boolean) {
	hidden = value;
	Object.defineProperty(document, "hidden", {
		configurable: true,
		get: () => hidden,
	});
	Object.defineProperty(document, "visibilityState", {
		configurable: true,
		get: () => (hidden ? "hidden" : "visible"),
	});
}

function setOnline(value: boolean) {
	Object.defineProperty(navigator, "onLine", {
		configurable: true,
		get: () => value,
	});
}

function resetDocument() {
	hidden = false;
	Reflect.deleteProperty(document, "hidden");
	Reflect.deleteProperty(document, "visibilityState");
	Reflect.deleteProperty(navigator, "onLine");
}

function sensorCalls(fetchMock: ReturnType<typeof stubFetch>): number {
	return fetchMock.mock.calls.filter(
		([input]) => requestUrl(input) === "/api/sensors",
	).length;
}

// settle прогоняет микрозадачи поддельными таймерами: запрос разрешается без
// реального ожидания, а состояние React успевает обновиться.
async function settle() {
	await act(async () => {
		await vi.advanceTimersByTimeAsync(0);
	});
}

describe("useSensors", () => {
	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
		resetDocument();
	});

	it("loads a snapshot on mount and polls every 10 seconds while visible", async () => {
		vi.useFakeTimers();
		const fetchMock = stubFetch(() => jsonResponse(snapshot));

		const { result } = renderHook(() => useSensors());
		await settle();

		expect(result.current.data).toEqual(snapshot);
		expect(result.current.error).toBeNull();
		expect(sensorCalls(fetchMock)).toBe(1);

		await act(async () => {
			await vi.advanceTimersByTimeAsync(10_000);
		});
		expect(sensorCalls(fetchMock)).toBe(2);

		await act(async () => {
			await vi.advanceTimersByTimeAsync(10_000);
		});
		expect(sensorCalls(fetchMock)).toBe(3);
	});

	it("does not fetch while the tab is hidden and resumes when it is visible", async () => {
		vi.useFakeTimers();
		setHidden(true);
		const fetchMock = stubFetch(() => jsonResponse(snapshot));

		const { result } = renderHook(() => useSensors());
		await settle();
		await act(async () => {
			await vi.advanceTimersByTimeAsync(20_000);
		});

		expect(fetchMock).not.toHaveBeenCalled();
		expect(result.current.data).toBeNull();

		setHidden(false);
		act(() => {
			document.dispatchEvent(new Event("visibilitychange"));
		});
		await settle();

		expect(result.current.data).toEqual(snapshot);
		expect(sensorCalls(fetchMock)).toBe(1);

		setHidden(true);
		act(() => {
			document.dispatchEvent(new Event("visibilitychange"));
		});
		await act(async () => {
			await vi.advanceTimersByTimeAsync(30_000);
		});
		expect(sensorCalls(fetchMock)).toBe(1);
	});

	it("does not poll while offline and catches up when the network returns", async () => {
		vi.useFakeTimers();
		setOnline(false);
		const fetchMock = stubFetch(() => jsonResponse(snapshot));

		const { result } = renderHook(() => useSensors());
		await settle();
		await act(async () => {
			await vi.advanceTimersByTimeAsync(20_000);
		});

		expect(fetchMock).not.toHaveBeenCalled();
		expect(result.current.data).toBeNull();

		setOnline(true);
		act(() => {
			window.dispatchEvent(new Event("online"));
		});
		await settle();

		expect(result.current.data).toEqual(snapshot);
		expect(sensorCalls(fetchMock)).toBe(1);
	});

	it("maps a disabled collector to the unavailable note and other failures to a message", async () => {
		vi.useFakeTimers();
		vi.stubGlobal(
			"fetch",
			vi
				.fn()
				.mockResolvedValue(
					jsonResponse(
						{ code: "sensors_unavailable", message: "sensors are disabled" },
						503,
					),
				),
		);

		const disabled = renderHook(() => useSensors());
		await settle();
		expect(disabled.result.current.error).toEqual({ kind: "unavailable" });
		expect(disabled.result.current.data).toBeNull();
		disabled.unmount();

		vi.unstubAllGlobals();
		fetchMockFailure();
		const failed = renderHook(() => useSensors());
		await settle();
		expect(failed.result.current.error).toEqual({
			kind: "message",
			message: "Что-то пошло не так, попробуйте позже",
		});
	});

	it("refresh requests a fresh snapshot immediately", async () => {
		vi.useFakeTimers();
		const fetchMock = stubFetch(() => jsonResponse(snapshot));

		const { result } = renderHook(() => useSensors());
		await settle();
		expect(sensorCalls(fetchMock)).toBe(1);

		act(() => result.current.refresh());
		await settle();
		expect(sensorCalls(fetchMock)).toBe(2);
	});
});

function fetchMockFailure() {
	vi.stubGlobal(
		"fetch",
		vi
			.fn()
			.mockResolvedValue(
				jsonResponse({ code: "internal", message: "boom" }, 500),
			),
	);
}
