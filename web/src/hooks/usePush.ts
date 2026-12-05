import { useCallback, useEffect, useState } from "react";

import { api } from "../api/client";

export type NotificationPermissionState =
	| NotificationPermission
	| "unsupported";

export type PushErrorCode =
	| "unsupported"
	| "permission_denied"
	| "subscription_failed";

// PushError — клиентская, а не серверная ошибка: экран показывает её текст
// как есть, а ApiError уходит в humanizeError.
export class PushError extends Error {
	readonly code: PushErrorCode;

	constructor(code: PushErrorCode, message: string) {
		super(message);
		this.name = "PushError";
		this.code = code;
	}
}

export type PushState = {
	supported: boolean;
	permission: NotificationPermissionState;
	subscribed: boolean;
	enablePush: () => Promise<void>;
	disablePush: () => Promise<void>;
};

// pushSupported проверяет все три API, без которых WebPush не работает.
// На iOS это ещё и признак «не установлено на домашний экран».
export function pushSupported(): boolean {
	if (typeof window === "undefined" || typeof navigator === "undefined") {
		return false;
	}
	return (
		"Notification" in window &&
		"serviceWorker" in navigator &&
		"PushManager" in window
	);
}

export function notificationPermission(): NotificationPermissionState {
	if (typeof window === "undefined" || !("Notification" in window)) {
		return "unsupported";
	}
	return Notification.permission;
}

// urlBase64ToBytes декодирует VAPID-ключ из base64url в BufferSource —
// именно в таком виде PushManager ждёт applicationServerKey.
function urlBase64ToBytes(value: string): Uint8Array<ArrayBuffer> {
	const padded = `${value}${"=".repeat((4 - (value.length % 4)) % 4)}`;
	const normalized = padded.replaceAll("-", "+").replaceAll("_", "/");
	const raw = atob(normalized);
	const bytes = new Uint8Array(new ArrayBuffer(raw.length));
	for (let index = 0; index < raw.length; index += 1) {
		bytes[index] = raw.charCodeAt(index);
	}
	return bytes;
}

const serviceWorkerTimeoutMs = 5_000;

// withTimeout не даёт зависнуть на промисах, которые никогда не реджектятся:
// navigator.serviceWorker.ready ждёт регистрацию бесконечно (в dev-режиме её нет).
function withTimeout<T>(promise: Promise<T>, message: string): Promise<T> {
	return new Promise((resolve, reject) => {
		const timer = setTimeout(() => {
			reject(new PushError("subscription_failed", message));
		}, serviceWorkerTimeoutMs);
		promise.then(
			(value) => {
				clearTimeout(timer);
				resolve(value);
			},
			(error: unknown) => {
				clearTimeout(timer);
				reject(error instanceof Error ? error : new Error(String(error)));
			},
		);
	});
}

function readyRegistration(): Promise<ServiceWorkerRegistration> {
	return withTimeout(
		navigator.serviceWorker.ready,
		"Service worker не активировался — перезагрузите страницу и повторите",
	);
}

async function currentSubscription(): Promise<PushSubscription | null> {
	if (!pushSupported()) {
		return null;
	}
	try {
		const registration = await readyRegistration();
		return await registration.pushManager.getSubscription();
	} catch {
		// Подписка недоступна (нет регистрации, запрет браузера) — для UI это
		// просто «не подписан», а не ошибка загрузки экрана.
		return null;
	}
}

export async function enablePush(): Promise<void> {
	if (!pushSupported()) {
		throw new PushError(
			"unsupported",
			"Уведомления недоступны: браузер не поддерживает WebPush",
		);
	}
	const permission = await Notification.requestPermission();
	if (permission !== "granted") {
		throw new PushError(
			"permission_denied",
			"Уведомления запрещены — разрешите их в настройках браузера",
		);
	}

	const { publicKey } = await api.get<{ publicKey: string }>("/api/push/vapid");
	const registration = await readyRegistration();
	let subscription: PushSubscription;
	try {
		const existing = await registration.pushManager.getSubscription();
		subscription =
			existing ??
			(await registration.pushManager.subscribe({
				userVisibleOnly: true,
				applicationServerKey: urlBase64ToBytes(publicKey),
			}));
	} catch (cause) {
		throw new PushError(
			"subscription_failed",
			cause instanceof Error
				? `Не удалось подписаться на уведомления: ${cause.message}`
				: "Не удалось подписаться на уведомления",
		);
	}

	const serialized = subscription.toJSON();
	const p256dh = serialized.keys?.p256dh;
	const auth = serialized.keys?.auth;
	if (
		serialized.endpoint === undefined ||
		p256dh === undefined ||
		auth === undefined
	) {
		throw new PushError(
			"subscription_failed",
			"Браузер вернул неполную подписку на уведомления",
		);
	}
	// Повторная подписка того же браузера обновляет ключи на бэкенде,
	// поэтому существующую подписку тоже отправляем.
	await api.post<void>("/api/push/subscribe", {
		endpoint: serialized.endpoint,
		p256dh,
		auth,
	});
}

export async function disablePush(): Promise<void> {
	const subscription = await currentSubscription();
	if (subscription === null) {
		return;
	}
	// Сначала сообщаем серверу endpoint, затем гасим локальную подписку:
	// иначе удалить её на бэкенде будет уже нечем.
	await api.del<void>("/api/push/subscribe", {
		endpoint: subscription.endpoint,
	});
	await subscription.unsubscribe();
}

// usePush держит актуальные разрешение и факт подписки. Сами действия
// по-прежнему чистые функции: тесты и экран могут звать их напрямую.
export function usePush(): PushState {
	const [permission, setPermission] = useState<NotificationPermissionState>(
		() => notificationPermission(),
	);
	const [subscribed, setSubscribed] = useState(false);
	const supported = pushSupported();

	useEffect(() => {
		if (!supported) {
			return;
		}
		let active = true;
		const load = async () => {
			const subscription = await currentSubscription();
			if (active) {
				setSubscribed(subscription !== null);
			}
		};
		void load();
		return () => {
			active = false;
		};
	}, [supported]);

	const enable = useCallback(async () => {
		await enablePush();
		setPermission(notificationPermission());
		setSubscribed(true);
	}, []);

	const disable = useCallback(async () => {
		await disablePush();
		setSubscribed(false);
	}, []);

	return {
		supported,
		permission,
		subscribed,
		enablePush: enable,
		disablePush: disable,
	};
}
