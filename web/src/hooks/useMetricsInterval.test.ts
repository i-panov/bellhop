import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../api/session";
import {
	jsonResponse,
	requestBody,
	requestUrl,
	stubFetch,
} from "../test/apiHarness";
import { FakeEventSource } from "../test/fakeEventSource";
import { LiveProvider } from "./useLiveEvents";
import { useMetricsInterval } from "./useMetricsInterval";

function metricsServer(
	options: {
		saved?: { value: number };
		panel?: () => Response;
		setMetrics?: (body: unknown) => Response;
	} = {},
) {
	const saved = options.saved ?? { value: 5 };
	return stubFetch((url, init) => {
		const method = init?.method ?? "GET";
		if (url === "/api/runs/active") {
			return jsonResponse([]);
		}
		if (url === "/api/settings" && method === "GET") {
			return (
				options.panel?.() ?? jsonResponse({ metricsIntervalSec: saved.value })
			);
		}
		if (url === "/api/settings/metrics" && method === "PUT") {
			const body = requestBody(init) as { intervalSec?: number } | undefined;
			const response =
				options.setMetrics?.(body) ?? new Response(null, { status: 204 });
			if (response.status === 204 && typeof body?.intervalSec === "number") {
				saved.value = body.intervalSec;
			}
			return response;
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function eventsSource(): FakeEventSource {
	return FakeEventSource.require("/api/stream/events");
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
});

describe("useMetricsInterval", () => {
	it("загружает интервал и оптимистично применяет новый", async () => {
		const fetchMock = metricsServer();
		const { result } = renderHook(() => useMetricsInterval(), {
			wrapper: LiveProvider,
		});

		await waitFor(() => expect(result.current.value).toBe(5));
		expect(result.current.loading).toBe(false);
		expect(result.current.loadError).toBeNull();

		act(() => result.current.select(10));
		// Оптимистичный выбор виден сразу, до ответа сервера.
		expect(result.current.value).toBe(10);

		await waitFor(() => expect(result.current.saved).toBe(true));
		expect(result.current.saveError).toBeNull();
		const puts = fetchMock.mock.calls.filter(
			([input, init]) =>
				requestUrl(input) === "/api/settings/metrics" && init?.method === "PUT",
		);
		expect(puts).toHaveLength(1);
		expect(requestBody(puts[0]?.[1])).toEqual({ intervalSec: 10 });
	});

	it("показывает ошибку загрузки и повторяет запрос по retry", async () => {
		let attempts = 0;
		metricsServer({
			panel: () => {
				attempts += 1;
				return attempts === 1
					? jsonResponse({ code: "internal", message: "boom" }, 500)
					: jsonResponse({ metricsIntervalSec: 5 });
			},
		});
		const { result } = renderHook(() => useMetricsInterval(), {
			wrapper: LiveProvider,
		});

		await waitFor(() => expect(result.current.loadError).not.toBeNull());
		expect(result.current.loadError).toBe(
			"Что-то пошло не так, попробуйте позже",
		);
		expect(result.current.value).toBeNull();

		act(() => result.current.retry());

		await waitFor(() => expect(result.current.value).toBe(5));
		expect(result.current.loadError).toBeNull();
		expect(result.current.loading).toBe(false);
	});

	it("откатывает выбор к серверному значению при ошибке сохранения", async () => {
		metricsServer({
			setMetrics: () =>
				jsonResponse(
					{
						code: "invalid_interval",
						message: "intervalSec must be one of 2, 5",
					},
					422,
				),
		});
		const { result } = renderHook(() => useMetricsInterval(), {
			wrapper: LiveProvider,
		});

		await waitFor(() => expect(result.current.value).toBe(5));

		act(() => result.current.select(10));
		expect(result.current.value).toBe(10);

		await waitFor(() => expect(result.current.saveError).not.toBeNull());
		expect(result.current.saveError).toBe("Недопустимый интервал обновления");
		// Откат к последнему подтверждённому сервером значению.
		expect(result.current.value).toBe(5);
		expect(result.current.saved).toBe(false);
		expect(result.current.busy).toBe(false);
	});

	it("применяет внешнее settings_changed и перечитывает период", async () => {
		const saved = { value: 5 };
		metricsServer({ saved });
		const { result } = renderHook(() => useMetricsInterval(), {
			wrapper: LiveProvider,
		});

		await waitFor(() => expect(result.current.value).toBe(5));

		// Настройку поменяли на другом устройстве: сервер уже отдаёт 30.
		saved.value = 30;
		act(() =>
			eventsSource().emit("settings_changed", { metricsIntervalSec: 30 }),
		);

		await waitFor(() => expect(result.current.value).toBe(30));
		expect(result.current.loadError).toBeNull();
	});
});
