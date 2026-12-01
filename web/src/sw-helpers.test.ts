import { describe, expect, it } from "vitest";

import {
	buildNotificationOptions,
	isCacheableAsset,
	isNavigationRequest,
	isSkipWaitingMessage,
	PUSH_NOTIFICATION_TAG,
	parsePushPayload,
	readNotificationUrl,
	resolveSameOriginUrl,
} from "./sw-helpers";

const ORIGIN = "https://bellhop.test";

describe("service worker helpers", () => {
	it("treats only navigate mode as an app shell request", () => {
		expect(isNavigationRequest("navigate")).toBe(true);
		expect(isNavigationRequest("cors")).toBe(false);
		expect(isNavigationRequest("no-cors")).toBe(false);
		expect(isNavigationRequest(undefined)).toBe(false);
	});

	it("matches built assets, icons and fonts", () => {
		expect(isCacheableAsset("/assets/index-abc123.js")).toBe(true);
		expect(isCacheableAsset("/assets/index-abc123.css")).toBe(true);
		expect(isCacheableAsset("/icon-192.png")).toBe(true);
		expect(isCacheableAsset("/icon-maskable-512.png")).toBe(true);
		expect(isCacheableAsset("/apple-touch-icon.png")).toBe(true);
		expect(isCacheableAsset("/fonts/inter.woff2")).toBe(true);
		expect(isCacheableAsset("/fonts/inter.ttf")).toBe(true);
	});

	it("never caches api responses or page urls", () => {
		expect(isCacheableAsset("/api/session")).toBe(false);
		expect(isCacheableAsset("/api/runs/7/stream")).toBe(false);
		expect(isCacheableAsset("/")).toBe(false);
		expect(isCacheableAsset("/scripts")).toBe(false);
		expect(isCacheableAsset("/manifest.webmanifest")).toBe(false);
		expect(isCacheableAsset("/sw.js")).toBe(false);
	});

	it("fills push payload defaults for missing fields", () => {
		expect(parsePushPayload(undefined)).toEqual({
			title: "Bellhop",
			body: "",
			url: "/",
		});
		expect(parsePushPayload({})).toEqual({
			title: "Bellhop",
			body: "",
			url: "/",
		});
		expect(
			parsePushPayload({ title: "Прогон", body: "Готово", url: "/runs/7" }),
		).toEqual({ title: "Прогон", body: "Готово", url: "/runs/7" });
	});

	it("parses a JSON push string and survives broken JSON", () => {
		expect(
			parsePushPayload('{"title":"Прогон","body":"Готово","url":"/runs/7"}'),
		).toEqual({ title: "Прогон", body: "Готово", url: "/runs/7" });
		expect(parsePushPayload("{not json")).toEqual({
			title: "Bellhop",
			body: "",
			url: "/",
		});
	});

	it("keeps the run tag so a new run replaces the previous notification", () => {
		const options = buildNotificationOptions(
			parsePushPayload({ title: "Прогон" }),
		);

		expect(options.tag).toBe(PUSH_NOTIFICATION_TAG);
		expect(options.tag).toBe("bellhop-run");
		expect(options.renotify).toBe(false);
		expect(options.icon).toBe("/icon-192.png");
		expect(options.badge).toBe("/icon-192.png");
		expect(options.data).toEqual({ url: "/" });
	});

	it("reads the notification target and clamps foreign origins", () => {
		expect(readNotificationUrl({ url: "/runs/7" })).toBe("/runs/7");
		expect(readNotificationUrl(null)).toBe("/");
		expect(resolveSameOriginUrl("/runs/7", ORIGIN)).toBe(
			"https://bellhop.test/runs/7",
		);
		expect(resolveSameOriginUrl("https://evil.test/x", ORIGIN)).toBe(
			"https://bellhop.test/",
		);
	});

	it("recognises the SKIP_WAITING message", () => {
		expect(isSkipWaitingMessage({ type: "SKIP_WAITING" })).toBe(true);
		expect(isSkipWaitingMessage({ type: "OTHER" })).toBe(false);
		expect(isSkipWaitingMessage("SKIP_WAITING")).toBe(false);
		expect(isSkipWaitingMessage(undefined)).toBe(false);
	});
});
