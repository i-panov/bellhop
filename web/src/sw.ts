/// <reference lib="webworker" />

import { clientsClaim } from "workbox-core";
import { ExpirationPlugin } from "workbox-expiration";
import {
	cleanupOutdatedCaches,
	matchPrecache,
	precacheAndRoute,
} from "workbox-precaching";
import { registerRoute } from "workbox-routing";
import { StaleWhileRevalidate } from "workbox-strategies";

import {
	APP_SHELL_URL,
	buildNotificationOptions,
	isCacheableAsset,
	isNavigationRequest,
	isSkipWaitingMessage,
	NAVIGATION_TIMEOUT_MS,
	parsePushPayload,
	readNotificationUrl,
	resolveSameOriginUrl,
	STATIC_CACHE_MAX_AGE_SECONDS,
	STATIC_CACHE_MAX_ENTRIES,
	STATIC_CACHE_NAME,
} from "./sw-helpers";

declare let self: ServiceWorkerGlobalScope & {
	__WB_MANIFEST: Array<{ url: string; revision?: string }>;
};

precacheAndRoute(self.__WB_MANIFEST);
cleanupOutdatedCaches();
clientsClaim();

// Первая установка активируется сразу — иначе офлайн не заработает без
// перезапуска вкладки. Обновление ждёт SKIP_WAITING от баннера: тихая
// активация перезагрузила бы открытую страницу без ведома пользователя.
self.addEventListener("install", (event) => {
	if (self.registration.active === null) {
		event.waitUntil(self.skipWaiting());
	}
});

self.addEventListener("message", (event) => {
	const data = event.data as unknown;
	if (isSkipWaitingMessage(data)) {
		void self.skipWaiting();
	}
});

async function fetchWithTimeout(
	request: Request,
	timeoutMs: number,
): Promise<Response> {
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), timeoutMs);
	try {
		return await fetch(request, { signal: controller.signal });
	} finally {
		clearTimeout(timer);
	}
}

// Навигация: сеть с таймаутом, при обрыве — precached-оболочка приложения.
// Ответы /api сюда не попадают: это HTML-переходы, и они не кэшируются.
async function handleNavigation(request: Request): Promise<Response> {
	try {
		return await fetchWithTimeout(request, NAVIGATION_TIMEOUT_MS);
	} catch {
		const shell = await matchPrecache(APP_SHELL_URL);
		return shell ?? Response.error();
	}
}

registerRoute(
	({ request }) => isNavigationRequest(request.mode),
	({ request }) => handleNavigation(request),
);

// Статика: stale-while-revalidate с ограничением по количеству и возрасту,
// чтобы кэш не рос бесконечно на долгоживущей установке.
registerRoute(
	({ request, url }) =>
		request.method === "GET" &&
		url.origin === self.location.origin &&
		isCacheableAsset(url.pathname),
	new StaleWhileRevalidate({
		cacheName: STATIC_CACHE_NAME,
		plugins: [
			new ExpirationPlugin({
				maxEntries: STATIC_CACHE_MAX_ENTRIES,
				maxAgeSeconds: STATIC_CACHE_MAX_AGE_SECONDS,
			}),
		],
	}),
);

// /api/* намеренно не зарегистрирован: запросы уходят в сеть как есть, без
// respondWith, поэтому ни ответы API, ни SSE-потоки не проходят через кэш.

async function showRunNotification(raw: string | undefined): Promise<void> {
	const payload = parsePushPayload(raw);
	await self.registration.showNotification(
		payload.title,
		buildNotificationOptions(payload),
	);
}

self.addEventListener("push", (event) => {
	event.waitUntil(showRunNotification(event.data?.text()));
});

async function focusOrOpenWindow(data: unknown): Promise<void> {
	const target = resolveSameOriginUrl(
		readNotificationUrl(data),
		self.location.origin,
	);
	const windows = await self.clients.matchAll({
		type: "window",
		includeUncontrolled: true,
	});
	for (const client of windows) {
		if (new URL(client.url).origin !== new URL(target).origin) {
			continue;
		}
		const focused = await client.focus();
		if (focused.url !== target) {
			try {
				await focused.navigate(target);
			} catch {
				// Клиент мог закрыться между matchAll и navigate — окно уже
				// сфокусировано, навигация не критична.
			}
		}
		return;
	}
	await self.clients.openWindow(target);
}

self.addEventListener("notificationclick", (event) => {
	event.notification.close();
	event.waitUntil(focusOrOpenWindow(event.notification.data as unknown));
});
