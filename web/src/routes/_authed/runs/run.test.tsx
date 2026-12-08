import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { Run } from "../../../api/types";
import {
	jsonResponse,
	renderAt,
	requestUrl,
	stubFetch,
	textResponse,
} from "../../../test/apiHarness";
import { FakeEventSource } from "../../../test/fakeEventSource";

const exitCodePattern = /код 0/;

const runningRun: Run = {
	id: 7,
	scriptId: 3,
	status: "running",
	exitCode: 0,
	startedAt: "2026-12-01T10:00:00Z",
	finishedAt: "0001-01-01T00:00:00Z",
	device: "Pixel",
};

const finishedRun: Run = {
	...runningRun,
	status: "success",
	exitCode: 0,
	finishedAt: "2026-12-01T10:00:03Z",
};

let currentRun: Run;

beforeEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
	currentRun = runningRun;
});

afterEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("run page", () => {
	it("appends streamed lines, offers Стоп, and shows the done status", async () => {
		const fetchMock = stubFetch((url, init) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/runs/7" && init?.method !== "POST") {
				return jsonResponse(currentRun);
			}
			if (url.startsWith("/api/runs/7/log")) {
				return textResponse("alpha\nbeta\n");
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/runs/7");

		expect(
			await screen.findByRole("button", { name: "Стоп" }),
		).toBeInTheDocument();
		expect(screen.getByText("Pixel")).toBeInTheDocument();
		await waitFor(() =>
			expect(FakeEventSource.require("/api/stream/runs/7")).toBeDefined(),
		);

		act(() =>
			FakeEventSource.require("/api/stream/runs/7").emit("line", {
				line: "one",
			}),
		);
		act(() =>
			FakeEventSource.require("/api/stream/runs/7").emit("line", {
				line: "two",
			}),
		);

		const log = screen.getByTestId("run-log");
		expect(log).toHaveTextContent("one");
		expect(log).toHaveTextContent("two");

		currentRun = finishedRun;
		act(() =>
			FakeEventSource.require("/api/stream/runs/7").emit("done", {
				status: "success",
				exitCode: 0,
			}),
		);

		expect(await screen.findByText("Успешно")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Стоп" })).toBeNull();
		expect(screen.getByText(exitCodePattern)).toBeInTheDocument();
		expect(fetchMock).toHaveBeenCalled();
	});

	it("refetches meta when a run event for this id arrives without its own stream", async () => {
		currentRun = finishedRun;
		const fetchMock = stubFetch((url, init) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/runs/7" && init?.method !== "POST") {
				return jsonResponse(currentRun);
			}
			if (url.startsWith("/api/runs/7/log")) {
				return textResponse("alpha\n");
			}
			if (url === "/api/runs/active") {
				return jsonResponse([]);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/runs/7");

		await screen.findByText("Успешно");
		const metaCalls = () =>
			fetchMock.mock.calls.filter(
				([input, init]) =>
					requestUrl(input) === "/api/runs/7" && init?.method !== "POST",
			).length;
		const before = metaCalls();

		act(() =>
			FakeEventSource.require("/api/stream/events").emit("run", {
				action: "finished",
				runId: 7,
				scriptId: 3,
				scriptName: "Бэкап",
				status: "success",
				exitCode: 0,
			}),
		);

		await waitFor(() => expect(metaCalls()).toBe(before + 1));
	});

	it("shows a back link for an invalid run id", async () => {
		stubFetch((url) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/runs/abc");

		expect(await screen.findByText("Запуск не найден.")).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "← Все скрипты" })).toHaveAttribute(
			"href",
			"/scripts",
		);
	});

	it("cancels a running script", async () => {
		let canceled = false;
		stubFetch((url, init) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/runs/7/cancel" && init?.method === "POST") {
				canceled = true;
				return new Response(null, { status: 204 });
			}
			if (url === "/api/runs/7") {
				return jsonResponse(currentRun);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/runs/7");

		fireEvent.click(await screen.findByRole("button", { name: "Стоп" }));

		await waitFor(() => expect(canceled).toBe(true));
	});
});
