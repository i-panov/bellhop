// Чистые помощники service worker'а: ни Cache API, ни ServiceWorkerGlobalScope.
// Их импортируют и sw.ts, и тесты, поэтому здесь только функции над строками
// и объектами — без побочных эффектов.

export const STATIC_CACHE_NAME = "bellhop-static-v1";
export const STATIC_CACHE_MAX_ENTRIES = 60;
export const STATIC_CACHE_MAX_AGE_SECONDS = 7 * 24 * 60 * 60;

// Навигация ждёт сеть не дольше трёх секунд, затем отдаёт оболочку из precache.
export const NAVIGATION_TIMEOUT_MS = 3000;

// workbox-precaching кладёт index.html под этим URL (относительно scope).
export const APP_SHELL_URL = "index.html";

export const PUSH_NOTIFICATION_TAG = "bellhop-run";
const PUSH_ICON_URL = "/icon-192.png";
const DEFAULT_PUSH_TITLE = "Bellhop";
const DEFAULT_PUSH_URL = "/";

const API_PREFIX = "/api";
const ASSET_PATH_PATTERN =
	/^\/(?:assets\/|icon-[a-z0-9-]+\.png$|apple-touch-icon\.png$|favicon\.ico$)/i;
const FONT_PATH_PATTERN = /\.(?:woff2?|ttf|otf)$/i;

export type PushPayload = {
	title: string;
	body: string;
	url: string;
};

// /api и /api/... — всегда сеть и никогда кэш: ответы зависят от cookie.
function isApiPath(pathname: string): boolean {
	return pathname === API_PREFIX || pathname.startsWith(`${API_PREFIX}/`);
}

// Решение «это переход по приложению»: только mode === "navigate" получает
// network-first и офлайн-фолбэк на оболочку.
export function isNavigationRequest(mode: string | undefined): boolean {
	return mode === "navigate";
}

// Статика Vite (/assets/*), иконки и шрифты кэшируются stale-while-revalidate.
export function isCacheableAsset(pathname: string): boolean {
	if (pathname === "" || isApiPath(pathname)) {
		return false;
	}
	return ASSET_PATH_PATTERN.test(pathname) || FONT_PATH_PATTERN.test(pathname);
}

function parseJson(raw: string): unknown {
	try {
		return JSON.parse(raw) as unknown;
	} catch {
		return;
	}
}

function asRecord(value: unknown): Record<string, unknown> {
	if (typeof value === "object" && value !== null) {
		return value as Record<string, unknown>;
	}
	return {};
}

function readText(
	record: Record<string, unknown>,
	key: string,
): string | undefined {
	const value = record[key];
	if (typeof value !== "string") {
		return;
	}
	const text = value.trim();
	return text === "" ? undefined : text;
}

// Push приходит как JSON-строка (data.text()) или уже разобранным объектом.
// Битый JSON и отсутствующие поля не должны ломать показ уведомления.
export function parsePushPayload(raw: unknown): PushPayload {
	const data = typeof raw === "string" ? parseJson(raw) : raw;
	const record = asRecord(data);
	return {
		title: readText(record, "title") ?? DEFAULT_PUSH_TITLE,
		body: readText(record, "body") ?? "",
		url: readText(record, "url") ?? DEFAULT_PUSH_URL,
	};
}

// TS 6 lib.dom не объявляет renotify, хотя Notification API его поддерживает.
export type RunNotificationOptions = NotificationOptions & {
	renotify: boolean;
};

// Тег фиксирован: новое уведомление о прогоне заменяет предыдущее, а не
// копится стопкой. renotify выключен, чтобы замена не вибрировала повторно.
export function buildNotificationOptions(
	payload: PushPayload,
): RunNotificationOptions {
	return {
		body: payload.body,
		icon: PUSH_ICON_URL,
		badge: PUSH_ICON_URL,
		data: { url: payload.url },
		tag: PUSH_NOTIFICATION_TAG,
		renotify: false,
	};
}

// data уведомления приходит из внешнего мира: доверяем только строке url.
export function readNotificationUrl(data: unknown): string {
	return readText(asRecord(data), "url") ?? DEFAULT_PUSH_URL;
}

// Клик по уведомлению не должен уводить за пределы приложения: чужой origin
// схлопывается в корень.
export function resolveSameOriginUrl(raw: string, origin: string): string {
	const root = new URL("/", origin).href;
	try {
		const url = new URL(raw, origin);
		return url.origin === new URL(origin).origin ? url.href : root;
	} catch {
		return root;
	}
}

export function isSkipWaitingMessage(data: unknown): boolean {
	return asRecord(data).type === "SKIP_WAITING";
}
