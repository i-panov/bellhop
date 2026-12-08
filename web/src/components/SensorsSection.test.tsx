import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { SensorsSnapshot } from "../api/types";
import { jsonResponse, stubFetch } from "../test/apiHarness";
import { SensorsSection } from "./SensorsSection";

const snapshot: SensorsSnapshot = {
	at: "2026-12-01T12:34:56Z",
	temperatures: [
		{
			series: "temp.coretemp.Package id 0",
			label: "Package id 0",
			value: 48.5,
		},
		{ series: "temp.coretemp.Core 0", label: "Core 0", value: 82 },
	],
	network: [
		{ iface: "eth0", rxBps: 2048, txBps: 3000 },
		{ iface: "lo", rxBps: 1024, txBps: 1024, loopback: true },
	],
	disks: [
		{ mount: "/", usedBytes: 50, totalBytes: 100 },
		{ mount: "/data", usedBytes: 96, totalBytes: 100 },
	],
	pings: [
		{ target: "1.1.1.1", rttMs: 12.5, ok: true },
		{ target: "8.8.8.8", rttMs: 0, ok: false },
	],
	smart: [{ device: "/dev/sda", tempC: 38, kind: "ssd" }],
	pi: { throttled: 0x50_004 },
};

const emptySnapshot: SensorsSnapshot = {
	at: "2026-12-01T12:34:56Z",
	temperatures: [],
	network: [],
	disks: [],
	pings: [],
	smart: [],
};

function stubSensors(response: Response) {
	return stubFetch((url) => {
		if (url === "/api/sensors") {
			return response;
		}
		if (url === "/api/sensors/series") {
			return jsonResponse({ series: [] });
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

describe("SensorsSection", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	it("renders temperatures, network, disks, pings, SMART and the pi banner", async () => {
		stubSensors(jsonResponse(snapshot));
		render(<SensorsSection />);

		expect(await screen.findByText("Package id 0")).toBeInTheDocument();
		expect(screen.getByText("— 48,5 °C")).toHaveClass("text-slate-200");
		expect(screen.getByText("— 82 °C")).toHaveClass("text-rose-400");

		expect(screen.getByText("eth0")).toBeInTheDocument();
		expect(screen.queryByText("lo")).toBeNull();

		const progressbars = screen.getAllByRole("progressbar");
		expect(progressbars.map((bar) => bar.getAttribute("aria-label"))).toEqual([
			"Использование /data",
			"Использование /",
		]);
		expect(progressbars[0]).toHaveAttribute("aria-valuenow", "96");
		expect(progressbars[1]).toHaveAttribute("aria-valuenow", "50");

		expect(screen.getByText("12,5 мс")).toBeInTheDocument();
		expect(screen.getByText("нет ответа")).toHaveClass("text-rose-400");
		expect(screen.getByText("/dev/sda")).toBeInTheDocument();
		expect(screen.getByText("38 °C")).toBeInTheDocument();

		const pi = screen.getByTestId("pi-warning");
		expect(pi).toHaveTextContent("Питание/троттлинг: 0x50004");
		expect(pi).toHaveAttribute("data-tone", "danger");
		expect(pi.getAttribute("title")).toContain(
			"недостаточное питание в прошлом",
		);
		expect(pi.getAttribute("title")).toContain("троттлинг сейчас");
	});

	it("hides loopback interfaces until the toggle is pressed", async () => {
		stubSensors(jsonResponse(snapshot));
		render(<SensorsSection />);

		await screen.findByText("eth0");
		expect(screen.queryByText("lo")).toBeNull();

		fireEvent.click(screen.getByRole("button", { name: "показать петлевые" }));

		expect(screen.getByText("lo")).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "скрыть петлевые" }),
		).toHaveAttribute("aria-expanded", "true");
		expect(
			screen.getByRole("button", { name: "скрыть петлевые" }),
		).toHaveAttribute("aria-controls", "sensor-network-list");

		fireEvent.click(screen.getByRole("button", { name: "скрыть петлевые" }));
		expect(screen.queryByText("lo")).toBeNull();
	});

	it("shows a muted note instead of an error card when the collector is off", async () => {
		stubSensors(
			jsonResponse(
				{ code: "sensors_unavailable", message: "sensors are disabled" },
				503,
			),
		);
		render(<SensorsSection />);

		expect(await screen.findByTestId("sensors-unavailable")).toHaveTextContent(
			"Датчики недоступны",
		);
		expect(screen.queryByRole("alert")).not.toBeInTheDocument();
		expect(screen.queryByText("История датчика")).not.toBeInTheDocument();
	});

	it("renders per-section empty states for an empty snapshot", async () => {
		stubSensors(jsonResponse(emptySnapshot));
		render(<SensorsSection />);

		expect(
			await screen.findByText("Датчиков температуры нет"),
		).toBeInTheDocument();
		expect(screen.getByText("Сетевых интерфейсов нет")).toBeInTheDocument();
		expect(screen.getByText("Дисков нет")).toBeInTheDocument();
		expect(screen.getByText("Пингов нет")).toBeInTheDocument();
		expect(screen.getByText("SMART-датчиков нет")).toBeInTheDocument();
		expect(screen.queryByTestId("pi-warning")).not.toBeInTheDocument();
		expect(screen.getByText("Выберите датчик")).toBeInTheDocument();
	});
});
