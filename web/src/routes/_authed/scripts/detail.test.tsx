import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { Run, Script } from "../../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
	requestBody,
	requestUrl,
	stubFetch,
} from "../../../test/apiHarness";
import { FakeEventSource } from "../../../test/fakeEventSource";

const webauthn = vi.hoisted(() => ({
	startRegistration: vi.fn(),
	startAuthentication: vi.fn(),
}));

vi.mock("@simplewebauthn/browser", () => webauthn);

const exitCodePattern = /код 3/;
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

const script: Script = {
	id: 42,
	name: "Бэкап",
	description: "Ночной бэкап",
	kind: "path",
	path: "/home/ilya/scripts/backup.sh",
	args: ["--fast"],
	timeoutSec: 300,
	requireConfirm: true,
	dangerous: false,
	notify: true,
	group: "Бэкапы",
	enabled: true,
};

const runs: Run[] = [
	{
		id: 12,
		scriptId: 42,
		status: "success",
		exitCode: 0,
		startedAt: "2026-12-01T10:00:00Z",
		finishedAt: "2026-12-01T10:02:30Z",
		device: "Pixel",
	},
	{
		id: 11,
		scriptId: 42,
		status: "failed",
		exitCode: 3,
		startedAt: "2026-12-01T09:00:00Z",
		finishedAt: "2026-12-01T09:00:15Z",
		device: "Pixel",
	},
];

