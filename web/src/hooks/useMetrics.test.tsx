import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Point, Snapshot } from "../api/types";
import { FakeEventSource } from "../test/fakeEventSource";
import { useMetrics } from "./useMetrics";

function firstSource(): FakeEventSource {
	return FakeEventSource.first();
}

function jsonResponse(body: unknown) {
	return new Response(JSON.stringify(body), {
		status: 200,
		headers: { "Content-Type": "application/json" },
	});
}

function requestURL(input: RequestInfo | URL): string {
	if (typeof input === "string") {
		return input;
	}
	return input instanceof URL ? input.href : input.url;
}

const point1h: Point = {
	at: "2026-12-01T10:00:00Z",
	cpu: 10,
	memUsed: 1,
	memTotal: 2,
	tempC: 40,
	diskUsed: 3,
	diskTotal: 4,
	load1: 0.5,
};

const point24h: Point = {
	...point1h,
	at: "2026-12-01T09:00:00Z",
	cpu: 20,
};

const snapshot: Snapshot = {
	at: point1h.at,
	cpu: point1h.cpu,
	load1: 0.5,
	load5: 0.4,
	load15: 0.3,
	memTotal: 2,
	memUsed: 1,
	swapTotal: 0,
	swapUsed: 0,
	tempC: 40,
	diskUsed: 3,
	diskTotal: 4,
	uptimeSec: 100,
};

const live: Snapshot = { ...snapshot, at: "2026-12-01T10:00:10Z", cpu: 55 };
const live24h: Snapshot = { ...snapshot, at: "2026-12-01T10:00:20Z", cpu: 66 };

function historyUrl(range: string): string {
	return `/api/metrics/history?range=${range}`;
}

function metricsFetchMock() {
	return vi.fn((input: RequestInfo | URL) => {
		const url = requestURL(input);
		if (url === historyUrl("1h")) {
			return Promise.resolve(jsonResponse([point1h]));
		}
		if (url === historyUrl("24h")) {
			return Promise.resolve(jsonResponse([point24h]));
		}
		if (url === "/api/metrics/now") {
			return Promise.resolve(jsonResponse(snapshot));
		}
		return Promise.reject(new Error(`unexpected request ${url}`));
	});
}

let hidden = false;

