import {
	act,
	render,
	renderHook,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ActiveRun } from "../api/types";
import { jsonResponse, requestUrl, stubFetch } from "../test/apiHarness";
import { FakeEventSource } from "../test/fakeEventSource";
import { LiveProvider, useLive } from "./useLiveEvents";

const activeRun: ActiveRun = {
	scriptId: 1,
	runId: 7,
	scriptName: "Бэкап",
	startedAt: "2026-12-01T10:00:00Z",
};

function stubLiveApi(active: ActiveRun[] = []): ReturnType<typeof stubFetch> {
	return stubFetch((url) => {
		if (url === "/api/runs/active") {
			return jsonResponse(active);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function activeCalls(fetchMock: ReturnType<typeof stubFetch>): number {
	return fetchMock.mock.calls.filter(
		([input]) => requestUrl(input) === "/api/runs/active",
	).length;
}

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
});

afterEach(() => {
	FakeEventSource.reset();
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	resetHidden();
});

describe("useLive", () => {
	it("shares one EventSource between all consumers", async () => {
		stubLiveApi();

		function Consumer({ id }: { id: string }) {
			const live = useLive();
			return <span data-testid={id}>{live.versions.scripts}</span>;
		}

		render(
			<LiveProvider>
				<Consumer id="first" />
				<Consumer id="second" />
			</LiveProvider>,
		);

		await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
		expect(FakeEventSource.first().url).toBe("/api/stream/events");

		act(() =>
			FakeEventSource.first().emit("script_changed", {
				id: 1,
				action: "updated",
			}),
		);

		expect(screen.getByTestId("first")).toHaveTextContent("1");
		expect(screen.getByTestId("second")).toHaveTextContent("1");
	});

	it("bumps counters for named events and reloads active runs on run", async () => {
		const fetchMock = stubLiveApi([activeRun]);
		const { result } = renderHook(() => useLive(), { wrapper: LiveProvider });

		await waitFor(() => expect(activeCalls(fetchMock)).toBe(1));
		const source = FakeEventSource.first();

		act(() => source.emit("script_changed", { id: 1, action: "created" }));
		expect(result.current.versions.scripts).toBe(1);
		expect(result.current.versions.runs).toBe(0);

		act(() => source.emit("settings_changed", { metricsIntervalSec: 10 }));
		expect(result.current.versions.settings).toBe(1);

		act(() => source.emit("devices_changed", { action: "paired", id: 2 }));
		expect(result.current.versions.devices).toBe(1);

		act(() =>
			source.emit("run", {
				action: "started",
				runId: 7,
				scriptId: 1,
				scriptName: "Бэкап",
			}),
		);
		expect(result.current.versions.runs).toBe(1);
		expect(result.current.lastRunEvent).toEqual({
			action: "started",
			runId: 7,
			scriptId: 1,
			scriptName: "Бэкап",
		});

		await waitFor(() => expect(activeCalls(fetchMock)).toBe(2));
		expect(result.current.active).toEqual([activeRun]);
	});

	it("closes the stream on a hidden tab and refetches active once on return", async () => {
		const fetchMock = stubLiveApi([activeRun]);
		const { result } = renderHook(() => useLive(), { wrapper: LiveProvider });

		await waitFor(() => expect(activeCalls(fetchMock)).toBe(1));
		const first = FakeEventSource.first();

		vi.useFakeTimers();
		act(() => setHidden(true));
		act(() => {
			vi.advanceTimersByTime(10_000);
		});
		expect(first.closed).toBe(true);

		act(() => setHidden(false));
		expect(FakeEventSource.instances).toHaveLength(2);
		vi.useRealTimers();
		expect(FakeEventSource.instances[1]?.url).toBe("/api/stream/events");

		await waitFor(() => expect(activeCalls(fetchMock)).toBe(2));
		expect(result.current.active).toEqual([activeRun]);
	});
});
