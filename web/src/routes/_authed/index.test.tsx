import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../api/session";
import type { Point, Run, Script, Snapshot } from "../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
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
		inline: "",
		args: [],
		workdir: "",
		envFile: "",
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
		kind: "inline",
		path: "",
		inline: "make deploy",
		args: [],
		workdir: "",
		envFile: "",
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
		ip: "127.0.0.1",
	},
	{
		id: 8,
		scriptId: 2,
		status: "failed",
		exitCode: 1,
		startedAt: "2026-12-01T11:00:00Z",
		finishedAt: "2026-12-01T11:01:05Z",
		device: "Pixel",
		ip: "127.0.0.1",
	},
];

const historyPrefix = "/api/metrics/history?range=";
const shortDuration = /· 3 с/;
const minuteDuration = /· 1 мин 5 с/;

function dashboardFetch(
	options: { latest?: Response; history?: (range: string) => Response } = {},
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
		if (url === "/api/scripts") {
			return jsonResponse(scripts);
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
		expect(screen.getByRole("tab", { name: "1ч" })).toHaveAttribute(
			"aria-selected",
			"true",
		);

		fireEvent.click(screen.getByRole("tab", { name: "8ч" }));

		await waitFor(() =>
			expect(chartPoints("%")).toEqual([
				{ at: point8h.at, value: point8h.cpu },
			]),
		);
		expect(chartPoints("°C")).toEqual([
			{ at: point8h.at, value: point8h.tempC },
		]);
		expect(screen.getByRole("tab", { name: "8ч" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		expect(historyCalls(fetchMock)).toEqual([
			`${historyPrefix}1h`,
			`${historyPrefix}8h`,
		]);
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

	it("requests metrics history once per range change", async () => {
		const fetchMock = stubFetch(dashboardFetch());
		await renderAt("/");
		await screen.findByText("13%");

		expect(historyCalls(fetchMock)).toEqual([`${historyPrefix}1h`]);

		fireEvent.click(screen.getByRole("tab", { name: "8ч" }));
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

	it("shows the waiting state until the first snapshot arrives", async () => {
		stubFetch(
			dashboardFetch({
				latest: jsonResponse({ code: "internal", message: "boom" }, 500),
			}),
		);
		await renderAt("/");

		expect(await screen.findByText("Жду первые замеры…")).toBeInTheDocument();
		expect(screen.getByTestId("metrics-skeleton")).toBeInTheDocument();
	});
});
