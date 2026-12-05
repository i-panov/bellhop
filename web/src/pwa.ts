// Регистрация service worker'а и управление обновлением.
//
// Первая установка не показывает баннер: контроллера ещё нет и обновлять
// нечего. Когда новая версия установилась поверх работающей, страница узнаёт
// об этом через событие UPDATE_AVAILABLE_EVENT и только по нажатию
// «Обновить» отправляет SKIP_WAITING и перезагружается — тихой перезагрузки
// без действия пользователя быть не должно.

export const UPDATE_AVAILABLE_EVENT = "bellhop:update-available";

const SERVICE_WORKER_URL = "/sw.js";
const SERVICE_WORKER_SCOPE = "/";

let activeRegistration: ServiceWorkerRegistration | undefined;
let reloadWhenControllerChanges = false;

function whenLoaded(): Promise<void> {
	if (document.readyState === "complete") {
		return Promise.resolve();
	}
	return new Promise((resolve) => {
		window.addEventListener("load", () => resolve(), { once: true });
	});
}

function onControllerChange(): void {
	if (!reloadWhenControllerChanges) {
		return;
	}
	reloadWhenControllerChanges = false;
	window.location.reload();
}

function watchForUpdates(registration: ServiceWorkerRegistration): void {
	registration.addEventListener("updatefound", () => {
		const worker = registration.installing;
		if (worker === null) {
			return;
		}
		worker.addEventListener("statechange", () => {
			if (worker.state !== "installed") {
				return;
			}
			// Без контроллера это первая установка, а не обновление.
			if (!navigator.serviceWorker.controller) {
				return;
			}
			window.dispatchEvent(new Event(UPDATE_AVAILABLE_EVENT));
		});
	});
}

export function registerServiceWorker(): Promise<ServiceWorkerRegistration | null> {
	if (!import.meta.env.PROD || !("serviceWorker" in navigator)) {
		return Promise.resolve(null);
	}
	return whenLoaded()
		.then(() =>
			navigator.serviceWorker.register(SERVICE_WORKER_URL, {
				scope: SERVICE_WORKER_SCOPE,
			}),
		)
		.then((registration) => {
			activeRegistration = registration;
			watchForUpdates(registration);
			// Новый воркер мог установиться до загрузки страницы: updatefound
			// уже не придёт, а баннер обновиться должен.
			if (
				registration.waiting !== null &&
				navigator.serviceWorker.controller !== null
			) {
				window.dispatchEvent(new Event(UPDATE_AVAILABLE_EVENT));
			}
			// Долгоживущая установленная PWA иначе не узнает о новой версии.
			document.addEventListener("visibilitychange", () => {
				if (!document.hidden) {
					void registration.update();
				}
			});
			navigator.serviceWorker.addEventListener(
				"controllerchange",
				onControllerChange,
			);
			return registration;
		})
		.catch((error: unknown) => {
			console.error("Не удалось зарегистрировать service worker", error);
			return null;
		});
}

// Вызывается баннером обновления по кнопке «Обновить».
export function applyUpdate(): void {
	const waiting = activeRegistration?.waiting;
	if (waiting) {
		reloadWhenControllerChanges = true;
		waiting.postMessage({ type: "SKIP_WAITING" });
		return;
	}
	// Новый воркер уже активировался сам — остаётся перезагрузить страницу.
	window.location.reload();
}
