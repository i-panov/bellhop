import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../api/session";
import type { ProcessList } from "../api/types";
import {
	jsonResponse,
	requestBody,
	requestUrl,
	stubFetch,
} from "../test/apiHarness";
import { ProcessesPanel } from "./ProcessesPanel";

const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

const cpuPercentPattern = /12,5%/;
const rss20Pattern = /20\s*МБ/;
const updatedAtPattern = /обновлено в \d{2}:\d{2}:\d{2}/;
const sigtermSentPattern = /SIGTERM отправлен процессу bellhop/;

const processList: ProcessList = {
	generatedAt: "2026-12-01T18:39:44+03:00",
	topCPU: [
		{
			pid: 2,
			name: "bellhop",
			cmdline: ".cache/smoke/bellhop serve",
			cpu: 12.5,
			rss: 20 * 1024 ** 2,
			state: "S",
			startTicks: 1,
			killable: true,
			self: true,
		},
		{
			pid: 9,
			name: "kworker/0:1",
			cmdline: "",
			cpu: 0,
			rss: 0,
			state: "S",
			startTicks: 2,
			killable: false,
			self: false,
		},
	],
	topRAM: [
		{
			pid: 7,
			name: "postgres",
			cmdline: "postgres -D /var/lib/postgresql",
			cpu: 3,
			rss: 512 * 1024 ** 2,
			state: "S",
			startTicks: 3,
			killable: false,
			self: false,
		},
	],
};

function panelFetch(
	handler: (url: string, init?: RequestInit) => Response | Promise<Response>,
) {
	return stubFetch((url, init) => {
		if (url === "/api/processes") {
			return handler(url, init);
		}
		if (
			(url === "/api/processes/2/terminate" ||
				url === "/api/processes/2/kill") &&
			init?.method === "POST"
		) {
			return handler(url, init);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function panel(): HTMLElement {
	return screen.getByRole("region", { name: "Процессы" });
}

function refresh(): void {
	fireEvent.click(within(panel()).getByRole("button", { name: "Обновить" }));
}

beforeEach(() => {
	invalidateSession();
	webauthn.startAuthentication.mockReset();
	webauthn.startRegistration.mockReset();
});

afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("ProcessesPanel", () => {
	it("просит нажать «Обновить» и не ходит в сеть на монтировании", () => {
		const fetchMock = panelFetch(() => jsonResponse(processList));
		render(<ProcessesPanel />);

		expect(screen.getByText("Нажмите „Обновить“")).toBeInTheDocument();
		expect(
			fetchMock.mock.calls.filter(
				([input]) => requestUrl(input) === "/api/processes",
			),
		).toHaveLength(0);
	});

	it("показывает топ CPU с форматированными значениями и временем", async () => {
		panelFetch(() => jsonResponse(processList));
		render(<ProcessesPanel />);

		refresh();

		expect(await within(panel()).findByText("bellhop")).toBeInTheDocument();
		expect(within(panel()).getByText(cpuPercentPattern)).toBeInTheDocument();
		expect(within(panel()).getByText(rss20Pattern)).toBeInTheDocument();
		expect(
			within(panel()).getByText(".cache/smoke/bellhop serve"),
		).toBeInTheDocument();
		expect(within(panel()).getByText(updatedAtPattern)).toBeInTheDocument();
	});

	it("показывает кнопки сигналов только у killable-процессов", async () => {
		panelFetch(() => jsonResponse(processList));
		render(<ProcessesPanel />);

		refresh();
		await within(panel()).findByText("bellhop");
		await within(panel()).findByText("kworker/0:1");

		expect(
			within(panel()).getAllByRole("button", { name: "Завершить" }),
		).toHaveLength(1);
		expect(
			within(panel()).getAllByRole("button", { name: "Убить" }),
		).toHaveLength(1);
	});

	it("подтверждает и отправляет SIGTERM через withStepUp", async () => {
		let body: unknown;
		const fetchMock = panelFetch((url, init) => {
			if (url === "/api/processes/2/terminate") {
				body = requestBody(init);
				return new Response(null, { status: 202 });
			}
			return jsonResponse(processList);
		});
		render(<ProcessesPanel />);

		refresh();
		fireEvent.click(
			await within(panel()).findByRole("button", { name: "Завершить" }),
		);

		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Завершить" }));

		expect(await screen.findByText(sigtermSentPattern)).toBeInTheDocument();
		expect(within(panel()).getByText(sigtermSentPattern)).toBeInTheDocument();
		expect(body).toEqual({ startTicks: 1 });
		expect(
			fetchMock.mock.calls.filter(
				([input]) => requestUrl(input) === "/api/processes/2/terminate",
			),
		).toHaveLength(1);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("показывает недоступность с повтором при proc_unavailable", async () => {
		let attempts = 0;
		const fetchMock = panelFetch((url) => {
			if (url !== "/api/processes") {
				return jsonResponse({ code: "not_found", message: "not found" }, 404);
			}
			attempts += 1;
			return attempts === 1
				? jsonResponse(
						{ code: "proc_unavailable", message: "process list unavailable" },
						503,
					)
				: jsonResponse(processList);
		});
		render(<ProcessesPanel />);

		refresh();

		expect(
			await screen.findByText("Список процессов недоступен"),
		).toBeInTheDocument();

		fireEvent.click(screen.getByRole("button", { name: "Повторить" }));

		expect(await within(panel()).findByText("bellhop")).toBeInTheDocument();
		expect(
			fetchMock.mock.calls.filter(
				([input]) => requestUrl(input) === "/api/processes",
			),
		).toHaveLength(2);
	});
});
