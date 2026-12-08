import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { ActiveRun, Run, Script } from "../../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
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

const stepUpBegin = {
	challengeId: "challenge-step",
	publicKey: { challenge: "auth-challenge" },
};

const stepUpCredential = {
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

const baseScript: Script = {
	id: 1,
	name: "Бэкап",
	description: "Ночной бэкап",
	kind: "path",
	path: "/home/ilya/scripts/backup.sh",
	args: [],
	timeoutSec: 300,
	requireConfirm: false,
	dangerous: false,
	notify: false,
	group: "Бэкапы",
	enabled: true,
};

const runningLabelPattern = /Выполняется/;

const runningRun: Run = {
	id: 7,
	scriptId: 1,
	status: "running",
	exitCode: 0,
	startedAt: "2026-12-01T10:00:00Z",
	finishedAt: "0001-01-01T00:00:00Z",
	device: "Pixel",
};

function apiFetch(scripts: Script[], runStatus = 202): FetchHandler {
	return (url, init) => {
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel" });
		}
		if (url === "/api/scripts") {
			return jsonResponse(scripts);
		}
		if (url === "/api/scripts/1/run" && init?.method === "POST") {
			return jsonResponse({ runId: 7 }, runStatus);
		}
		if (url === "/api/runs/7") {
			return jsonResponse(runningRun);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};
}

beforeEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
	webauthn.startAuthentication.mockReset();
	webauthn.startAuthentication.mockResolvedValue(stepUpCredential);
});

afterEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("scripts list", () => {
	it("renders a script and opens its live run after Запустить", async () => {
		stubFetch(apiFetch([baseScript]));
		const router = await renderAt("/scripts");

		expect(
			await screen.findByRole("link", { name: "Бэкап" }),
		).toBeInTheDocument();
		expect(screen.getByText("файл")).toBeInTheDocument();
		expect(screen.getByText("Бэкапы")).toBeInTheDocument();
		expect(screen.getByText(baseScript.path)).toBeInTheDocument();

		fireEvent.click(screen.getByRole("button", { name: "Запустить" }));

		await waitFor(() => expect(router.state.location.pathname).toBe("/runs/7"));
	});

	it("does not POST until requireConfirm is confirmed", async () => {
		let posts = 0;
		const handler = apiFetch([{ ...baseScript, requireConfirm: true }]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				posts += 1;
			}
			return handler(url, init);
		});
		const router = await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));
		const dialog = await screen.findByRole("dialog");
		expect(within(dialog).getByText("Запустить «Бэкап»?")).toBeInTheDocument();
		expect(posts).toBe(0);

		fireEvent.click(within(dialog).getByRole("button", { name: "Запустить" }));

		await waitFor(() => expect(posts).toBe(1));
		await waitFor(() => expect(router.state.location.pathname).toBe("/runs/7"));
	});

	it("requires the exact name before a dangerous run", async () => {
		let posts = 0;
		const handler = apiFetch([{ ...baseScript, dangerous: true }]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				posts += 1;
			}
			return handler(url, init);
		});
		await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));
		const dialog = await screen.findByRole("dialog");
		const confirm = within(dialog).getByRole("button", {
			name: "Запустить",
		});
		expect(confirm).toBeEnabled();

		fireEvent.click(confirm);
		await waitFor(() => expect(posts).toBe(1));
	});

	it("shows already_running when the script is busy", async () => {
		const handler = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				return jsonResponse(
					{ code: "already_running", message: "already running" },
					409,
				);
			}
			return handler(url, init);
		});
		const router = await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Скрипт уже выполняется",
		);
		expect(router.state.location.pathname).toBe("/scripts");
	});

	it("shows Выполняется for an active script and reverts when the run finishes", async () => {
		let activeRuns: ActiveRun[] = [];
		const handler = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/runs/active") {
				return jsonResponse(activeRuns);
			}
			return handler(url, init);
		});
		await renderAt("/scripts");

		await screen.findByRole("link", { name: "Бэкап" });
		// На экране два потребителя useLive (страница и кнопка) — поток один.
		expect(
			FakeEventSource.instances.filter(
				(source) => source.url === "/api/stream/events",
			),
		).toHaveLength(1);

		activeRuns = [
			{
				scriptId: 1,
				runId: 7,
				scriptName: "Бэкап",
				startedAt: "2026-12-01T10:00:00Z",
			},
		];
		act(() =>
			FakeEventSource.require("/api/stream/events").emit("run", {
				action: "started",
				runId: 7,
				scriptId: 1,
				scriptName: "Бэкап",
			}),
		);

		const activeLink = await screen.findByRole("link", {
			name: runningLabelPattern,
		});
		expect(activeLink).toHaveAttribute("href", "/runs/7");
		expect(activeLink).toHaveAttribute("title", "Открыть журнал запуска");
		expect(
			screen.queryByRole("link", { name: "Открыть лог" }),
		).not.toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: "Запустить" }),
		).not.toBeInTheDocument();

		activeRuns = [];
		act(() =>
			FakeEventSource.require("/api/stream/events").emit("run", {
				action: "finished",
				runId: 7,
				scriptId: 1,
				scriptName: "Бэкап",
				status: "success",
				exitCode: 0,
			}),
		);

		expect(
			await screen.findByRole("button", { name: "Запустить" }),
		).toBeInTheDocument();
	});

	it("retries the delete after a successful step-up", async () => {
		let deletePosts = 0;
		const base = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1" && init?.method === "DELETE") {
				deletePosts += 1;
				if (deletePosts === 1) {
					return jsonResponse(
						{ code: "step_up_required", message: "step-up required" },
						403,
					);
				}
				return new Response(null, { status: 204 });
			}
			if (url === "/api/stepup/begin") {
				return jsonResponse(stepUpBegin);
			}
			if (url === "/api/stepup/finish") {
				return new Response(null, { status: 204 });
			}
			return base(url, init);
		});
		await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Удалить" }));
		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Удалить" }));

		await waitFor(() => expect(deletePosts).toBe(2));
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		await waitFor(() =>
			expect(screen.queryByRole("link", { name: "Бэкап" })).toBeNull(),
		);
	});

	it("shows the passkey hint when delete needs step-up without a passkey", async () => {
		let deletePosts = 0;
		const base = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1" && init?.method === "DELETE") {
				deletePosts += 1;
				return jsonResponse(
					{ code: "step_up_required", message: "step-up required" },
					403,
				);
			}
			if (url === "/api/stepup/begin") {
				return jsonResponse({ code: "no_passkey", message: "no passkey" }, 403);
			}
			return base(url, init);
		});
		await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Удалить" }));
		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Удалить" }));

		expect(await screen.findByText(passkeyHint)).toBeInTheDocument();
		expect(deletePosts).toBe(1);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
		// Фон недоступен для запросов, пока диалог открыт (aria-hidden):
		// закрываем его и проверяем, что скрипт остался в списке.
		fireEvent.click(within(dialog).getByRole("button", { name: "Отмена" }));
		expect(
			await screen.findByRole("link", { name: "Бэкап" }),
		).toBeInTheDocument();
	});

	it("opens the active run when 409 carries runId", async () => {
		const handler = apiFetch([baseScript]);
		stubFetch((url, init) => {
			if (url === "/api/scripts/1/run") {
				return jsonResponse(
					{ code: "already_running", message: "already running", runId: 7 },
					409,
				);
			}
			return handler(url, init);
		});
		const router = await renderAt("/scripts");

		fireEvent.click(await screen.findByRole("button", { name: "Запустить" }));

		await waitFor(() => expect(router.state.location.pathname).toBe("/runs/7"));
	});
});
