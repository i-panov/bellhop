/* eslint-disable max-lines -- dashboard has many independent UI cases */
import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../api/session";
import type {
	ActiveRun,
	Point,
	ProcessList,
	Run,
	Script,
	Snapshot,
} from "../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
	requestBody,
	requestUrl,
	stubFetch,
} from "../../test/apiHarness";
import { FakeEventSource } from "../../test/fakeEventSource";

vi.mock("../../components/MetricChart", () => ({
	MetricChart: ({
		points,
		unit,
	}: {
		points: { at: string; value: number }[];
		unit: string;
	}) => (
		<div
			data-testid="metric-chart"
			data-unit={unit}
			data-points={JSON.stringify(points)}
		/>
	),
}));

const gib = 1024 ** 3;

const snapshot: Snapshot = {
	at: "2026-12-01T12:34:56Z",
	cpu: 13.4,
	load1: 0.5,
	load5: 0.25,
	load15: 0.125,
	memTotal: 8 * gib,
	memUsed: 3 * gib,
	swapTotal: 2 * gib,
	swapUsed: 512 * 1024 ** 2,
	tempC: 72.4,
	diskUsed: 90 * gib,
	diskTotal: 100 * gib,
	uptimeSec: 3 * 86_400 + 4 * 3600 + 5 * 60,
};

const point1h: Point = {
	at: "2026-12-01T12:00:00Z",
	cpu: 10,
	memUsed: 2 * gib,
	memTotal: 8 * gib,
	tempC: 40,
	diskUsed: 90 * gib,
	diskTotal: 100 * gib,
	load1: 0.2,
};

const point8h: Point = {
	...point1h,
	at: "2026-12-01T08:00:00Z",
	cpu: 80,
	tempC: 65,
};

const scripts: Script[] = [
	{
		id: 1,
		name: "Бэкап",
		description: "",
		kind: "path",
		path: "/srv/backup.sh",
		args: [],
		timeoutSec: 60,
		requireConfirm: false,
		dangerous: false,
		notify: false,
		group: "",
		enabled: true,
	},
	{
		id: 2,
		name: "Deploy",
		description: "",
		kind: "path",
		path: "/srv/deploy.sh",
		args: [],
		timeoutSec: 60,
		requireConfirm: false,
		dangerous: false,
		notify: false,
		group: "",
		enabled: true,
	},
];

const runs: Run[] = [
	{
		id: 7,
		scriptId: 1,
		status: "success",
		exitCode: 0,
		startedAt: "2026-12-01T10:00:00Z",
		finishedAt: "2026-12-01T10:00:03Z",
		device: "Pixel",
	},
	{
		id: 8,
		scriptId: 2,
		status: "failed",
		exitCode: 1,
		startedAt: "2026-12-01T11:00:00Z",
		finishedAt: "2026-12-01T11:01:05Z",
		device: "Pixel",
	},
];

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
			killable: false,
			self: false,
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
		{
			pid: 2,
			name: "bellhop",
			cmdline: ".cache/smoke/bellhop serve",
			cpu: 12.5,
			rss: 20 * 1024 ** 2,
			state: "S",
			startTicks: 1,
			killable: false,
			self: false,
		},
	],
};

const historyPrefix = "/api/metrics/history?range=";
const shortDuration = /· 3 с/;
const updatedAtPattern = /обновлено в \d{2}:\d{2}:\d{2}/;
const minuteDuration = /· 1 мин 5 с/;
const cpuPercentPattern = /12,5%/;
const rss20Pattern = /20\s*МБ/;
const rss512Pattern = /512\s*МБ/;
const sigtermSentPattern = /SIGTERM отправлен/;

function dashboardFetch(
	options: {
		latest?: Response;
		history?: (range: string) => Response;
		processes?: () => Response | Promise<Response>;
		active?: () => Response | Promise<Response>;
	} = {},
): FetchHandler {
	return (url) => {
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel" });
		}
		if (url.startsWith(historyPrefix)) {
			const range = url.slice(historyPrefix.length);
			if (options.history !== undefined) {
				return options.history(range);
			}
			return jsonResponse(range === "8h" ? [point8h] : [point1h]);
		}
		if (url === "/api/metrics/now") {
			return options.latest ?? jsonResponse(snapshot);
		}
		if (url === "/api/runs?limit=5") {
			return jsonResponse(runs);
		}
		if (url === "/api/runs/active") {
			return options.active?.() ?? jsonResponse([]);
		}
		if (url === "/api/scripts") {
			return jsonResponse(scripts);
		}
		if (url === "/api/processes") {
			return options.processes?.() ?? jsonResponse(processList);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};
}