function apiFetch(
	items: Script[],
	scriptRuns: Run[],
	patchBody?: (body: unknown) => void,
): FetchHandler {
	return (url, init) => {
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel" });
		}
		if (url === "/api/scripts/42" && init?.method === "PATCH") {
			patchBody?.(requestBody(init));
			return jsonResponse({ ...script, name: "Бэкап 2" });
		}
		if (url === "/api/scripts/42" && init?.method === "DELETE") {
			return new Response(null, { status: 204 });
		}
		if (url === "/api/scripts/files") {
			return jsonResponse({
				dir: "/home/ilya/scripts",
				files: [
					{
						name: "backup.sh",
						path: script.path,
						size: 12,
						modifiedAt: "2026-12-05T12:00:00Z",
					},
				],
			});
		}
		if (url === "/api/scripts") {
			return jsonResponse(items);
		}
		if (url === "/api/runs?script_id=42&limit=20") {
			return jsonResponse(scriptRuns);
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

describe("script detail", () => {
	it("prefills the form, loads runs and renders statuses", async () => {
		stubFetch(apiFetch([script], runs));
		await renderAt("/scripts/42");

		expect(
			await screen.findByRole("heading", { name: "Бэкап" }),
		).toBeInTheDocument();
		expect(screen.getByLabelText("Имя")).toHaveValue("Бэкап");
		expect(screen.getByLabelText("Файл")).toHaveValue(script.path);
		expect(screen.getByLabelText("Аргументы (через запятую)")).toHaveValue(
			"--fast",
		);

		expect(screen.getByText("Последние запуски")).toBeInTheDocument();
		expect(await screen.findByText("Успешно")).toBeInTheDocument();
		expect(screen.getByText("Ошибка")).toBeInTheDocument();
		expect(screen.getByText(exitCodePattern)).toBeInTheDocument();

		const runLink = screen.getByRole("link", { name: "#12" });
		expect(runLink).toHaveAttribute("href", "/runs/12");
		// В истории видно устройство инициатора (по строке на запуск).
		expect(screen.getAllByText("Pixel")).toHaveLength(2);
	});

	it("saves edits with PATCH", async () => {
		let body: unknown;
		stubFetch(
			apiFetch([script], runs, (payload) => {
				body = payload;
			}),
		);
		await renderAt("/scripts/42");

		const nameInput = await screen.findByLabelText("Имя");
		fireEvent.change(nameInput, { target: { value: "Бэкап 2" } });
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		await waitFor(() => expect(body).toMatchObject({ name: "Бэкап 2" }));
		// PATCH шлёт только записываемые поля, без id/createdAt.
		expect(body).not.toHaveProperty("id");
		expect(body).not.toHaveProperty("createdAt");
		expect(await screen.findByRole("status")).toHaveTextContent("Сохранено");
	});

	it("shows the passkey hint when saving needs step-up without a passkey", async () => {
		let patchPosts = 0;
		stubFetch((url, init) => {
			if (url === "/api/scripts/files") {
				return jsonResponse({
					dir: "/home/ilya/scripts",
					files: [
						{
							name: "backup.sh",
							path: script.path,
							size: 12,
							modifiedAt: "2025-01-01T00:00:00Z",
						},
					],
				});
			}
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/scripts/42" && init?.method === "PATCH") {
				patchPosts += 1;
				return jsonResponse(
					{ code: "step_up_required", message: "step-up required" },
					403,
				);
			}
			if (url === "/api/stepup/begin") {
				return jsonResponse({ code: "no_passkey", message: "no passkey" }, 403);
			}
			if (url === "/api/scripts") {
				return jsonResponse([script]);
			}
			if (url === "/api/runs?script_id=42&limit=20") {
				return jsonResponse(runs);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/scripts/42");

		fireEvent.click(await screen.findByRole("button", { name: "Сохранить" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(passkeyHint);
		expect(patchPosts).toBe(1);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
	});

	it("retries the save after a successful step-up", async () => {
		let patchPosts = 0;
		stubFetch((url, init) => {
			if (url === "/api/scripts/files") {
				return jsonResponse({
					dir: "/home/ilya/scripts",
					files: [
						{
							name: "backup.sh",
							path: script.path,
							size: 12,
							modifiedAt: "2025-01-01T00:00:00Z",
						},
					],
				});
			}
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/scripts/42" && init?.method === "PATCH") {
				patchPosts += 1;
				if (patchPosts === 1) {
					return jsonResponse(
						{ code: "step_up_required", message: "step-up required" },
						403,
					);
				}
				return jsonResponse(script);
			}
			if (url === "/api/stepup/begin") {
				return jsonResponse(stepUpBegin);
			}
			if (url === "/api/stepup/finish") {
				return new Response(null, { status: 204 });
			}
			if (url === "/api/scripts") {
				return jsonResponse([script]);
			}
			if (url === "/api/runs?script_id=42&limit=20") {
				return jsonResponse(runs);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		await renderAt("/scripts/42");

		fireEvent.click(await screen.findByRole("button", { name: "Сохранить" }));

		expect(await screen.findByRole("status")).toHaveTextContent("Сохранено");
		expect(patchPosts).toBe(2);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
	});

	it("resets the form when the route id changes", async () => {
		const other: Script = { ...script, id: 43, name: "Очистка" };
		stubFetch((url) => {
			if (url === "/api/scripts/files") {
				return jsonResponse({
					dir: "/home/ilya/scripts",
					files: [
						{
							name: "backup.sh",
							path: script.path,
							size: 12,
							modifiedAt: "2025-01-01T00:00:00Z",
						},
					],
				});
			}
			if (url === "/api/session") {
				return jsonResponse({ deviceName: "Pixel" });
			}
			if (url === "/api/scripts") {
				return jsonResponse([script, other]);
			}
			if (url.startsWith("/api/runs?script_id=")) {
				return jsonResponse([]);
			}
			return jsonResponse({ code: "not_found", message: "not found" }, 404);
		});
		const router = await renderAt("/scripts/42");

		const nameInput = await screen.findByLabelText("Имя");
		fireEvent.change(nameInput, { target: { value: "Черновик" } });
		expect(screen.getByLabelText("Имя")).toHaveValue("Черновик");

		await act(async () => {
			await router.navigate({ to: "/scripts/$id", params: { id: "43" } });
		});

		await waitFor(() =>
			expect(screen.getByLabelText("Имя")).toHaveValue("Очистка"),
		);
	});

	it("retries the delete after a successful step-up", async () => {
		let deletePosts = 0;
		const base = apiFetch([script], runs);
		stubFetch((url, init) => {
			if (url === "/api/scripts/42" && init?.method === "DELETE") {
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
		const router = await renderAt("/scripts/42");

		fireEvent.click(
			await screen.findByRole("button", { name: "Удалить скрипт" }),
		);
		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Удалить" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/scripts"),
		);
		expect(deletePosts).toBe(2);
		expect(webauthn.startAuthentication).toHaveBeenCalledTimes(1);
	});

	it("shows the passkey hint when delete needs step-up without a passkey", async () => {
		let deletePosts = 0;
		const base = apiFetch([script], runs);
		stubFetch((url, init) => {
			if (url === "/api/scripts/42" && init?.method === "DELETE") {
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
		const router = await renderAt("/scripts/42");

		fireEvent.click(
			await screen.findByRole("button", { name: "Удалить скрипт" }),
		);
		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Удалить" }));

		expect(await screen.findByText(passkeyHint)).toBeInTheDocument();
		expect(deletePosts).toBe(1);
		expect(webauthn.startAuthentication).not.toHaveBeenCalled();
		expect(router.state.location.pathname).toBe("/scripts/42");
	});

	it("deletes the script after confirmation", async () => {
		const fetchMock = stubFetch(apiFetch([script], runs));
		const router = await renderAt("/scripts/42");

		fireEvent.click(
			await screen.findByRole("button", { name: "Удалить скрипт" }),
		);
		const dialog = await screen.findByRole("dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "Удалить" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/scripts"),
		);
		expect(
			fetchMock.mock.calls.some(
				([input, init]) =>
					requestUrl(input) === "/api/scripts/42" && init?.method === "DELETE",
			),
		).toBe(true);
	});
});
