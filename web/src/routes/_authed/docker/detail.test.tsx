import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { Container } from "../../../api/types";
import {
	jsonResponse,
	renderAt,
	stubFetch,
	textResponse,
} from "../../../test/apiHarness";
import { FakeEventSource } from "../../../test/fakeEventSource";

const containerId = "c".repeat(64);

const container: Container = {
	id: containerId,
	name: "nginx",
	image: "nginx:1.27",
	state: "running",
	health: "healthy",
	project: "shop",
	cpu: 3.5,
	memUsed: 32 * 1024 * 1024,
	memMax: 256 * 1024 * 1024,
	ports: ["8080:80/tcp"],
	createdAt: "2026-11-30T10:00:00Z",
};

let scrollIntoView: ReturnType<typeof vi.fn>;

beforeEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
	scrollIntoView = vi.fn();
	Object.defineProperty(Element.prototype, "scrollIntoView", {
		configurable: true,
		writable: true,
		value: scrollIntoView,
	});
});

afterEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	delete (Element.prototype as unknown as { scrollIntoView?: unknown })
		.scrollIntoView;
});

function logsUrl(): string {
	return `/api/docker/containers/${containerId}/logs?tail=200`;
}

function logsStreamUrl(): string {
	return `/api/stream/docker/${containerId}/logs`;
}

describe("docker container page", () => {
	it("renders the initial tail and appends SSE lines", async () => {
		stubFetch((url) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				return jsonResponse([container]);
			}
			if (url === logsUrl()) {
				return textResponse("boot\nready\n");
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt(`/docker/${containerId}`);

		expect(
			await screen.findByRole("heading", { name: "nginx" }),
		).toBeInTheDocument();
		expect(screen.getByText("running")).toBeInTheDocument();

		const log = screen.getByTestId("container-log");
		await waitFor(() => expect(log).toHaveTextContent("boot"));
		expect(log).toHaveTextContent("ready");

		await waitFor(() =>
			expect(FakeEventSource.require(logsStreamUrl())).toBeDefined(),
		);
		act(() =>
			FakeEventSource.require(logsStreamUrl()).emit("line", {
				line: "live-one",
			}),
		);

		expect(log).toHaveTextContent("live-one");
	});

	it("stops autoscrolling when Следовать is turned off", async () => {
		stubFetch((url) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				return jsonResponse([container]);
			}
			if (url === logsUrl()) {
				return textResponse("boot\nready\n");
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt(`/docker/${containerId}`);

		await waitFor(() =>
			expect(FakeEventSource.require(logsStreamUrl())).toBeDefined(),
		);
		await waitFor(() => expect(scrollIntoView).toHaveBeenCalled());

		const follow = screen.getByRole("button", { name: "Следовать" });
		expect(follow).toHaveAttribute("aria-pressed", "true");
		fireEvent.click(follow);
		expect(follow).toHaveAttribute("aria-pressed", "false");

		scrollIntoView.mockClear();
		act(() =>
			FakeEventSource.require(logsStreamUrl()).emit("line", {
				line: "after-off",
			}),
		);

		// Строка дописана, но экран за ней не прокручивается.
		expect(screen.getByTestId("container-log")).toHaveTextContent("after-off");
		expect(scrollIntoView).not.toHaveBeenCalled();
	});

	it("POSTs stop after confirmation", async () => {
		const posts: string[] = [];
		stubFetch((url, init) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				return jsonResponse([container]);
			}
			if (url === logsUrl()) {
				return textResponse("boot\n");
			}
			if (url === `/api/docker/containers/${containerId}/stop`) {
				posts.push(url);
				return new Response(null, { status: 204 });
			}
			if (init?.method === "POST") {
				return jsonResponse({ code: "not_found", message: "not found" }, 404);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt(`/docker/${containerId}`);

		fireEvent.click(await screen.findByRole("button", { name: "Стоп" }));
		const dialog = await screen.findByRole("dialog");
		expect(posts).toHaveLength(0);

		fireEvent.click(within(dialog).getByRole("button", { name: "Остановить" }));

		await waitFor(() =>
			expect(posts).toEqual([`/api/docker/containers/${containerId}/stop`]),
		);
	});
});
