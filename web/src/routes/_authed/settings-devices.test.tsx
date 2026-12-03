import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../api/session";
import type { Device } from "../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
	requestBody,
	requestUrl,
	stubFetch,
} from "../../test/apiHarness";
import { FakeEventSource } from "../../test/fakeEventSource";

const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

const pixel: Device = {
	id: 1,
	name: "Pixel",
	lastSeen: "2026-12-01T10:00:00Z",
	self: true,
};

const laptop: Device = {
	id: 2,
	name: "Laptop",
	lastSeen: "2026-11-30T08:30:00Z",
	self: false,
};

const authenticationBegin = {
	challengeId: "challenge-step",
	publicKey: { challenge: "auth-challenge" },
};

const authenticationCredential = {
	id: "cred-auth",
	rawId: "cred-auth",
	type: "public-key",
	response: {
		clientDataJSON: "data",
		authenticatorData: "auth-data",
		signature: "signature",
		userHandle: null,
	},
	clientExtensionResults: {},
};

function noContent(): Response {
	return new Response(null, { status: 204 });
}

type ServerOptions = {
	devices?: Device[];
	rename?: (id: number, name: string) => Response;
	revokeOthers?: (attempt: number) => Response;
};

function createServer(options: ServerOptions = {}): FetchHandler {
	let devices = [...(options.devices ?? [pixel, laptop])];
	let revokeOthersAttempts = 0;

	return (url, init) => {
		const method = init?.method ?? "GET";

		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel", deviceId: 1 });
		}
		if (url === "/api/runs/active") {
			return jsonResponse([]);
		}
		if (url === "/api/health") {
			return jsonResponse({ status: "ok", version: "1.4.2" });
		}
		if (url === "/api/settings" && method === "GET") {
			return jsonResponse({ metricsIntervalSec: 5 });
		}
		if (url === "/api/devices") {
			return jsonResponse(devices);
		}
		if (url.startsWith("/api/devices/") && method === "PATCH") {
			const id = Number(url.slice("/api/devices/".length));
			const body = requestBody(init) as { name?: unknown } | undefined;
			const name = typeof body?.name === "string" ? body.name : "";
			const response = options.rename?.(id, name) ?? noContent();
			if (response.status === 204) {
				devices = devices.map((device) =>
					device.id === id ? { ...device, name } : device,
				);
			}
			return response;
		}
		if (url === "/api/devices/revoke-others" && method === "POST") {
			revokeOthersAttempts += 1;
			const response =
				options.revokeOthers?.(revokeOthersAttempts) ??
				jsonResponse({
					revoked: devices.filter((device) => !device.self).length,
				});
			if (response.status === 200) {
				devices = devices.filter((device) => device.self);
			}
			return response;
		}
		if (url === "/api/stepup/begin") {
			return jsonResponse(authenticationBegin);
		}
		if (url === "/api/stepup/finish") {
			return noContent();
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};
}

type FetchMock = ReturnType<typeof stubFetch>;

function requests(fetchMock: FetchMock) {
	return fetchMock.mock.calls.map(([input, init]) => ({
		url: requestUrl(input),
		method: init?.method ?? "GET",
		body: requestBody(init),
	}));
}

function deviceRow(name: string): HTMLElement {
	return screen.getByRole("row", { name: new RegExp(name) });
}

function openRename(name: string) {
	fireEvent.click(
		within(deviceRow(name)).getByRole("button", { name: "Переименовать" }),
	);
}

function confirmRevokeOthers() {
	fireEvent.click(screen.getByRole("button", { name: "Отозвать остальные" }));
	return screen.findByRole("dialog").then((dialog) => {
		fireEvent.click(within(dialog).getByRole("button", { name: "Отозвать" }));
		return dialog;
	});
}

beforeEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
	webauthn.startAuthentication.mockReset();
	webauthn.startRegistration.mockReset();
});

afterEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("device management", () => {
	it("refetches panel settings when settings_changed arrives", async () => {
		const fetchMock = stubFetch(createServer());
		await renderAt("/settings");

		await screen.findByText("Laptop");
		const settingsCalls = () =>
			requests(fetchMock).filter(
				(request) =>
					request.url === "/api/settings" && request.method === "GET",
			).length;
		const before = settingsCalls();

		act(() =>
			FakeEventSource.require("/api/stream/events").emit("settings_changed", {
				metricsIntervalSec: 10,
			}),
		);

		await waitFor(() => expect(settingsCalls()).toBe(before + 1));
	});

	it("refetches the device list when devices_changed arrives", async () => {
		const fetchMock = stubFetch(createServer());
		await renderAt("/settings");

		await screen.findByText("Laptop");
		const deviceCalls = () =>
			requests(fetchMock).filter(
				(request) => request.url === "/api/devices" && request.method === "GET",
			).length;
		const before = deviceCalls();

		act(() =>
			FakeEventSource.require("/api/stream/events").emit("devices_changed", {
				action: "renamed",
				id: 2,
			}),
		);

		await waitFor(() => expect(deviceCalls()).toBe(before + 1));
	});

	it("renames a device inline with PATCH", async () => {
		const fetchMock = stubFetch(createServer());
		await renderAt("/settings");

		await screen.findByText("Laptop");
		openRename("Laptop");

		const input = screen.getByRole("textbox", {
			name: "Новое имя устройства «Laptop»",
		});
		fireEvent.change(input, { target: { value: "Рабочий ноутбук" } });
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		await waitFor(() =>
			expect(
				requests(fetchMock).find(
					(request) =>
						request.url === "/api/devices/2" && request.method === "PATCH",
				)?.body,
			).toEqual({ name: "Рабочий ноутбук" }),
		);
		expect(await screen.findByText("Рабочий ноутбук")).toBeInTheDocument();
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("keeps the editor and shows the validation message on 422", async () => {
		stubFetch(
			createServer({
				rename: () =>
					jsonResponse(
						{
							code: "invalid_device_name",
							message: "invalid device name",
						},
						422,
					),
			}),
		);
		await renderAt("/settings");

		await screen.findByText("Laptop");
		openRename("Laptop");
		fireEvent.change(
			screen.getByRole("textbox", {
				name: "Новое имя устройства «Laptop»",
			}),
			{ target: { value: "  " } },
		);
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		expect(
			await screen.findByText("Недопустимое имя устройства"),
		).toBeInTheDocument();
		expect(
			screen.getByRole("textbox", { name: "Новое имя устройства «Laptop»" }),
		).toBeInTheDocument();
	});

	it("closes the editor and refreshes the list when the device is gone", async () => {
		const fetchMock = stubFetch(
			createServer({
				rename: () =>
					jsonResponse({ code: "not_found", message: "not found" }, 404),
			}),
		);
		await renderAt("/settings");

		await screen.findByText("Laptop");
		openRename("Laptop");
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		await waitFor(() =>
			expect(
				screen.queryByRole("textbox", {
					name: "Новое имя устройства «Laptop»",
				}),
			).not.toBeInTheDocument(),
		);
		expect(
			requests(fetchMock).filter(
				(request) => request.url === "/api/devices" && request.method === "GET",
			).length,
		).toBeGreaterThan(1);
	});

	it("revokes other devices through step-up and reports the count", async () => {
		webauthn.startAuthentication.mockResolvedValue(authenticationCredential);
		const fetchMock = stubFetch(
			createServer({
				revokeOthers: (attempt) =>
					attempt === 1
						? jsonResponse(
								{ code: "step_up_required", message: "step-up required" },
								403,
							)
						: jsonResponse({ revoked: 1 }),
			}),
		);
		await renderAt("/settings");

		await screen.findByText("Laptop");
		const dialog = await confirmRevokeOthers();
		expect(
			within(dialog).getByText("Отозвать остальные устройства?"),
		).toBeInTheDocument();

		await waitFor(() =>
			expect(
				requests(fetchMock).filter(
					(request) =>
						request.url === "/api/devices/revoke-others" &&
						request.method === "POST",
				),
			).toHaveLength(2),
		);
		expect(await screen.findByText("Отозвано: 1")).toBeInTheDocument();
		expect(
			requests(fetchMock)
				.filter((request) => request.url.startsWith("/api/stepup/"))
				.map((request) => `${request.method} ${request.url}`),
		).toEqual(["POST /api/stepup/begin", "POST /api/stepup/finish"]);
		await waitFor(() =>
			expect(screen.queryByText("Laptop")).not.toBeInTheDocument(),
		);
	});

	it("says there are no other devices when zero were revoked", async () => {
		stubFetch(
			createServer({
				devices: [pixel],
				revokeOthers: () => jsonResponse({ revoked: 0 }),
			}),
		);
		await renderAt("/settings");

		await waitFor(() => expect(deviceRow("Pixel")).toBeInTheDocument());
		await confirmRevokeOthers();

		expect(await screen.findByText("Других устройств нет")).toBeInTheDocument();
	});
});
