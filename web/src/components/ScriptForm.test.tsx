import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "../api/client";
import type { ScriptInput } from "../api/scripts";
import { jsonResponse, stubFetch } from "../test/apiHarness";
import { ScriptForm } from "./ScriptForm";

const passkeyHint =
	"Добавьте passkey в настройках — без него опасные скрипты не запускаются";

const dangerousLabel = "Опасный скрипт: спрашивать passkey перед запуском";

function filesFetch() {
	return stubFetch((url) => {
		if (url === "/api/scripts/files") {
			return jsonResponse({
				dir: "/srv",
				files: [
					{
						name: "backup.sh",
						path: "/srv/backup.sh",
						size: 12,
						modifiedAt: "2026-12-05T12:00:00Z",
					},
				],
			});
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

function fillNameAndFile(name: string) {
	fireEvent.change(screen.getByLabelText("Имя"), {
		target: { value: name },
	});
	fireEvent.change(screen.getByLabelText("Файл"), {
		target: { value: "/srv/backup.sh" },
	});
}

const editInitial: ScriptInput = {
	name: "Бэкап",
	description: "Ночной бэкап",
	kind: "path",
	path: "/srv/backup.sh",
	args: ["--fast"],
	timeoutSec: 300,
	requireConfirm: true,
	dangerous: true,
	notify: true,
	group: "Бэкапы",
	enabled: true,
};

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("ScriptForm", () => {
	it("в режиме создания требует имя и файл и не зовёт onSubmit", async () => {
		filesFetch();
		const onSubmit = vi.fn();
		render(<ScriptForm submitLabel="Сохранить" onSubmit={onSubmit} />);
		await screen.findByRole("option", { name: "backup.sh" });

		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));
		expect(await screen.findByRole("alert")).toHaveTextContent("Укажите имя");

		fireEvent.change(screen.getByLabelText("Имя"), {
			target: { value: "Бэкап" },
		});
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));
		expect(await screen.findByRole("alert")).toHaveTextContent("Выберите файл");

		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("в режиме создания отправляет обрезанное имя и опасный флаг", async () => {
		filesFetch();
		const onSubmit = vi.fn().mockResolvedValue(undefined);
		render(<ScriptForm submitLabel="Сохранить" onSubmit={onSubmit} />);
		await screen.findByRole("option", { name: "backup.sh" });

		fillNameAndFile("  Бэкап  ");
		fireEvent.change(screen.getByLabelText("Аргументы (через запятую)"), {
			target: { value: " --fast, ,/srv/data " },
		});
		fireEvent.click(screen.getByRole("checkbox", { name: dangerousLabel }));
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
		expect(onSubmit).toHaveBeenCalledWith({
			name: "Бэкап",
			description: "",
			kind: "path",
			path: "/srv/backup.sh",
			args: ["--fast", "/srv/data"],
			timeoutSec: 300,
			requireConfirm: false,
			dangerous: true,
			notify: false,
			group: "",
			enabled: true,
		});
		expect(await screen.findByRole("status")).toHaveTextContent("Сохранено");
	});

	it("в режиме редактирования подставляет значения и снимает опасный флаг", async () => {
		filesFetch();
		const onSubmit = vi.fn().mockResolvedValue(undefined);
		render(
			<ScriptForm
				initial={editInitial}
				submitLabel="Сохранить"
				onSubmit={onSubmit}
			/>,
		);

		expect(screen.getByLabelText("Имя")).toHaveValue("Бэкап");
		expect(screen.getByLabelText("Описание")).toHaveValue("Ночной бэкап");
		expect(screen.getByLabelText("Файл")).toHaveValue("/srv/backup.sh");
		expect(screen.getByLabelText("Аргументы (через запятую)")).toHaveValue(
			"--fast",
		);
		expect(
			screen.getByRole("checkbox", { name: dangerousLabel }),
		).toBeChecked();

		fireEvent.click(screen.getByRole("checkbox", { name: dangerousLabel }));
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
		expect(onSubmit).toHaveBeenCalledWith(
			expect.objectContaining({ name: "Бэкап", dangerous: false }),
		);
	});

	it("в режиме редактирования отправляет полный payload без потерь", async () => {
		filesFetch();
		const onSubmit = vi.fn().mockResolvedValue(undefined);
		render(
			<ScriptForm
				initial={editInitial}
				submitLabel="Сохранить"
				onSubmit={onSubmit}
			/>,
		);

		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
		expect(onSubmit).toHaveBeenCalledWith(editInitial);
		expect(await screen.findByRole("status")).toHaveTextContent("Сохранено");
	});

	it("требует положительный таймаут в секундах", async () => {
		filesFetch();
		const onSubmit = vi.fn().mockResolvedValue(undefined);
		render(<ScriptForm submitLabel="Сохранить" onSubmit={onSubmit} />);
		await screen.findByRole("option", { name: "backup.sh" });

		fillNameAndFile("Бэкап");
		fireEvent.change(screen.getByLabelText("Таймаут, секунд"), {
			target: { value: "0" },
		});
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Таймаут должен быть положительным числом секунд",
		);
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("не отправляет форму без сети", async () => {
		Object.defineProperty(navigator, "onLine", {
			configurable: true,
			get: () => false,
		});
		try {
			filesFetch();
			const onSubmit = vi.fn().mockResolvedValue(undefined);
			render(<ScriptForm submitLabel="Сохранить" onSubmit={onSubmit} />);
			await screen.findByRole("option", { name: "backup.sh" });

			fillNameAndFile("Бэкап");
			fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

			expect(onSubmit).not.toHaveBeenCalled();
			expect(screen.queryByRole("alert")).toBeNull();
			expect(screen.queryByRole("status")).toBeNull();
		} finally {
			Reflect.deleteProperty(navigator, "onLine");
		}
	});
	it("показывает подсказку про passkey вместо общей ошибки", async () => {
		filesFetch();
		const onSubmit = vi
			.fn()
			.mockRejectedValue(new ApiError(403, "no_passkey", "no passkey"));
		render(<ScriptForm submitLabel="Сохранить" onSubmit={onSubmit} />);
		await screen.findByRole("option", { name: "backup.sh" });

		fillNameAndFile("Бэкап");
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(passkeyHint);
		expect(screen.queryByRole("status")).toBeNull();
	});

	it("показывает серверную валидацию через humanizeError", async () => {
		filesFetch();
		const onSubmit = vi
			.fn()
			.mockRejectedValue(
				new ApiError(422, "invalid_script", "invalid", "path is outside roots"),
			);
		render(<ScriptForm submitLabel="Сохранить" onSubmit={onSubmit} />);
		await screen.findByRole("option", { name: "backup.sh" });

		fillNameAndFile("Бэкап");
		fireEvent.click(screen.getByRole("button", { name: "Сохранить" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Проверьте поля скрипта: path is outside roots",
		);
	});

	it("зовёт onCancel по кнопке отмены", async () => {
		filesFetch();
		const onCancel = vi.fn();
		render(
			<ScriptForm
				submitLabel="Сохранить"
				onSubmit={vi.fn()}
				onCancel={onCancel}
			/>,
		);
		await screen.findByRole("option", { name: "backup.sh" });

		fireEvent.click(screen.getByRole("button", { name: "Отмена" }));
		expect(onCancel).toHaveBeenCalledTimes(1);
	});
});
