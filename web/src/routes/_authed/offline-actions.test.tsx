import { act, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../api/session";
import type { Container, Run, Script } from "../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
	stubFetch,
} from "../../test/apiHarness";
import { FakeEventSource } from "../../test/fakeEventSource";

const script: Script = {
	id: 1,
	name: "Бэкап",
	description: "",
	kind: "path",
	path: "/srv/backup.sh",
	inline: "",
	args: [],
	workdir: "",
	envFile: "",
	timeoutSec: 300,
	requireConfirm: false,
	dangerous: false,
	notify: false,
	group: "",
	enabled: true,
};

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

const nginx: Container = {
	id: "a".repeat(64),
	name: "nginx",
	image: "nginx:1.27",
	state: "running",
	health: "healthy",
	project: "shop",
	cpu: 12.5,
	memUsed: 50 * 1024 * 1024,
	memMax: 512 * 1024 * 1024,
	ports: ["8080:80/tcp"],
	createdAt: "2026-11-30T10:00:00Z",
};

const worker: Container = {
	id: "b".repeat(64),
	name: "worker",
	image: "shop/worker:latest",
	state: "exited",
	health: "",
	project: "shop",
	cpu: 0,
	memUsed: 0,
	memMax: 0,
	ports: [],
	createdAt: "2026-11-30T11:00:00Z",
};

function setOnline(value: boolean) {
	Object.defineProperty(navigator, "onLine", {
		configurable: true,
		get: () => value,
	});
	window.dispatchEvent(new Event(value ? "online" : "offline"));
}

function containerCard(name: string): HTMLElement {
	const node = screen.getByText(name).closest("li");
	if (node === null) {
		throw new Error(`container card ${name} not found`);
	}
	return node;
}

function apiHandler(): FetchHandler {
	return (url) => {
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel", deviceId: 1 });
		}
		if (url === "/api/scripts") {
			return jsonResponse([script]);
		}
		if (url === "/api/runs/active") {
			return jsonResponse([]);
		}
		if (url.startsWith("/api/runs?script_id=")) {
			return jsonResponse([]);
		}
		if (url === "/api/runs/7") {
			return jsonResponse(runningRun);
		}
		if (url.startsWith("/api/runs/7/log")) {
			return jsonResponse({ code: "no_log", message: "no log" }, 404);
		}
		if (url === "/api/docker/containers") {
			return jsonResponse([nginx, worker]);
		}
		if (url === "/api/devices") {
			return jsonResponse([
				{ id: 1, name: "Pixel", lastSeen: "2026-12-01T10:00:00Z", self: true },
			]);
		}
		if (url === "/api/health") {
			return jsonResponse({ status: "ok", version: "1.4.2" });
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
	Reflect.deleteProperty(navigator, "onLine");
});

describe("offline action blocking", () => {
	it("disables script run/delete offline and enables them again online", async () => {
		setOnline(false);
		stubFetch(apiHandler());
		await renderAt("/scripts");

		const run = await screen.findByRole("button", { name: "Запустить" });
		const remove = screen.getByRole("button", { name: "Удалить" });
		expect(run).toBeDisabled();
		expect(run).toHaveAttribute("title", "Нет сети");
		expect(run).toHaveAttribute("aria-disabled", "true");
		expect(remove).toBeDisabled();

		act(() => setOnline(true));

		await waitFor(() => expect(run).toBeEnabled());
		expect(remove).toBeEnabled();
		expect(run).not.toHaveAttribute("aria-disabled", "true");
	});

	it("disables script form save offline", async () => {
		setOnline(false);
		stubFetch(apiHandler());
		await renderAt("/scripts/1");

		const save = await screen.findByRole("button", { name: "Сохранить" });
		expect(save).toBeDisabled();
		expect(save).toHaveAttribute("title", "Нет сети");
		expect(save).toHaveAttribute("aria-disabled", "true");

		act(() => setOnline(true));
		await waitFor(() => expect(save).toBeEnabled());
	});

	it("disables the run stop button offline", async () => {
		setOnline(false);
		stubFetch(apiHandler());
		await renderAt("/runs/7");

		const stop = await screen.findByRole("button", { name: "Стоп" });
		expect(stop).toBeDisabled();
		expect(stop).toHaveAttribute("title", "Нет сети");

		act(() => setOnline(true));
		await waitFor(() => expect(stop).toBeEnabled());
	});

	it("disables docker actions offline", async () => {
		setOnline(false);
		stubFetch(apiHandler());
		await renderAt("/docker");

		const card = await waitFor(() => containerCard("nginx"));
		expect(
			within(card).getByRole("button", { name: "Остановить" }),
		).toBeDisabled();
		expect(
			within(card).getByRole("button", { name: "Перезапустить" }),
		).toBeDisabled();
		expect(
			within(containerCard("worker")).getByRole("button", {
				name: "Запустить",
			}),
		).toBeDisabled();

		act(() => setOnline(true));

		await waitFor(() =>
			expect(
				within(card).getByRole("button", { name: "Перезапустить" }),
			).toBeEnabled(),
		);
		expect(
			within(card).getByRole("button", { name: "Остановить" }),
		).toBeEnabled();
		expect(
			within(containerCard("worker")).getByRole("button", {
				name: "Запустить",
			}),
		).toBeEnabled();
	});

	it("disables settings mutations offline", async () => {
		setOnline(false);
		stubFetch(apiHandler());
		await renderAt("/settings");

		const addPasskey = await screen.findByRole(
			"button",
			{ name: "Добавить passkey" },
			{ timeout: 5_000 },
		);
		const revoke = screen.getByRole("button", { name: "Отозвать" });
		const logout = screen.getByRole("button", { name: "Выйти" });
		const rename = screen.getByRole("button", { name: "Переименовать" });
		const revokeOthers = screen.getByRole("button", {
			name: "Отозвать остальные",
		});
		expect(addPasskey).toBeDisabled();
		expect(addPasskey).toHaveAttribute("title", "Нет сети");
		expect(revoke).toBeDisabled();
		expect(logout).toBeDisabled();
		expect(rename).toBeDisabled();
		expect(revokeOthers).toBeDisabled();

		act(() => setOnline(true));

		await waitFor(() => expect(addPasskey).toBeEnabled());
		expect(revoke).toBeEnabled();
		expect(logout).toBeEnabled();
		expect(rename).toBeEnabled();
		expect(revokeOthers).toBeEnabled();
	});
});
