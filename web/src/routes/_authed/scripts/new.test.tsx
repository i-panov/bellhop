import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { invalidateSession } from "../../../api/session";
import type { Script } from "../../../api/types";
import {
	type FetchHandler,
	jsonResponse,
	renderAt,
	requestBody,
	stubFetch,
} from "../../../test/apiHarness";
import { FakeEventSource } from "../../../test/fakeEventSource";

const createdScript: Script = {
	id: 5,
	name: "Бэкап",
	description: "",
	kind: "path",
	path: "/srv/backup.sh",
	inline: "",
	args: ["--fast"],
	workdir: "",
	envFile: "",
	timeoutSec: 300,
	requireConfirm: false,
	dangerous: false,
	notify: false,
	group: "",
	enabled: true,
};

function apiFetch(
	onCreate: (body: unknown) => Response,
	scripts: Script[] = [],
): FetchHandler {
	return (url, init) => {
		if (url === "/api/session") {
			return jsonResponse({ deviceName: "Pixel" });
		}
		if (url === "/api/scripts" && init?.method === "POST") {
			return onCreate(requestBody(init));
		}
		if (url === "/api/scripts") {
			return jsonResponse(scripts);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	};
}

beforeEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.stubGlobal("EventSource", FakeEventSource);
});

afterEach(() => {
	invalidateSession();
	FakeEventSource.reset();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("new script form", () => {
	it("validates the name, the absolute path and the inline command", async () => {
		let posts = 0;
		stubFetch(
			apiFetch(() => {
				posts += 1;
				return jsonResponse(createdScript, 201);
			}),
		);
		await renderAt("/scripts/new");

		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));
		expect(await screen.findByRole("alert")).toHaveTextContent("Укажите имя");

		fireEvent.change(screen.getByLabelText("Имя"), {
			target: { value: "Бэкап" },
		});
		fireEvent.change(screen.getByLabelText("Путь"), {
			target: { value: "relative/backup.sh" },
		});
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));
		expect(
			await screen.findByText("Путь должен быть абсолютным"),
		).toBeInTheDocument();

		fireEvent.click(screen.getByLabelText("Команда"));
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));
		expect(await screen.findByText("Укажите команду")).toBeInTheDocument();

		expect(posts).toBe(0);
	});

	it("posts the writable subset with args split on commas", async () => {
		let body: unknown;
		stubFetch(
			apiFetch((payload) => {
				body = payload;
				return jsonResponse(createdScript, 201);
			}),
		);
		const router = await renderAt("/scripts/new");

		fireEvent.change(screen.getByLabelText("Имя"), {
			target: { value: "  Бэкап  " },
		});
		fireEvent.change(screen.getByLabelText("Путь"), {
			target: { value: "/srv/backup.sh" },
		});
		fireEvent.change(screen.getByLabelText("Аргументы (через запятую)"), {
			target: { value: " --fast, ,/srv/data " },
		});
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/scripts"),
		);
		expect(body).toMatchObject({
			name: "Бэкап",
			description: "",
			kind: "path",
			path: "/srv/backup.sh",
			inline: "",
			args: ["--fast", "/srv/data"],
			workdir: "",
			envFile: "",
			timeoutSec: 300,
			requireConfirm: false,
			dangerous: false,
			notify: false,
			group: "",
			enabled: true,
		});
	});

	it("shows server errors through humanizeError", async () => {
		stubFetch(
			apiFetch(() =>
				jsonResponse(
					{ code: "invalid_script", message: "path is outside roots" },
					422,
				),
			),
		);
		await renderAt("/scripts/new");

		fireEvent.change(screen.getByLabelText("Имя"), {
			target: { value: "Бэкап" },
		});
		fireEvent.change(screen.getByLabelText("Путь"), {
			target: { value: "/srv/backup.sh" },
		});
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Проверьте поля скрипта",
		);
	});
});
