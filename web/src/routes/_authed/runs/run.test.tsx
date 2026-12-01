import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { Run } from "../../../api/types";
import {
	jsonResponse,
	renderAt,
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
	ip: "127.0.0.1",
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
			if (url === "/api/runs/7/log") {
				return textResponse("alpha\nbeta\n");
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/runs/7");

		expect(
			await screen.findByRole("button", { name: "Стоп" }),
		).toBeInTheDocument();
		expect(screen.getByText("Pixel · 127.0.0.1")).toBeInTheDocument();
		await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));

		act(() => FakeEventSource.first().emit("line", { line: "one" }));
		act(() => FakeEventSource.first().emit("line", { line: "two" }));

		const log = screen.getByTestId("run-log");
		expect(log).toHaveTextContent("one");
		expect(log).toHaveTextContent("two");

		currentRun = finishedRun;
		act(() =>
			FakeEventSource.first().emit("done", { status: "success", exitCode: 0 }),
		);

		expect(await screen.findByText("Успешно")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Стоп" })).toBeNull();
		expect(screen.getByText(exitCodePattern)).toBeInTheDocument();
		expect(fetchMock).toHaveBeenCalled();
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
