import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { Run, Script } from "../../../api/types";
import {
	jsonResponse,
	renderAt,
	requestUrl,
	stubFetch,
} from "../../../test/apiHarness";
import { FakeEventSource } from "../../../test/fakeEventSource";

const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

const passkeyHint =
	"Добавьте passkey в настройках — без него опасные скрипты не запускаются";

const dangerousScript: Script = {
	id: 1,
	name: "Опасный",
	description: "",
	kind: "path",
	path: "/srv/danger.sh",
	inline: "",
	args: [],
	workdir: "",
	envFile: "",
	timeoutSec: 300,
	requireConfirm: false,
	dangerous: true,
	notify: false,
	group: "",
	enabled: true,
};

const runningRun: Run = {
	id: 7,
	scriptId: 1,
	status: "running",
	exitCode: 0,
	startedAt: "2026-12-01T10:00:00Z",
	finishedAt: "0001-01-01T00:00:00Z",
	device: "Pixel",
	ip: "127.0.0.1",
};

const authenticationBegin = {
	challengeId: "challenge-step",
	publicKey: { challenge: "auth-challenge" },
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

type ServerOptions = {
	stepUpBegin?: () => Response;
};

function noContent(): Response {
	return new Response(null, { status: 204 });
}

function createServer(options: ServerOptions = {}) {
	let runAttempts = 0;
	let runPosts = 0;

	const handler = (url: string, init?: RequestInit) => {
		const method = init?.method ?? "GET";
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel", deviceId: 1 });
		}
		if (url === "/api/scripts") {
			return jsonResponse([dangerousScript]);
		}
		if (url === "/api/scripts/1/run" && method === "POST") {
			runPosts += 1;
			if (runAttempts === 0) {
				runAttempts += 1;
				return jsonResponse(
					{ code: "step_up_required", message: "step-up required" },
					403,
				);
			}
			return jsonResponse({ runId: 7 }, 202);
		}
		if (url === "/api/stepup/begin") {
			return options.stepUpBegin?.() ?? jsonResponse(authenticationBegin);
		}
		if (url === "/api/stepup/finish") {
			return noContent();
		}
		if (url === "/api/runs/7") {
			return jsonResponse(runningRun);
		}
		if (url.startsWith("/api/runs/7/log")) {
			return jsonResponse({ code: "no_log", message: "no log" }, 404);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};

	return {
		handler,
		runPosts: () => runPosts,
	};
}

function requests(fetchMock: ReturnType<typeof stubFetch>) {
	return fetchMock.mock.calls.map(([input, init]) => ({
		url: requestUrl(input),
		method: init?.method ?? "GET",
	}));
}

function stepUpRequests(fetchMock: ReturnType<typeof stubFetch>) {
	return requests(fetchMock).filter((request) =>
		request.url.startsWith("/api/stepup/"),
	);
}

beforeEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
	webauthn.startAuthentication.mockReset();
	webauthn.startAuthentication.mockResolvedValue(authenticationCredential);
});

afterEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

async function confirmDangerousRun() {
	fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));
	const dialog = await screen.findByRole("dialog");
	fireEvent.change(within(dialog).getByLabelText("Введите имя «Опасный»"), {
		target: { value: "Опасный" },
	});
	const confirm = within(dialog).getByRole("button", { name: "Запустить" });
	await waitFor(() => expect(confirm).toBeEnabled());
	fireEvent.click(confirm);
}

describe("dangerous script run", () => {
	it("performs step-up on 403 and retries the run exactly once", async () => {
		const server = createServer();
		const fetchMock = stubFetch(server.handler);
		const router = await renderAt("/scripts");

		await confirmDangerousRun();

		await waitFor(() => expect(server.runPosts()).toBe(2));
		expect(stepUpRequests(fetchMock)).toEqual([
			{ url: "/api/stepup/begin", method: "POST" },
			{ url: "/api/stepup/finish", method: "POST" },
		]);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
		await waitFor(() => expect(router.state.location.pathname).toBe("/runs/7"));
	});

	it("shows the passkey hint when no passkey is available", async () => {
		const server = createServer({
			stepUpBegin: () =>
				jsonResponse({ code: "no_passkey", message: "no passkey" }, 403),
		});
		const fetchMock = stubFetch(server.handler);
		const router = await renderAt("/scripts");

		await confirmDangerousRun();

		expect(await screen.findByRole("alert")).toHaveTextContent(passkeyHint);
		expect(server.runPosts()).toBe(1);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
		expect(router.state.location.pathname).toBe("/scripts");
		expect(
			requests(fetchMock).some(
				(request) => request.url === "/api/runs/7" && request.method === "GET",
			),
		).toBe(false);
	});

	it("never calls step-up for a normal script", async () => {
		const normalScript: Script = { ...dangerousScript, dangerous: false };
		const fetchMock = stubFetch((url, init) => {
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel", deviceId: 1 });
			}
			if (url === "/api/scripts") {
				return jsonResponse([normalScript]);
			}
			if (url === "/api/scripts/1/run" && init?.method === "POST") {
				return jsonResponse({ runId: 7 }, 202);
			}
			if (url === "/api/runs/7") {
				return jsonResponse(runningRun);
			}
			if (url.startsWith("/api/runs/7/log")) {
				return jsonResponse({ code: "no_log", message: "no log" }, 404);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));

		await waitFor(() =>
			expect(
				requests(fetchMock).filter((r) => r.url === "/api/scripts/1/run"),
			).toHaveLength(1),
		);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
		expect(stepUpRequests(fetchMock)).toHaveLength(0);
	});
});
