import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { ActiveRun, Run, Script } from "../../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
	stubFetch,
} from "../../../test/apiHarness";
import { FakeEventSource } from "../../../test/fakeEventSource";

const baseScript: Script = {
	id: 1,
	name: "Бэкап",
	description: "Ночной бэкап",
	kind: "path",
	path: "/home/ilya/scripts/backup.sh",
	inline: "",
	args: [],
	workdir: "",
	envFile: "",
	timeoutSec: 300,
	requireConfirm: false,
	dangerous: false,
	notify: false,
	group: "Бэкапы",
	enabled: true,
};

const runningLabelPattern = /Выполняется/;

const runningRun: Run = {
	id: 7,
	scriptId: 1,
	status: "running",
	exitCode: 0,
	startedAt: "2026-12-01T10:00:00Z",
	finishedAt: "0001-01-01T00:00:00Z",
	device: "Pixel",
	ip: "127.0.0.1",
};

function apiFetch(scripts: Script[], runStatus = 202): FetchHandler {
	return (url, init) => {
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel" });
		}
		if (url === "/api/scripts") {
			return jsonResponse(scripts);
		}
		if (url === "/api/scripts/1/run" && init?.method === "POST") {
			return jsonResponse({ runId: 7 }, runStatus);
		}
		if (url === "/api/runs/7") {
			return jsonResponse(runningRun);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};
}

beforeEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
});

afterEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("scripts list", () => {
	it("renders a script and opens its live run after Запустить", async () => {
		stubFetch(apiFetch([baseScript]));
		const router = await renderAt("/scripts");

		expect(
			await screen.findByRole("link", { name: "Бэкап" }),
		).toBeInTheDocument();
		expect(screen.getByText("файл")).toBeInTheDocument();
		expect(screen.getByText("Бэкапы")).toBeInTheDocument();
		expect(screen.getByText(baseScript.path)).toBeInTheDocument();

		fireEvent.click(screen.getByRole("button", { name: "Запустить" }));

		await waitFor(() => expect(router.state.location.pathname).toBe("/runs/7"));
	});

	it("does not POST until requireConfirm is confirmed", async () => {
		let posts = 0;
		const handler = apiFetch([{ ...baseScript, requireConfirm: true }]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				posts += 1;
			}
			return handler(url, init);
		});
		const router = await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));
		const dialog = await screen.findByRole("dialog");
		expect(within(dialog).getByText("Запустить «Бэкап»?")).toBeInTheDocument();
		expect(posts).toBe(0);

		fireEvent.click(within(dialog).getByRole("button", { name: "Запустить" }));

		await waitFor(() => expect(posts).toBe(1));
		await waitFor(() => expect(router.state.location.pathname).toBe("/runs/7"));
	});

	it("requires the exact name before a dangerous run", async () => {
		let posts = 0;
		const handler = apiFetch([{ ...baseScript, dangerous: true }]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				posts += 1;
			}
			return handler(url, init);
		});
		await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));
		const dialog = await screen.findByRole("dialog");
		const confirm = within(dialog).getByRole("button", {
			name: "Запустить",
		});
		expect(confirm).toBeDisabled();

		const input = within(dialog).getByLabelText("Введите имя «Бэкап»");
		fireEvent.change(input, { target: { value: "Бэкап " } });
		expect(confirm).toBeDisabled();

		fireEvent.change(input, { target: { value: "Бэкап" } });
		expect(confirm).toBeEnabled();

		fireEvent.click(confirm);
		await waitFor(() => expect(posts).toBe(1));
	});

	it("shows already_running when the script is busy", async () => {
		const handler = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				return jsonResponse(
					{ code: "already_running", message: "already running" },
					409,
				);
			}
			return handler(url, init);
		});
		const router = await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Скрипт уже выполняется",
		);
		expect(router.state.location.pathname).toBe("/scripts");
	});

	it("shows Выполняется for an active script and reverts when the run finishes", async () => {
		let activeRuns: ActiveRun[] = [];
		const handler = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/runs/active") {
				return jsonResponse(activeRuns);
			}
			return handler(url, init);
		});
		await renderAt("/scripts");

		await screen.findByRole("link", { name: "Бэкап" });
		// На экране два потребителя useLive (страница и кнопка) — поток один.
		expect(
			FakeEventSource.instances.filter(
				(source) => source.url === "/api/stream/events",
			),
		).toHaveLength(1);

		activeRuns = [
			{
				scriptId: 1,
				runId: 7,
				scriptName: "Бэкап",
				startedAt: "2026-12-01T10:00:00Z",
			},
		];
		act(() =>
			FakeEventSource.require("/api/stream/events").emit("run", {
				action: "started",
				runId: 7,
				scriptId: 1,
				scriptName: "Бэкап",
			}),
		);

		const activeLink = await screen.findByRole("link", {
			name: runningLabelPattern,
		});
		expect(activeLink).toHaveAttribute("href", "/runs/7");
		expect(activeLink).toHaveAttribute("title", "Открыть журнал запуска");
		expect(
			screen.queryByRole("link", { name: "Открыть лог" }),
		).not.toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: "Запустить" }),
		).not.toBeInTheDocument();

		activeRuns = [];
		act(() =>
			FakeEventSource.require("/api/stream/events").emit("run", {
				action: "finished",
				runId: 7,
				scriptId: 1,
				scriptName: "Бэкап",
				status: "success",
				exitCode: 0,
			}),
		);

		expect(
			await screen.findByRole("button", { name: "Запустить" }),
		).toBeInTheDocument();
	});

	it("opens the active run when 409 carries runId", async () => {
		const handler = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				return jsonResponse(
					{ code: "already_running", message: "already running", runId: 7 },
					409,
				);
			}
			return handler(url, init);
		});
		const router = await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));

		await waitFor(() => expect(router.state.location.pathname).toBe("/runs/7"));
	});
});
