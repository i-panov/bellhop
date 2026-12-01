import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../api/session";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
	requestBody,
	requestUrl,
	stubFetch,
} from "../../test/apiHarness";

const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

type MonitoringOptions = {
	panel?: () => Response;
	setMetrics?: (body: unknown) => Response;
};

function noContent(): Response {
	return new Response(null, { status: 204 });
}

// monitoringServer — минимальный сервер экрана настроек: сессия, пустой
// список устройств, здоровье и период опроса метрик. Сохранённый период
// переживает PUT, чтобы проверить, что контрол показывает состояние сервера.
function monitoringServer(options: MonitoringOptions = {}): FetchHandler {
	let saved = 5;
	return (url, init) => {
		const method = init?.method ?? "GET";
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel", deviceId: 1 });
		}
		if (url === "/api/devices") {
			return jsonResponse([]);
		}
		if (url === "/api/health") {
			return jsonResponse({ status: "ok", version: "1.4.2" });
		}
		if (url === "/api/settings" && method === "GET") {
			return options.panel?.() ?? jsonResponse({ metricsIntervalSec: saved });
		}
		if (url === "/api/settings/metrics" && method === "PUT") {
			const body = requestBody(init) as { intervalSec?: number } | undefined;
			const response = options.setMetrics?.(body) ?? noContent();
			if (response.status === 204 && typeof body?.intervalSec === "number") {
				saved = body.intervalSec;
			}
			return response;
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};
}

type RequestRecord = { url: string; method: string; body: unknown };

function requests(fetchMock: ReturnType<typeof stubFetch>): RequestRecord[] {
	return fetchMock.mock.calls.map(([input, init]) => ({
		url: requestUrl(input),
		method: init?.method ?? "GET",
		body: requestBody(init),
	}));
}

beforeEach(() => {
	invalidateSession();
	webauthn.startRegistration.mockReset();
	webauthn.startAuthentication.mockReset();
	Reflect.deleteProperty(navigator, "serviceWorker");
});

afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	Reflect.deleteProperty(navigator, "serviceWorker");
});

describe("settings monitoring interval", () => {
	it("loads the interval and saves the new one", async () => {
		const fetchMock = stubFetch(monitoringServer());
		await renderAt("/settings");

		expect(await screen.findByRole("radio", { name: "5" })).toBeChecked();

		fireEvent.click(screen.getByRole("radio", { name: "10" }));

		await waitFor(() =>
			expect(
				requests(fetchMock).find(
					(request) =>
						request.url === "/api/settings/metrics" && request.method === "PUT",
				)?.body,
			).toEqual({ intervalSec: 10 }),
		);
		expect(await screen.findByText("Сохранено")).toBeInTheDocument();
		expect(screen.getByRole("radio", { name: "10" })).toBeChecked();
		expect(screen.getByRole("radio", { name: "5" })).not.toBeChecked();
	});

	it("reverts the interval and shows the error on 422", async () => {
		stubFetch(
			monitoringServer({
				setMetrics: () =>
					jsonResponse(
						{
							code: "invalid_interval",
							message: "intervalSec must be one of 2, 5",
						},
						422,
					),
			}),
		);
		await renderAt("/settings");

		fireEvent.click(await screen.findByRole("radio", { name: "10" }));

		expect(
			await screen.findByText("Недопустимый интервал обновления"),
		).toBeInTheDocument();
		await waitFor(() =>
			expect(screen.getByRole("radio", { name: "5" })).toBeChecked(),
		);
		expect(screen.getByRole("radio", { name: "10" })).not.toBeChecked();
		expect(screen.queryByText("Сохранено")).toBeNull();
	});

	it("ignores unknown keys in the settings response", async () => {
		stubFetch(
			monitoringServer({
				panel: () =>
					jsonResponse({
						metricsIntervalSec: 30,
						betaFeature: true,
						theme: "dark",
					}),
			}),
		);
		await renderAt("/settings");

		expect(await screen.findByRole("radio", { name: "30" })).toBeChecked();
		expect(screen.getByRole("radio", { name: "5" })).not.toBeChecked();
		expect(screen.queryByRole("alert")).toBeNull();
	});
});
