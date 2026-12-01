import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { getSession, invalidateSession } from "./session";

function jsonResponse(body: unknown, status = 200) {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

describe("session cache", () => {
	beforeEach(() => {
		invalidateSession();
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		vi.useRealTimers();
	});

	it("dedupes concurrent requests", async () => {
		const fetchMock = vi
			.fn()
			.mockResolvedValue(jsonResponse({ deviceName: "Pixel" }));
		vi.stubGlobal("fetch", fetchMock);

		const [first, second] = await Promise.all([getSession(), getSession()]);

		expect(first).toEqual({ deviceName: "Pixel" });
		expect(second).toBe(first);
		expect(fetchMock).toHaveBeenCalledTimes(1);
	});

	it("reuses the cached session until it is invalidated", async () => {
		const fetchMock = vi
			.fn()
			.mockResolvedValue(jsonResponse({ deviceName: "Pixel" }));
		vi.stubGlobal("fetch", fetchMock);

		await getSession();
		await getSession();
		expect(fetchMock).toHaveBeenCalledTimes(1);

		invalidateSession();
		await getSession();
		expect(fetchMock).toHaveBeenCalledTimes(2);
	});

	it("expires the cache after the TTL", async () => {
		vi.useFakeTimers();
		vi.setSystemTime(0);

		const fetchMock = vi
			.fn()
			.mockResolvedValue(jsonResponse({ deviceName: "Pixel" }));
		vi.stubGlobal("fetch", fetchMock);

		await getSession();
		vi.setSystemTime(8_001);
		await getSession();

		expect(fetchMock).toHaveBeenCalledTimes(2);
	});
});
