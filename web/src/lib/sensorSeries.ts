import type { SensorSmart } from "../api/types";

export type SensorSeriesGroup =
	| "temperature"
	| "network"
	| "disk"
	| "smart"
	| "ping"
	| "power"
	| "other";

export type SensorSeriesInfo = {
	name: string;
	label: string;
	group: SensorSeriesGroup;
	unit: string;
};

export type SensorSeriesGroupInfo = {
	key: SensorSeriesGroup;
	label: string;
	items: SensorSeriesInfo[];
};

const isaSuffixPattern = /-isa-\d+$/i;
const coreLabelPattern = /^core\s+(\d+)$/i;
const packageLabelPattern = /^package id\s+(\d+)$/i;
const sensorLabelPattern = /^sensor\s+(\d+)$/i;
const tempLabelPattern = /^temp\d+$/i;
const compositeLabelPattern = /^composite$/i;

const groupOrder: readonly { key: SensorSeriesGroup; label: string }[] = [
	{ key: "temperature", label: "Температуры" },
	{ key: "network", label: "Сеть" },
	{ key: "disk", label: "Диски" },
	{ key: "smart", label: "SMART" },
	{ key: "ping", label: "Пинг" },
	{ key: "power", label: "Питание" },
	{ key: "other", label: "Другое" },
];

function friendlyChip(chip: string): string {
	const lower = chip.toLowerCase();
	if (lower.includes("coretemp")) {
		return "CPU";
	}
	if (lower.includes("thermal")) {
		return "SoC";
	}
	if (lower.includes("nvme")) {
		return "NVMe";
	}
	return chip.replace(isaSuffixPattern, "").replaceAll("_", " ");
}

function friendlyTempLabel(label: string): string {
	const core = label.match(coreLabelPattern);
	if (core) {
		return `ядро ${core[1]}`;
	}
	const pkg = label.match(packageLabelPattern);
	if (pkg) {
		return `пакет ${pkg[1]}`;
	}
	const sensor = label.match(sensorLabelPattern);
	if (sensor) {
		return `датчик ${sensor[1]}`;
	}
	if (tempLabelPattern.test(label)) {
		return `датчик ${label.slice(4)}`;
	}
	if (compositeLabelPattern.test(label)) {
		return "общий";
	}
	return label;
}

function friendlyMount(mount: string): string {
	if (mount === "/") {
		return "система (/)";
	}
	return mount;
}

function smartLabel(device: string, smart: SensorSmart[]): string {
	const item = smart.find((entry) => entry.device === device);
	if (item === undefined) {
		return device;
	}
	return item.label ?? item.model ?? device;
}

/**
 * describeSeries переводит внутреннее имя серии в человеческую подпись,
 * группу и единицу. Ключ серии (name) не меняется: он уходит в API истории.
 */
export function describeSeries(
	name: string,
	smart: SensorSmart[] = [],
): SensorSeriesInfo {
	if (name.startsWith("temp.")) {
		const rest = name.slice("temp.".length);
		const dot = rest.indexOf(".");
		const chip = dot === -1 ? rest : rest.slice(0, dot);
		const label = dot === -1 ? "" : rest.slice(dot + 1);
		const suffix = label === "" ? "" : ` · ${friendlyTempLabel(label)}`;
		return {
			name,
			label: `Температура · ${friendlyChip(chip)}${suffix}`,
			group: "temperature",
			unit: "°C",
		};
	}

	if (name.startsWith("net.")) {
		const rest = name.slice("net.".length);
		const dot = rest.lastIndexOf(".");
		if (dot > 0) {
			const iface = rest.slice(0, dot);
			const metric = rest.slice(dot + 1);
			if (metric === "rx_bps" || metric === "tx_bps") {
				return {
					name,
					label: `Сеть · ${iface} · ${metric === "rx_bps" ? "приём" : "передача"}`,
					group: "network",
					unit: "Б/с",
				};
			}
		}
	}

	if (name.startsWith("disk.")) {
		const rest = name.slice("disk.".length);
		for (const [suffix, title] of [
			[".used_bytes", "занято"],
			[".total_bytes", "всего"],
		] as const) {
			if (!rest.endsWith(suffix)) {
				continue;
			}
			const mount = rest.slice(0, -suffix.length);
			return {
				name,
				label: `Диск · ${friendlyMount(mount)} · ${title}`,
				group: "disk",
				unit: "Б",
			};
		}
	}

	if (name.startsWith("smart.")) {
		const rest = name.slice("smart.".length);
		if (rest.endsWith(".temp_c")) {
			const device = rest.slice(0, -".temp_c".length);
			return {
				name,
				label: `SMART · ${smartLabel(device, smart)} · температура`,
				group: "smart",
				unit: "°C",
			};
		}
	}

	if (name.startsWith("ping.")) {
		const rest = name.slice("ping.".length);
		const dot = rest.lastIndexOf(".");
		if (dot > 0) {
			const target = rest.slice(0, dot);
			const metric = rest.slice(dot + 1);
			if (metric === "loss") {
				return {
					name,
					label: `Пинг · ${target} · потери`,
					group: "ping",
					unit: "%",
				};
			}
			if (metric === "rtt_ms") {
				return {
					name,
					label: `Пинг · ${target} · задержка`,
					group: "ping",
					unit: "мс",
				};
			}
		}
	}

	if (name === "pi.throttled") {
		return {
			name,
			label: "Питание/троттлинг",
			group: "power",
			unit: "",
		};
	}

	return { name, label: name, group: "other", unit: "" };
}

/**
 * historySeriesVisible скрывает эфемерные серии, которые могли остаться в
 * базе до фильтрации коллектора.
 */
export function historySeriesVisible(name: string): boolean {
	if (name.startsWith("net.")) {
		const rest = name.slice("net.".length);
		const dot = rest.lastIndexOf(".");
		const iface = dot > 0 ? rest.slice(0, dot) : rest;
		if (iface === "lo" || iface === "docker0") {
			return false;
		}
		return !["veth", "docker", "br-", "virbr", "vnet"].some((prefix) =>
			iface.startsWith(prefix),
		);
	}
	if (name.startsWith("disk.")) {
		return (
			!name.includes("/containerd-mount") && !name.includes("/buildkit-mount")
		);
	}
	return true;
}

/**
 * groupSensorSeries группирует серии по категориям и сортирует по подписи,
 * а не по внутреннему имени.
 */
export function groupSensorSeries(
	names: string[],
	smart: SensorSmart[] = [],
): SensorSeriesGroupInfo[] {
	const grouped = new Map<SensorSeriesGroup, SensorSeriesInfo[]>();
	for (const name of names) {
		if (!historySeriesVisible(name)) {
			continue;
		}
		const info = describeSeries(name, smart);
		const list = grouped.get(info.group);
		if (list === undefined) {
			grouped.set(info.group, [info]);
		} else {
			list.push(info);
		}
	}

	return groupOrder
		.map((group) => ({
			...group,
			items: (grouped.get(group.key) ?? []).sort((left, right) =>
				left.label.localeCompare(right.label, "ru"),
			),
		}))
		.filter((group) => group.items.length > 0);
}
