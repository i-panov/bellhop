import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { Container } from "../../../api/types";
import { jsonResponse, renderAt, stubFetch } from "../../../test/apiHarness";

const cpuPattern = /CPU 12,5%/;
const ramPattern = /RAM 50 МБ из 512 МБ/;

const nginxId = "a".repeat(64);
const workerId = "b".repeat(64);

const nginx: Container = {
	id: nginxId,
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
	id: workerId,
	name: "worker",
	image: "shop/worker:latest",
	state: "exited",
	health: "",
	project: "",
	cpu: 0,
	memUsed: 0,
	memMax: 0,
	ports: [],
	createdAt: "2026-11-30T11:00:00Z",
};

function listResponse(containers: Container[]): Response {
	return jsonResponse(containers);
}

beforeEach(() => {
	invalidateSession();
});

afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("docker list", () => {
	it("groups containers by project and shows state, resources and ports", async () => {
		stubFetch((url) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				return listResponse([nginx, worker]);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/docker");

		expect(
			await screen.findByRole("link", { name: "nginx" }),
		).toBeInTheDocument();
		expect(screen.getByRole("heading", { name: "shop" })).toBeInTheDocument();
		expect(
			screen.getByRole("heading", { name: "Без проекта" }),
		).toBeInTheDocument();
		expect(screen.getByText("running")).toBeInTheDocument();
		expect(screen.getByText("exited")).toBeInTheDocument();
		expect(screen.getByText("healthy")).toBeInTheDocument();
		expect(screen.getByText("8080:80/tcp")).toBeInTheDocument();
		expect(screen.getByText(cpuPattern)).toBeInTheDocument();
		expect(screen.getByText(ramPattern)).toBeInTheDocument();
	});

	it("POSTs the stop action only after confirmation", async () => {
		const posts: string[] = [];
		stubFetch((url, init) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				return listResponse([nginx]);
			}
			if (init?.method === "POST") {
				posts.push(url);
				return new Response(null, { status: 204 });
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/docker");

		const card = (await screen.findByRole("link", { name: "nginx" })).closest(
			"li",
		);
		expect(card).not.toBeNull();
		fireEvent.click(
			within(card as HTMLElement).getByRole("button", { name: "Остановить" }),
		);

		const dialog = await screen.findByRole("dialog");
		expect(within(dialog).getByText("Остановить «nginx»?")).toBeInTheDocument();
		expect(posts).toHaveLength(0);

		fireEvent.click(within(dialog).getByRole("button", { name: "Остановить" }));

		await waitFor(() =>
			expect(posts).toEqual([`/api/docker/containers/${nginxId}/stop`]),
		);
	});

	it("shows the docker-unavailable card on 503 and retries", async () => {
		let dockerDown = true;
		stubFetch((url) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				if (dockerDown) {
					return jsonResponse(
						{ code: "docker_unavailable", message: "docker is unavailable" },
						503,
					);
				}
				return listResponse([nginx]);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/docker");

		expect(await screen.findByTestId("docker-unavailable")).toBeInTheDocument();
		expect(screen.getByText("Docker недоступен")).toBeInTheDocument();
		expect(
			screen.getByText("на хосте не запущен демон или нет доступа к сокету"),
		).toBeInTheDocument();

		dockerDown = false;
		fireEvent.click(screen.getByRole("button", { name: "Повторить" }));

		expect(
			await screen.findByRole("link", { name: "nginx" }),
		).toBeInTheDocument();
	});

	it("refetches the list when Обновить is pressed", async () => {
		let listCalls = 0;
		let containers = [nginx];
		stubFetch((url) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				listCalls += 1;
				return listResponse(containers);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/docker");

		expect(
			await screen.findByRole("link", { name: "nginx" }),
		).toBeInTheDocument();
		expect(listCalls).toBe(1);

		containers = [worker];
		fireEvent.click(screen.getByRole("button", { name: "Обновить" }));

		expect(
			await screen.findByRole("link", { name: "worker" }),
		).toBeInTheDocument();
		expect(screen.queryByRole("link", { name: "nginx" })).toBeNull();
		expect(listCalls).toBe(2);
	});

	it("does not poll by default", async () => {
		let listCalls = 0;
		stubFetch((url) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/docker/containers") {
				listCalls += 1;
				return listResponse([nginx]);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/docker");

		expect(
			await screen.findByRole("link", { name: "nginx" }),
		).toBeInTheDocument();
		// Автообновление выключено по умолчанию: один запрос на монтирование.
		expect(listCalls).toBe(1);
	});
});