function setHiddenValue(value: boolean) {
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

function toggledHidden(value: boolean) {
	setHiddenValue(value);
	document.dispatchEvent(new Event("visibilitychange"));
}

function resetHidden() {
	hidden = false;
	Reflect.deleteProperty(document, "hidden");
	Reflect.deleteProperty(document, "visibilityState");
}

describe("useMetrics", () => {
	afterEach(() => {
		FakeEventSource.reset();
		vi.useRealTimers();
		vi.unstubAllGlobals();
		resetHidden();
	});

	it("loads history and the latest snapshot and refetches on range change", async () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const fetchMock = metricsFetchMock();
		vi.stubGlobal("fetch", fetchMock);

		const { result } = renderHook(() => useMetrics());

		await waitFor(() => expect(result.current.series).toEqual([point1h]));
		expect(result.current.latest).toEqual(snapshot);
		expect(result.current.range).toBe("1h");

		act(() => result.current.setRange("24h"));
		await waitFor(() => expect(result.current.series).toEqual([point24h]));
		expect(result.current.latest).toEqual(snapshot);

		const historyCalls = fetchMock.mock.calls
			.map(([input]) => requestURL(input))
			.filter((url) => url.startsWith("/api/metrics/history"));
		expect(historyCalls).toEqual([historyUrl("1h"), historyUrl("24h")]);
	});

	it("updates latest over SSE and appends live points only for the 1h range", async () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		vi.stubGlobal("fetch", metricsFetchMock());

		const { result } = renderHook(() => useMetrics());
		await waitFor(() => expect(result.current.series).toEqual([point1h]));

		const source = firstSource();
		expect(source.url).toBe("/api/stream/metrics");

		act(() => source.emit("metrics", live));
		await waitFor(() => expect(result.current.latest).toEqual(live));
		expect(result.current.series).toHaveLength(2);
		expect(result.current.series.at(-1)).toMatchObject({
			at: live.at,
			cpu: 55,
		});

		act(() => result.current.setRange("24h"));
		await waitFor(() => expect(result.current.series).toEqual([point24h]));

		act(() => source.emit("metrics", live24h));
		await waitFor(() => expect(result.current.latest).toEqual(live24h));
		expect(result.current.series).toEqual([point24h]);
	});

	it("catches up through refetch on return to 1h and resumes live appends", async () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		// История 1h «догоняет» сервер: включает замер, пришедший по SSE, пока
		// был выбран другой диапазон.
		const livePoint: Point = { ...point1h, at: live.at, cpu: live.cpu };
		let persisted = false;
		const fetchMock = vi.fn((input: RequestInfo | URL) => {
			const url = requestURL(input);
			if (url === historyUrl("1h")) {
				return Promise.resolve(
					jsonResponse(persisted ? [point1h, livePoint] : [point1h]),
				);
			}
			if (url === historyUrl("24h")) {
				return Promise.resolve(jsonResponse([point24h]));
			}
			if (url === "/api/metrics/now") {
				return Promise.resolve(jsonResponse(snapshot));
			}
			return Promise.reject(new Error(`unexpected request ${url}`));
		});
		vi.stubGlobal("fetch", fetchMock);

		const { result } = renderHook(() => useMetrics());
		await waitFor(() => expect(result.current.series).toEqual([point1h]));

		act(() => result.current.setRange("24h"));
		await waitFor(() => expect(result.current.series).toEqual([point24h]));

		// Живой замер обновляет latest, но ряд чужого диапазона не трогает.
		act(() => firstSource().emit("metrics", live));
		await waitFor(() => expect(result.current.latest).toEqual(live));
		expect(result.current.series).toEqual([point24h]);

		// Сервер сохранил замер: возврат к 1h догоняет окно через refetch.
		persisted = true;
		act(() => result.current.setRange("1h"));
		await waitFor(() =>
			expect(result.current.series).toEqual([point1h, livePoint]),
		);
		const historyCalls = fetchMock.mock.calls
			.map(([input]) => requestURL(input))
			.filter((url) => url.startsWith("/api/metrics/history"));
		expect(historyCalls).toEqual([
			historyUrl("1h"),
			historyUrl("24h"),
			historyUrl("1h"),
		]);

		// Фильтрация снова включена с актуальным диапазоном: новые живые точки
		// дописываются, а не отбрасываются по устаревшему замыканию.
		act(() => firstSource().emit("metrics", live24h));
		await waitFor(() => expect(result.current.latest).toEqual(live24h));
		expect(result.current.series.at(-1)).toMatchObject({ at: live24h.at });
	});

	it("fetches nothing and opens no stream while the page is hidden", async () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const fetchMock = metricsFetchMock();
		vi.stubGlobal("fetch", fetchMock);
		setHiddenValue(true);

		const { result } = renderHook(() => useMetrics());
		await act(async () => {
			await Promise.resolve();
		});

		expect(fetchMock).not.toHaveBeenCalled();
		expect(FakeEventSource.instances).toHaveLength(0);
		expect(result.current.series).toEqual([]);

		act(() => toggledHidden(false));
		await waitFor(() => expect(result.current.series).toEqual([point1h]));
		expect(FakeEventSource.instances).toHaveLength(1);
	});

	it("stops fetching once the hidden debounce closes the stream", async () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const fetchMock = metricsFetchMock();
		vi.stubGlobal("fetch", fetchMock);

		const { result } = renderHook(() => useMetrics());
		await waitFor(() => expect(result.current.series).toEqual([point1h]));
		const callsBefore = fetchMock.mock.calls.length;

		vi.useFakeTimers();
		act(() => toggledHidden(true));
		act(() => {
			vi.advanceTimersByTime(10_000);
		});

		expect(firstSource().closed).toBe(true);
		expect(fetchMock.mock.calls).toHaveLength(callsBefore);
	});
});
