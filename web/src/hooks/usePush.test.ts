import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	jsonResponse,
	requestBody,
	requestUrl,
	stubFetch,
} from "../test/apiHarness";
import {
	disablePush,
	enablePush,
	notificationPermission,
	PushError,
	pushSupported,
} from "./usePush";

const deniedPattern = /запрещены/i;

function stubServiceWorker(registration: unknown) {
	Object.defineProperty(navigator, "serviceWorker", {
		configurable: true,
		value: { ready: Promise.resolve(registration) },
	});
}

beforeEach(() => {
	Reflect.deleteProperty(navigator, "serviceWorker");
	Reflect.deleteProperty(window, "Notification");
	Reflect.deleteProperty(window, "PushManager");
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	Reflect.deleteProperty(navigator, "serviceWorker");
});

describe("usePush helpers", () => {
	it("reports an unsupported browser when PushManager is missing", () => {
		expect(pushSupported()).toBe(false);
		expect(notificationPermission()).toBe("unsupported");
	});

	it("enablePush fails with a specific error when permission is denied", async () => {
		stubServiceWorker({ pushManager: {} });
		vi.stubGlobal("PushManager", class PushManager {});
		vi.stubGlobal("Notification", {
			permission: "default",
			requestPermission: vi.fn().mockResolvedValue("denied"),
		});

		await expect(enablePush()).rejects.toBeInstanceOf(PushError);
		await expect(enablePush()).rejects.toThrow(deniedPattern);
	});

	it("disablePush deletes the endpoint before unsubscribing", async () => {
		const endpoint = "https://push.example/old";
		const unsubscribe = vi.fn().mockResolvedValue(true);
		stubServiceWorker({
			pushManager: {
				getSubscription: vi.fn().mockResolvedValue({ endpoint, unsubscribe }),
			},
		});
		vi.stubGlobal("PushManager", class PushManager {});
		vi.stubGlobal("Notification", {
			permission: "granted",
			requestPermission: vi.fn(),
		});
		const fetchMock = stubFetch((url, init) =>
			url === "/api/push/subscribe" && init?.method === "DELETE"
				? new Response(null, { status: 204 })
				: jsonResponse({ code: "not_found", message: "not found" }, 404),
		);

		await disablePush();

		expect(fetchMock).toHaveBeenCalledTimes(1);
		const [input, init] = fetchMock.mock.calls[0] ?? [];
		expect(requestUrl(input)).toBe("/api/push/subscribe");
		expect(init?.method).toBe("DELETE");
		expect(requestBody(init)).toEqual({ endpoint });
		expect(unsubscribe).toHaveBeenCalledTimes(1);
	});
});
