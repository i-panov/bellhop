import { describe, expect, it } from "vitest";

import type { SensorSmart } from "../api/types";
import {
	describeSeries,
	groupSensorSeries,
	historySeriesVisible,
} from "./sensorSeries";

const smart: SensorSmart[] = [
	{
		device: "/dev/sda",
		tempC: 54,
		kind: "ssd",
		label: "Система · SSD",
	},
];

describe("describeSeries", () => {
	it("labels temperatures", () => {
		const info = describeSeries("temp.coretemp.Package id 0", smart);
		expect(info).toMatchObject({
			group: "temperature",
			unit: "°C",
			label: "Температура · CPU · пакет 0",
		});
	});

	it("labels network directions", () => {
		expect(describeSeries("net.end0.rx_bps", smart)).toMatchObject({
			group: "network",
			unit: "Б/с",
			label: "Сеть · end0 · приём",
		});
		expect(describeSeries("net.end0.tx_bps", smart).label).toBe(
			"Сеть · end0 · передача",
		);
	});

	it("labels disks and SMART with configured names", () => {
		expect(describeSeries("disk./mnt/media.used_bytes", smart)).toMatchObject({
			group: "disk",
			unit: "Б",
			label: "Диск · /mnt/media · занято",
		});
		expect(describeSeries("smart./dev/sda.temp_c", smart)).toMatchObject({
			group: "smart",
			unit: "°C",
			label: "SMART · Система · SSD · температура",
		});
	});

	it("labels pings and power", () => {
		expect(describeSeries("ping.1.1.1.1.loss", smart)).toMatchObject({
			group: "ping",
			unit: "%",
			label: "Пинг · 1.1.1.1 · потери",
		});
		expect(describeSeries("pi.throttled", smart)).toMatchObject({
			group: "power",
			label: "Питание/троттлинг",
		});
	});
});

describe("historySeriesVisible", () => {
	it("hides ephemeral interfaces and mounts", () => {
		expect(historySeriesVisible("net.lo.rx_bps")).toBe(false);
		expect(historySeriesVisible("net.docker0.rx_bps")).toBe(false);
		expect(historySeriesVisible("net.veth1234.rx_bps")).toBe(false);
		expect(historySeriesVisible("disk./tmp/containerd-mount1.used_bytes")).toBe(
			false,
		);
		expect(
			historySeriesVisible(
				"disk./var/lib/docker/tmp/buildkit-mount1.total_bytes",
			),
		).toBe(false);
	});

	it("keeps real interfaces and mounts", () => {
		expect(historySeriesVisible("net.end0.rx_bps")).toBe(true);
		expect(historySeriesVisible("disk./mnt/media.used_bytes")).toBe(true);
	});
});

describe("groupSensorSeries", () => {
	it("groups, filters and sorts by label", () => {
		const groups = groupSensorSeries(
			[
				"net.wlan0.tx_bps",
				"net.end0.rx_bps",
				"net.lo.rx_bps",
				"temp.coretemp.Core 1",
			],
			smart,
		);
		expect(groups.map((group) => group.key)).toEqual([
			"temperature",
			"network",
		]);
		expect(groups[1]?.items.map((item) => item.label)).toEqual([
			"Сеть · end0 · приём",
			"Сеть · wlan0 · передача",
		]);
	});
});
