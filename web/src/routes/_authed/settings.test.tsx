import { fireEvent, screen, waitFor, within } from "@testing-library/react";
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

const registrationBegin = {
	challengeId: "challenge-reg",
	publicKey: { challenge: "reg-challenge", rp: { name: "Bellhop" } },
};

const authenticationBegin = {
	challengeId: "challenge-step",
	publicKey: { challenge: "auth-challenge" },
};

const registrationCredential = {
	id: "cred-reg",
	rawId: "cred-reg",
	type: "public-key",
	response: { clientDataJSON: "data", attestationObject: "attestation" },
	clientExtensionResults: {},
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

const ruDatePattern = /\d{2}\.\d{2}\.\d{4}/;
const noPasskeyPattern = /сначала добавьте passkey/i;
const httpsHintPattern = /доступно только по HTTPS на домене/i;
const iosHintPattern = /на iOS добавляйте PWA на домашний экран/i;

const vapidKey = "AQIDBA";
const pushEndpoint = "https://push.example/sub-1";

function noContent(): Response {
	return new Response(null, { status: 204 });
}

// optionalResponse отвечает за необязательные ветки: здоровье, passkey и push.
// Вынесено из диспетчера, чтобы его сложность не росла с каждой подсистемой.
function optionalResponse(
	options: ServerOptions,
	url: string,
): Response | null {
	if (url === "/api/health") {
		return (
			options.health?.() ?? jsonResponse({ status: "ok", version: "1.4.2" })
		);
	}
	if (url === "/api/auth/passkey/register/begin") {
		return options.registerBegin?.() ?? jsonResponse(registrationBegin);
	}
	if (url === "/api/auth/passkey/register/finish") {
		return noContent();
	}
	if (url === "/api/stepup/begin") {
		return options.stepUpBegin?.() ?? jsonResponse(authenticationBegin);
	}
	if (url === "/api/stepup/finish") {
		return noContent();
	}
	if (url === "/api/push/vapid") {
		return options.vapid?.() ?? jsonResponse({ publicKey: vapidKey });
	}
	if (url === "/api/push/subscribe") {
		return noContent();
	}
	return null;
}

type ServerOptions = {
	devices?: Device[];
	sessionName?: string;
	hasPasskey?: boolean;
	revoke?: (id: number, attempt: number) => Response;
	registerBegin?: () => Response;
	stepUpBegin?: () => Response;
	vapid?: () => Response;
	health?: () => Response;
};

function createServer(options: ServerOptions = {}) {
	let devices = [...(options.devices ?? [pixel, laptop])];
	let revokeAttempts = 0;

	const handler: FetchHandler = (url, init) => {
		const method = init?.method ?? "GET";

		if (url === "/api/session") {
			return method === "DELETE"
				? noContent()
				: jsonResponse({
						deviceName: options.sessionName ?? "Pixel",
						deviceId: 1,
						hasPasskey: options.hasPasskey ?? false,
					});
		}
		if (url === "/api/devices") {
			return jsonResponse(devices);
		}
		if (url.startsWith("/api/devices/") && method === "DELETE") {
			const id = Number(url.slice("/api/devices/".length));
			revokeAttempts += 1;
			const response = options.revoke?.(id, revokeAttempts) ?? noContent();
			if (response.status === 204) {
				devices = devices.filter((device) => device.id !== id);
			}
			return response;
		}
		if (url === "/api/settings" && method === "GET") {
			return jsonResponse({ metricsIntervalSec: 5 });
		}
		const optional = optionalResponse(options, url);
		if (optional !== null) {
			return optional;
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};

	return handler;
}

type FetchMock = ReturnType<typeof stubFetch>;

type RequestRecord = {
	url: string;
	method: string;
	body: unknown;
};

function requests(fetchMock: FetchMock): RequestRecord[] {
	return fetchMock.mock.calls.map(([input, init]) => ({
		url: requestUrl(input),
		method: init?.method ?? "GET",
		body: requestBody(init),
	}));
}

function deviceRow(name: string): HTMLElement {
	return screen.getByRole("row", { name: new RegExp(name) });
}

function clickRevoke(name: string) {
	fireEvent.click(
		within(deviceRow(name)).getByRole("button", { name: "Отозвать" }),
	);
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

describe("settings screen", () => {
	it("renders devices, marks the current one and revokes with DELETE", async () => {
		const fetchMock = stubFetch(createServer());
		await renderAt("/settings");

		expect(await screen.findByText("Laptop")).toBeInTheDocument();
		expect(deviceRow("Pixel")).toBeInTheDocument();
		expect(screen.getByText("это устройство")).toBeInTheDocument();
		expect(
			within(deviceRow("Laptop")).getByText(ruDatePattern),
		).toBeInTheDocument();

		clickRevoke("Laptop");

		await waitFor(() =>
			expect(
				requests(fetchMock).filter(
					(request) =>
						request.url === "/api/devices/2" && request.method === "DELETE",
				),
			).toHaveLength(1),
		);
		await waitFor(() =>
			expect(screen.queryByText("Laptop")).not.toBeInTheDocument(),
		);
		expect(
			requests(fetchMock).some((request) =>
				request.url.startsWith("/api/stepup/"),
			),
		).toBe(false);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("performs step-up on 403 and retries the revoke exactly once", async () => {
		webauthn.startAuthentication.mockResolvedValue(authenticationCredential);
		const fetchMock = stubFetch(
			createServer({
				revoke: (_id, attempt) =>
					attempt === 1
						? jsonResponse(
								{ code: "step_up_required", message: "step-up required" },
								403,
							)
						: noContent(),
			}),
		);
		await renderAt("/settings");

		await screen.findByText("Laptop");
		clickRevoke("Laptop");

		await waitFor(() =>
			expect(
				requests(fetchMock).filter(
					(request) =>
						request.url === "/api/devices/2" && request.method === "DELETE",
				),
			).toHaveLength(2),
		);

		const actions = requests(fetchMock)
			.filter(
				(request) => request.method !== "GET" || request.url === "/api/devices",
			)
			.map((request) => `${request.method} ${request.url}`);
		expect(actions).toEqual([
			"GET /api/devices",
			"DELETE /api/devices/2",
			"POST /api/stepup/begin",
			"POST /api/stepup/finish",
			"DELETE /api/devices/2",
			"GET /api/devices",
		]);
		expect(webauthn.startAuthentication).toHaveBeenCalledWith({
			optionsJSON: authenticationBegin.publicKey,
		});
		expect(
			requests(fetchMock).find(
				(request) =>
					request.url === "/api/stepup/finish" && request.method === "POST",
			)?.body,
		).toEqual({
			challengeId: authenticationBegin.challengeId,
			credential: authenticationCredential,
		});
	});

	it("uses the backend self flag to skip step-up, not the device name", async () => {
		// Имя сессии намеренно не совпадает с именем self-устройства:
		// решение должно приниматься по self, а не по сравнению строк.
		const fetchMock = stubFetch(createServer({ sessionName: "Workstation" }));
		await renderAt("/settings");

		await screen.findByText("Laptop");
		expect(screen.getByText("это устройство")).toBeInTheDocument();
		clickRevoke("Pixel");
		// Своё устройство теперь подтверждается обычным диалогом (не passkey).
		const dialog = await screen.findByRole("dialog");
		expect(
			within(dialog).getByText("Отозвать это устройство?"),
		).toBeInTheDocument();
		fireEvent.click(within(dialog).getByRole("button", { name: "Отозвать" }));

		await waitFor(() =>
			expect(
				requests(fetchMock).filter(
					(request) =>
						request.url === "/api/devices/1" && request.method === "DELETE",
				),
			).toHaveLength(1),
		);
		expect(
			requests(fetchMock).some((request) =>
				request.url.startsWith("/api/stepup/"),
			),
		).toBe(false);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("shows the no_passkey hint when step-up has no credential", async () => {
		const fetchMock = stubFetch(
			createServer({
				revoke: () =>
					jsonResponse(
						{ code: "step_up_required", message: "step-up required" },
						403,
					),
				stepUpBegin: () =>
					jsonResponse({ code: "no_passkey", message: "no passkey" }, 409),
			}),
		);
		await renderAt("/settings");

		await screen.findByText("Laptop");
		clickRevoke("Laptop");

		expect(await screen.findByText(noPasskeyPattern)).toBeInTheDocument();
		expect(
			requests(fetchMock).filter(
				(request) =>
					request.url === "/api/devices/2" && request.method === "DELETE",
			),
		).toHaveLength(1);
	});

	it("shows the existing passkey and offers to add another", async () => {
		stubFetch(createServer({ hasPasskey: true }));
		await renderAt("/settings");

		expect(
			await screen.findByText("Passkey добавлен на это устройство"),
		).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "Добавить ещё passkey" }),
		).toBeInTheDocument();
	});

	it("registers a passkey with begin and finish envelopes", async () => {
		webauthn.startRegistration.mockResolvedValue(registrationCredential);
		const fetchMock = stubFetch(createServer());
		await renderAt("/settings");

		fireEvent.click(
			await screen.findByRole("button", { name: "Добавить passkey" }),
		);

		expect(
			await screen.findByText("Passkey добавлен на это устройство"),
		).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "Добавить ещё passkey" }),
		).toBeInTheDocument();
		expect(webauthn.startRegistration).toHaveBeenCalledWith({
			optionsJSON: registrationBegin.publicKey,
		});

		const passkeyRequests = requests(fetchMock).filter((request) =>
			request.url.startsWith("/api/auth/passkey/register/"),
		);
		expect(passkeyRequests.map((request) => request.url)).toEqual([
			"/api/auth/passkey/register/begin",
			"/api/auth/passkey/register/finish",
		]);
		expect(passkeyRequests[1]?.body).toEqual({
			challengeId: registrationBegin.challengeId,
			credential: registrationCredential,
		});
	});

	it("disables passkey registration and shows the HTTPS hint on 503", async () => {
		const fetchMock = stubFetch(
			createServer({
				registerBegin: () =>
					jsonResponse(
						{ code: "passkey_unavailable", message: "not configured" },
						503,
					),
			}),
		);
		await renderAt("/settings");

		fireEvent.click(
			await screen.findByRole("button", { name: "Добавить passkey" }),
		);

		expect(await screen.findByText(httpsHintPattern)).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "Добавить passkey" }),
		).toBeDisabled();
		expect(webauthn.startRegistration).not.toHaveBeenCalled();
		expect(
			requests(fetchMock).some((request) =>
				request.url.endsWith("/register/finish"),
			),
		).toBe(false);
	});

	it("enables push: permission, VAPID subscription and server POST", async () => {
		const subscription = {
			endpoint: pushEndpoint,
			toJSON: () => ({
				endpoint: pushEndpoint,
				keys: { p256dh: "p256dh-key", auth: "auth-key" },
			}),
			unsubscribe: vi.fn().mockResolvedValue(true),
		};
		const subscribe = vi.fn().mockResolvedValue(subscription);
		const getSubscription = vi.fn().mockResolvedValue(null);
		const registration = {
			pushManager: { subscribe, getSubscription },
		};
		Object.defineProperty(navigator, "serviceWorker", {
			configurable: true,
			value: { ready: Promise.resolve(registration) },
		});
		vi.stubGlobal("PushManager", class PushManager {});
		const notification = {
			permission: "default" as NotificationPermission,
			requestPermission: vi.fn(() => {
				notification.permission = "granted";
				return Promise.resolve("granted" as NotificationPermission);
			}),
		};
		vi.stubGlobal("Notification", notification);

		const fetchMock = stubFetch(createServer());
		await renderAt("/settings");

		fireEvent.click(
			await screen.findByRole("button", { name: "Включить уведомления" }),
		);

		await waitFor(() =>
			expect(
				requests(fetchMock).find(
					(request) =>
						request.url === "/api/push/subscribe" && request.method === "POST",
				)?.body,
			).toEqual({
				endpoint: pushEndpoint,
				p256dh: "p256dh-key",
				auth: "auth-key",
			}),
		);
		expect(notification.requestPermission).toHaveBeenCalledTimes(1);
		expect(subscribe).toHaveBeenCalledWith({
			userVisibleOnly: true,
			applicationServerKey: new Uint8Array([1, 2, 3, 4]),
		});
		expect(
			await screen.findByRole("button", { name: "Выключить" }),
		).toBeInTheDocument();
	});

	it("hides the push button and shows the iOS hint when unsupported", async () => {
		stubFetch(createServer());
		await renderAt("/settings");

		expect(await screen.findByText(iosHintPattern)).toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: "Включить уведомления" }),
		).toBeNull();
	});

	it("renders health subsystem statuses in the about section", async () => {
		stubFetch(
			createServer({
				health: () =>
					jsonResponse({
						status: "ok",
						version: "1.4.2",
						subsystems: {
							docker: "ok",
							push: "disabled",
							passkey: "unavailable",
						},
					}),
			}),
		);
		await renderAt("/settings");

		const about = await screen.findByRole("region", { name: "О панели" });
		expect(within(about).getByText("Docker")).toBeInTheDocument();
		expect(within(about).getByText("работает")).toBeInTheDocument();
		expect(within(about).getByText("выключен")).toBeInTheDocument();
		expect(within(about).getByText("недоступен")).toBeInTheDocument();
	});

	it("shows dashes when the server has no subsystems field", async () => {
		stubFetch(createServer());
		await renderAt("/settings");

		const about = await screen.findByRole("region", { name: "О панели" });
		expect(within(about).getAllByText("—")).toHaveLength(3);
	});

	it("logs out, deletes the session and navigates to /login", async () => {
		const fetchMock = stubFetch(createServer());
		const router = await renderAt("/settings");

		fireEvent.click(await screen.findByRole("button", { name: "Выйти" }));
		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Выйти" }));

		await waitFor(() => expect(router.state.location.pathname).toBe("/login"));
		expect(
			requests(fetchMock).some(
				(request) =>
					request.url === "/api/session" && request.method === "DELETE",
			),
		).toBe(true);
	});
});