function setOnline(value: boolean) {
	Object.defineProperty(navigator, "onLine", {
		configurable: true,
		get: () => value,
	});
	window.dispatchEvent(new Event(value ? "online" : "offline"));
}

function chartPoints(unit: string): { at: string; value: number }[] {
	const node = screen
		.getAllByTestId("metric-chart")
		.find((element) => element.dataset.unit === unit);
	if (node === undefined || node.dataset.points === undefined) {
		return [];
	}
	return JSON.parse(node.dataset.points) as { at: string; value: number }[];
}

function processCalls(fetchMock: ReturnType<typeof stubFetch>): number {
	return fetchMock.mock.calls.filter(
		([input]) => requestUrl(input) === "/api/processes",
	).length;
}

function historyCalls(fetchMock: ReturnType<typeof stubFetch>): string[] {
	return fetchMock.mock.calls
		.map(([input]) => requestUrl(input))
		.filter((url) => url.startsWith(historyPrefix));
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

describe("dashboard", () => {
	it("renders tiles from the latest snapshot and formats their values", async () => {
		stubFetch(dashboardFetch());
		await renderAt("/");

		expect(await screen.findByText("13%")).toBeInTheDocument();
		expect(screen.getByText("3 ГБ")).toBeInTheDocument();
		expect(screen.getByText("из 8 ГБ")).toBeInTheDocument();
		expect(screen.getByText("72,4 °C")).toBeInTheDocument();
		expect(screen.getByText("90%")).toBeInTheDocument();
		expect(screen.getByText("90 ГБ из 100 ГБ")).toBeInTheDocument();
		expect(screen.getByText("3 д 4 ч")).toBeInTheDocument();
		expect(screen.getByText("Своп 512 МБ из 2 ГБ")).toBeInTheDocument();

		expect(
			screen.getByRole("progressbar", { name: "Использование RAM" }),
		).toHaveAttribute("aria-valuenow", "38");
		expect(
			screen.getByRole("progressbar", { name: "Использование диска" }),
		).toHaveAttribute("aria-valuenow", "90");

		expect(screen.getByText("72,4 °C").closest("section")).toHaveAttribute(
			"data-tone",
			"warn",
		);
		expect(screen.getByText("90%").closest("section")).toHaveAttribute(
			"data-tone",
			"warn",
		);
	});

	it("refetches history when the range changes and updates both charts", async () => {
		const fetchMock = stubFetch(dashboardFetch());
		await renderAt("/");

		await waitFor(() =>
			expect(chartPoints("%")).toEqual([
				{ at: point1h.at, value: point1h.cpu },
			]),
		);
		expect(screen.getByRole("radio", { name: "1ч" })).toHaveAttribute(
			"aria-checked",
			"true",
		);

		fireEvent.click(screen.getByRole("radio", { name: "8ч" }));

		await waitFor(() =>
			expect(chartPoints("%")).toEqual([
				{ at: point8h.at, value: point8h.cpu },
			]),
		);
		expect(chartPoints("°C")).toEqual([
			{ at: point8h.at, value: point8h.tempC },
		]);
		expect(screen.getByRole("radio", { name: "8ч" })).toHaveAttribute(
			"aria-checked",
			"true",
		);
		expect(historyCalls(fetchMock)).toEqual([
			`${historyPrefix}1h`,
			`${historyPrefix}8h`,
		]);
	});

	it("moves the range with arrow keys", async () => {
		const fetchMock = stubFetch(dashboardFetch());
		await renderAt("/");

		await screen.findByText("13%");

		const group = await screen.findByRole("radiogroup", {
			name: "Диапазон графика",
		});
		expect(screen.getByRole("radio", { name: "1ч" })).toHaveAttribute(
			"aria-checked",
			"true",
		);

		fireEvent.keyDown(group, { key: "ArrowRight" });

		const by8h = screen.getByRole("radio", { name: "8ч" });
		expect(by8h).toHaveAttribute("aria-checked", "true");
		expect(by8h).toHaveFocus();
		await waitFor(() =>
			expect(historyCalls(fetchMock)).toEqual([
				`${historyPrefix}1h`,
				`${historyPrefix}8h`,
			]),
		);
	});

	it("shows the offline badge when connectivity flips", async () => {
		stubFetch(dashboardFetch());
		await renderAt("/");

		await screen.findByText("13%");
		expect(screen.queryByText("Офлайн")).toBeNull();

		act(() => setOnline(false));
		expect(await screen.findByText("Офлайн")).toBeInTheDocument();

		act(() => setOnline(true));
		await waitFor(() => expect(screen.queryByText("Офлайн")).toBeNull());
	});

	it("lists recent runs with script names and statuses", async () => {
		stubFetch(dashboardFetch());
		await renderAt("/");

		const backup = await screen.findByRole("link", { name: "Бэкап" });
		expect(backup).toHaveAttribute("href", "/runs/7");
		expect(screen.getByRole("link", { name: "Deploy" })).toHaveAttribute(
			"href",
			"/runs/8",
		);
		expect(screen.getByText("Успешно")).toBeInTheDocument();
		expect(screen.getByText("Ошибка")).toBeInTheDocument();
		expect(screen.getByText(shortDuration)).toBeInTheDocument();
		expect(screen.getByText(minuteDuration)).toBeInTheDocument();
	});

	it("refetches recent runs and pulses while a run is active", async () => {
		let activeRuns: ActiveRun[] = [];
		const fetchMock = stubFetch(
			dashboardFetch({ active: () => jsonResponse(activeRuns) }),
		);
		await renderAt("/");
		await screen.findByText("13%");

		const runCalls = () =>
			fetchMock.mock.calls.filter(
				([input]) => requestUrl(input) === "/api/runs?limit=5",
			).length;
		expect(runCalls()).toBe(1);
		expect(screen.queryByTestId("recent-runs-pulse")).toBeNull();

		activeRuns = [
			{
				scriptId: 1,
				runId: 7,
				scriptName: "Бэкап",
				startedAt: "2026-12-01T12:00:00Z",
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

		await waitFor(() => expect(runCalls()).toBe(2));
		expect(await screen.findByTestId("recent-runs-pulse")).toBeInTheDocument();
	});

	it("requests metrics history once per range change", async () => {
		const fetchMock = stubFetch(dashboardFetch());
		await renderAt("/");
		await screen.findByText("13%");

		expect(historyCalls(fetchMock)).toEqual([`${historyPrefix}1h`]);

		fireEvent.click(screen.getByRole("radio", { name: "8ч" }));
		await waitFor(() =>
			expect(historyCalls(fetchMock)).toEqual([
				`${historyPrefix}1h`,
				`${historyPrefix}8h`,
			]),
		);

		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(historyCalls(fetchMock)).toEqual([
			`${historyPrefix}1h`,
			`${historyPrefix}8h`,
		]);
		// Снимок обновляется только вместе с историей: отдельного поллинга нет.
		expect(
			fetchMock.mock.calls.filter(
				([input]) => requestUrl(input) === "/api/metrics/now",
			),
		).toHaveLength(2);
	});

	it("does not fetch processes on mount and loads them only on click", async () => {
		const fetchMock = stubFetch(dashboardFetch());
		await renderAt("/");
		await screen.findByText("13%");

		expect(processCalls(fetchMock)).toBe(0);
		expect(screen.getByText("Нажмите „Обновить“")).toBeInTheDocument();

		fireEvent.click(screen.getByRole("button", { name: "Обновить" }));

		await waitFor(() => expect(processCalls(fetchMock)).toBe(1));
		const panel = screen.getByRole("region", { name: "Процессы" });
		expect(await within(panel).findByText("bellhop")).toBeInTheDocument();
		expect(within(panel).getByText(cpuPercentPattern)).toBeInTheDocument();
		expect(within(panel).getByText(rss20Pattern)).toBeInTheDocument();
		expect(
			within(panel).getByText(".cache/smoke/bellhop serve"),
		).toBeInTheDocument();
		expect(within(panel).getByText(updatedAtPattern)).toBeInTheDocument();
		expect(
			within(panel).getByRole("radio", { name: "По CPU" }),
		).toHaveAttribute("aria-checked", "true");

		fireEvent.click(within(panel).getByRole("radio", { name: "По памяти" }));

		expect(within(panel).getByText("postgres")).toBeInTheDocument();
		expect(within(panel).getByText(rss512Pattern)).toBeInTheDocument();
		expect(
			within(panel).getByText("postgres -D /var/lib/postgresql"),
		).toBeInTheDocument();
		expect(
			within(panel).getByRole("radio", { name: "По памяти" }),
		).toHaveAttribute("aria-checked", "true");
	});

	it("moves the process sort with arrow keys", async () => {
		stubFetch(dashboardFetch());
		await renderAt("/");
		await screen.findByText("13%");

		fireEvent.click(screen.getByRole("button", { name: "Обновить" }));
		const panel = screen.getByRole("region", { name: "Процессы" });
		const group = await within(panel).findByRole("radiogroup", {
			name: "Сортировка процессов",
		});
		expect(
			within(panel).getByRole("radio", { name: "По CPU" }),
		).toHaveAttribute("aria-checked", "true");

		fireEvent.keyDown(group, { key: "ArrowRight" });

		const byRam = within(panel).getByRole("radio", { name: "По памяти" });
		expect(byRam).toHaveAttribute("aria-checked", "true");
		expect(byRam).toHaveFocus();
		expect(within(panel).getByText("postgres")).toBeInTheDocument();
	});

	it("confirms and sends a signal for a killable process", async () => {
		const list = structuredClone(processList);
		list.topCPU[0].killable = true;
		let body: unknown;
		const base = dashboardFetch({ processes: () => jsonResponse(list) });
		stubFetch((url, init) => {
			if (url === "/api/processes/2/terminate" && init?.method === "POST") {
				body = requestBody(init);
				return new Response(null, { status: 202 });
			}
			return base(url, init);
		});
		await renderAt("/");
		await screen.findByText("13%");

		fireEvent.click(screen.getByRole("button", { name: "Обновить" }));
		const panel = screen.getByRole("region", { name: "Процессы" });
		fireEvent.click(
			await within(panel).findByRole("button", { name: "Завершить" }),
		);

		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Завершить" }));

		expect(
			await within(panel).findByText(sigtermSentPattern),
		).toBeInTheDocument();
		expect(body).toEqual({ startTicks: 1 });
	});

	it("shows the unavailable message with a retry on 503", async () => {
		let attempts = 0;
		const fetchMock = stubFetch(
			dashboardFetch({
				processes: () => {
					attempts += 1;
					if (attempts === 1) {
						return jsonResponse(
							{ code: "proc_unavailable", message: "process list unavailable" },
							503,
						);
					}
					return jsonResponse(processList);
				},
			}),
		);
		await renderAt("/");
		await screen.findByText("13%");

		fireEvent.click(screen.getByRole("button", { name: "Обновить" }));

		expect(
			await screen.findByText("Список процессов недоступен"),
		).toBeInTheDocument();
		expect(processCalls(fetchMock)).toBe(1);

		fireEvent.click(screen.getByRole("button", { name: "Повторить" }));

		expect(await screen.findByText("bellhop")).toBeInTheDocument();
		expect(processCalls(fetchMock)).toBe(2);
	});

	it("does not stack process requests while one is in flight", async () => {
		let release: (response: Response) => void = () => {};
		const pending = new Promise<Response>((resolve) => {
			release = resolve;
		});
		let calls = 0;
		stubFetch(
			dashboardFetch({
				processes: () => {
					calls += 1;
					return calls === 1 ? pending : jsonResponse(processList);
				},
			}),
		);
		await renderAt("/");
		await screen.findByText("13%");

		const button = screen.getByRole("button", { name: "Обновить" });
		fireEvent.click(button);
		expect(screen.getByRole("button", { name: "Обновляю…" })).toBeDisabled();

		fireEvent.click(button);
		expect(calls).toBe(1);

		release(jsonResponse(processList));
		expect(await screen.findByText("bellhop")).toBeInTheDocument();
		expect(calls).toBe(1);
		expect(screen.getByRole("button", { name: "Обновить" })).not.toBeDisabled();
	});

	it("shows the offline message instead of the metrics error when offline", async () => {
		setOnline(false);
		stubFetch(
			dashboardFetch({
				latest: jsonResponse({ code: "internal", message: "boom" }, 500),
			}),
		);
		await renderAt("/");

		expect(
			await screen.findByText("Нет сети — проверьте подключение"),
		).toBeInTheDocument();
		expect(
			screen.queryByText("Что-то пошло не так, попробуйте позже"),
		).not.toBeInTheDocument();
		act(() => setOnline(true));
	});

	it("shows an error with retry instead of an endless waiting skeleton", async () => {
		stubFetch(
			dashboardFetch({
				latest: jsonResponse({ code: "internal", message: "boom" }, 500),
			}),
		);
		await renderAt("/");

		expect(
			await screen.findByText("Что-то пошло не так, попробуйте позже"),
		).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "Повторить" }),
		).toBeInTheDocument();
		expect(screen.queryByTestId("metrics-skeleton")).not.toBeInTheDocument();
	});
});
