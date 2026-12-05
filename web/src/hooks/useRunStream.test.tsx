import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Run } from "../api/types";
import {
	jsonResponse,
	requestUrl,
	stubFetch,
	textResponse,
} from "../test/apiHarness";
import { FakeEventSource } from "../test/fakeEventSource";
import { useRunStream } from "./useRunStream";

const runningRun: Run = {
	id: 7,
	scriptId: 3,
	status: "running",
	exitCode: 0,
	startedAt: "2026-12-01T10:00:00Z",
	finishedAt: "0001-01-01T00:00:00Z",
	device: "Pixel",
	ip: "127.0.0.1",
};

const finishedRun: Run = {
	...runningRun,
	status: "success",
	exitCode: 0,
	finishedAt: "2026-12-01T10:00:03Z",
};

let currentRun: Run;
let tailText: string | null;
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
	document.dispatchEvent(new Event("visibilitychange"));
}

function resetHidden() {
	hidden = false;
	Reflect.deleteProperty(document, "hidden");
	Reflect.deleteProperty(document, "visibilityState");
}

beforeEach(() => {
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
	currentRun = runningRun;
	tailText = null;
});

afterEach(() => {
	FakeEventSource.reset();
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	resetHidden();
});

function stubRunApi() {
	return stubFetch((url) => {
		if (url === "/api/runs/7") {
			return jsonResponse(currentRun);
		}
		if (url.startsWith("/api/runs/7/log")) {
			if (tailText === null) {
				return jsonResponse({ code: "no_log", message: "no log" }, 404);
			}
			return textResponse(tailText);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function countLogCalls(fetchMock: ReturnType<typeof stubRunApi>): number {
	return fetchMock.mock.calls.filter(([input]) =>
		requestUrl(input).startsWith("/api/runs/7/log"),
	).length;
}

describe("useRunStream", () => {
	it("refetches on reconnect and finishes when the run is done", async () => {
		const fetchMock = stubRunApi();
		const { result } = renderHook(() => useRunStream(7));

		await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));

		act(() => FakeEventSource.first().emit("line", { line: "first" }));
		expect(result.current.lines).toEqual(["first"]);

		act(() => {
			window.dispatchEvent(new Event("offline"));
		});
		currentRun = finishedRun;
		tailText = "alpha\nbeta\n";
		act(() => {
			window.dispatchEvent(new Event("online"));
		});

		await waitFor(() =>
			expect(result.current.done).toEqual({ status: "success", exitCode: 0 }),
		);
		expect(result.current.lines).toEqual(["alpha", "beta"]);

		// Завершённый запуск закрывает поток: backend больше не реплеит tail+done.
		await waitFor(() =>
			expect(FakeEventSource.instances.at(-1)?.closed).toBe(true),
		);

		const logCall = fetchMock.mock.calls.find(([input]) =>
			requestUrl(input).startsWith("/api/runs/7/log"),
		);
		expect(logCall).toBeDefined();
		const headers = new Headers(logCall?.[1]?.headers);
		expect(headers.get("Accept")).toBe("text/plain");
	});

	it("does not reopen the stream or duplicate lines after done", async () => {
		stubRunApi();
		const { result } = renderHook(() => useRunStream(7));

		await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
		act(() => {
			FakeEventSource.first().emit("line", { line: "alpha" });
			FakeEventSource.first().emit("line", { line: "beta" });
			FakeEventSource.first().emit("done", {
				status: "success",
				exitCode: 0,
			});
		});

		await waitFor(() =>
			expect(result.current.done).toEqual({ status: "success", exitCode: 0 }),
		);
		expect(result.current.lines).toEqual(["alpha", "beta"]);
		await waitFor(() =>
			expect(FakeEventSource.instances[0]?.closed).toBe(true),
		);

		act(() => {
			window.dispatchEvent(new Event("offline"));
		});
		act(() => {
			window.dispatchEvent(new Event("online"));
		});

		expect(FakeEventSource.instances).toHaveLength(1);
		expect(result.current.lines).toEqual(["alpha", "beta"]);
	});

	it("replaces the buffer with the tail once on reconnect, then appends", async () => {
		const fetchMock = stubRunApi();
		const { result } = renderHook(() => useRunStream(7));

		await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
		act(() => FakeEventSource.first().emit("line", { line: "one" }));
		expect(result.current.lines).toEqual(["one"]);
		const logCallsBefore = countLogCalls(fetchMock);

		act(() => {
			window.dispatchEvent(new Event("offline"));
		});
		tailText = "alpha\nbeta\n";
		act(() => {
			window.dispatchEvent(new Event("online"));
		});

		await waitFor(() =>
			expect(result.current.lines).toEqual(["alpha", "beta"]),
		);
		expect(countLogCalls(fetchMock) - logCallsBefore).toBe(1);

		act(() =>
			FakeEventSource.instances.at(-1)?.emit("line", { line: "gamma" }),
		);
		expect(result.current.lines).toEqual(["alpha", "beta", "gamma"]);
	});

	it("refetches the tail after the tab becomes visible again", async () => {
		const fetchMock = stubRunApi();
		const { result } = renderHook(() => useRunStream(7));

		await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
		act(() => FakeEventSource.first().emit("line", { line: "one" }));

		vi.useFakeTimers();
		act(() => setHidden(true));
		act(() => {
			vi.advanceTimersByTime(10_000);
		});
		expect(FakeEventSource.first().closed).toBe(true);
		const logCallsBefore = countLogCalls(fetchMock);

		tailText = "alpha\nbeta\n";
		vi.useRealTimers();
		act(() => setHidden(false));

		await waitFor(() =>
			expect(result.current.lines).toEqual(["alpha", "beta"]),
		);
		expect(countLogCalls(fetchMock) - logCallsBefore).toBe(1);
	});

	it("keeps the last 1500 lines once the log exceeds 2000", async () => {
		stubRunApi();
		const { result } = renderHook(() => useRunStream(7));

		await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));

		act(() => {
			for (let index = 0; index < 2001; index += 1) {
				FakeEventSource.first().emit("line", { line: `line-${index}` });
			}
		});

		expect(result.current.lines).toHaveLength(1500);
		expect(result.current.lines[0]).toBe("line-501");
		expect(result.current.lines[1499]).toBe("line-2000");
	});
});
