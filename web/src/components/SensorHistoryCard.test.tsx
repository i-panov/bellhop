import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { SensorPoint } from "../api/types";
import { jsonResponse, requestUrl, stubFetch } from "../test/apiHarness";
import { SensorHistoryCard } from "./SensorHistoryCard";

const series = ["temp.coretemp.Package id 0", "net.eth0.rx_bps"];
const historyPrefix = "/api/sensors/history?series=";

const points: SensorPoint[] = [
	{ at: "2026-12-01T10:00:00Z", value: 40 },
	{ at: "2026-12-01T10:10:00Z", value: 41 },
];

function stubHistory(history: (url: string) => Response) {
	return stubFetch((url) => {
		if (url === "/api/sensors/series") {
			return jsonResponse({ series });
		}
		if (url.startsWith(historyPrefix)) {
			return history(url);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function historyCalls(fetchMock: ReturnType<typeof stubFetch>): string[] {
	return fetchMock.mock.calls
		.map(([input]) => requestUrl(input))
		.filter((url) => url.startsWith(historyPrefix));
}

async function selectSeries(value: string) {
	const select = await screen.findByLabelText("Датчик");
	await waitFor(() =>
		expect(within(select).getAllByRole("option").length).toBeGreaterThan(1),
	);
	fireEvent.change(select, { target: { value } });
}

describe("SensorHistoryCard", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	it("asks for the selected series once with an encoded name", async () => {
		const fetchMock = stubHistory(() => jsonResponse(points));
		render(<SensorHistoryCard smart={[]} />);

		expect(screen.getByText("Выберите датчик")).toBeInTheDocument();
		expect(
			screen.getByRole("radiogroup", { name: "Диапазон графика" }),
		).toBeInTheDocument();

		await selectSeries("temp.coretemp.Package id 0");

		await waitFor(() =>
			expect(historyCalls(fetchMock)).toEqual([
				`${historyPrefix}temp.coretemp.Package%20id%200&range=1h`,
			]),
		);
		expect(await screen.findByTestId("metric-chart")).toHaveAttribute(
			"aria-label",
			"График: °C",
		);
		expect(screen.queryByText("Выберите датчик")).not.toBeInTheDocument();
	});

	it("refetches history when the range changes", async () => {
		const fetchMock = stubHistory(() => jsonResponse(points));
		render(<SensorHistoryCard smart={[]} />);
		await selectSeries("net.eth0.rx_bps");

		await waitFor(() => expect(historyCalls(fetchMock)).toHaveLength(1));

		const card = screen.getByRole("region", { name: "История датчика" });
		fireEvent.click(within(card).getByRole("radio", { name: "8ч" }));

		await waitFor(() =>
			expect(historyCalls(fetchMock)).toEqual([
				`${historyPrefix}net.eth0.rx_bps&range=1h`,
				`${historyPrefix}net.eth0.rx_bps&range=8h`,
			]),
		);
		expect(within(card).getByRole("radio", { name: "8ч" })).toHaveAttribute(
			"aria-checked",
			"true",
		);
	});

	it("shows the message for an unknown series", async () => {
		stubHistory(() =>
			jsonResponse({ code: "unknown_series", message: "unknown series" }, 404),
		);
		render(<SensorHistoryCard smart={[]} />);
		await selectSeries("temp.coretemp.Package id 0");

		expect(await screen.findByText("Неизвестный датчик")).toBeInTheDocument();
	});
});
