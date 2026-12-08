import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError, api, humanizeError } from "./client";

function jsonResponse(body: unknown, status = 200) {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function requestInit(fetchMock: ReturnType<typeof vi.fn>): RequestInit {
	const [, init] = fetchMock.mock.calls.at(-1) as [string, RequestInit];
	return init;
}

describe("api client", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("parses a JSON body on 200 and sends the guard header", async () => {
		const fetchMock = vi
			.fn()
			.mockResolvedValue(jsonResponse({ deviceName: "Pixel" }));
		vi.stubGlobal("fetch", fetchMock);

		await expect(
			api.get<{ deviceName: string }>("/api/session"),
		).resolves.toEqual({
			deviceName: "Pixel",
		});

		const init = requestInit(fetchMock);
		const headers = new Headers(init.headers);
		expect(init.credentials).toBe("same-origin");
		expect(init.signal).toBeInstanceOf(AbortSignal);
		expect(headers.get("X-Requested-With")).toBe("bellhop");
		expect(headers.get("Content-Type")).toBeNull();
	});

	it("returns undefined for 204 without reading the body", async () => {
		const fetchMock = vi
			.fn()
			.mockResolvedValue(new Response(null, { status: 204 }));
		vi.stubGlobal("fetch", fetchMock);

		await expect(api.del("/api/session")).resolves.toBeUndefined();
	});

	it("sends a JSON body without inventing one for bodyless posts", async () => {
		const fetchMock = vi
			.fn()
			.mockResolvedValue(new Response(null, { status: 204 }));
		vi.stubGlobal("fetch", fetchMock);

		await api.post("/api/run", { scriptId: 1 });
		let init = requestInit(fetchMock);
		expect(init.body).toBe(JSON.stringify({ scriptId: 1 }));
		expect(new Headers(init.headers).get("Content-Type")).toBe(
			"application/json",
		);

		await api.post("/api/run");
		init = requestInit(fetchMock);
		expect(init.body).toBeUndefined();
		expect(new Headers(init.headers).get("Content-Type")).toBeNull();
	});

	it("sends the CSRF guard header on every mutating request", async () => {
		const fetchMock = vi
			.fn()
			.mockResolvedValue(new Response(null, { status: 204 }));
		vi.stubGlobal("fetch", fetchMock);

		await api.post("/api/pair", { token: "secret-token" });
		await api.post("/api/auth/login/finish", { challengeId: "challenge" });
		await api.patch("/api/scripts/1", { name: "Бэкап" });
		await api.del("/api/scripts/1");

		expect(fetchMock).toHaveBeenCalledTimes(4);
		const inits = fetchMock.mock.calls.map(([, init]) => init as RequestInit);
		for (const init of inits) {
			const headers = new Headers(init.headers);
			expect(headers.get("X-Requested-With")).toBe("bellhop");
		}
	});

	it("turns an error envelope into ApiError with status and code", async () => {
		const fetchMock = vi
			.fn()
			.mockResolvedValue(
				jsonResponse({ code: "unauthorized", message: "No session" }, 401),
			);
		vi.stubGlobal("fetch", fetchMock);

		const error = await api
			.get("/api/session")
			.catch((cause: unknown) => cause);

		expect(error).toBeInstanceOf(ApiError);
		expect(error).toMatchObject({
			name: "ApiError",
			status: 401,
			code: "unauthorized",
			message: "No session",
		});
	});

	it("keeps a non-JSON 502 readable and humanizes it", async () => {
		const fetchMock = vi.fn().mockResolvedValue(
			new Response("<html>bad gateway</html>", {
				status: 502,
				headers: { "Content-Type": "text/html" },
			}),
		);
		vi.stubGlobal("fetch", fetchMock);

		const error = await api
			.get("/api/session")
			.catch((cause: unknown) => cause);

		expect(error).toBeInstanceOf(ApiError);
		if (!(error instanceof ApiError)) {
			throw new Error("expected ApiError");
		}
		expect(error.status).toBe(502);
		expect(error.code).toBe("http");
		expect(humanizeError(error)).toBe("Сервер недоступен");
	});

	it("propagates a network rejection unchanged", async () => {
		const networkError = new TypeError("network down");
		const fetchMock = vi.fn().mockRejectedValue(networkError);
		vi.stubGlobal("fetch", fetchMock);

		await expect(api.get("/api/session")).rejects.toBe(networkError);
	});
});

describe("humanizeError", () => {
	it("maps known backend codes to Russian copy", () => {
		expect(
			humanizeError(new ApiError(401, "pair_failed", "token is invalid")),
		).toBe("Ссылка недействительна или истекла");
		expect(
			humanizeError(new ApiError(409, "already_running", "already running")),
		).toBe("Скрипт уже выполняется");
	});

	it("maps the script lifecycle codes to Russian copy", () => {
		const cases: Array<[string, string]> = [
			["script_running", "Скрипт выполняется — сначала остановите его"],
			["script_disabled", "Скрипт выключен"],
			["cancel_pending", "Останавливаю, попробуйте ещё раз"],
			["not_active", "Запуск уже завершён"],
		];
		for (const [code, message] of cases) {
			expect(humanizeError(new ApiError(409, code, "backend text"))).toBe(
				message,
			);
		}
	});

	it("maps final-review error codes to Russian copy", () => {
		const cases: Array<[ApiError, string]> = [
			[new ApiError(403, "forbidden", "forbidden"), "Действие запрещено"],
			[new ApiError(401, "login_failed", "login failed"), "Не удалось войти"],
			[
				new ApiError(429, "too_many_attempts", "too many"),
				"Слишком много попыток",
			],
			[new ApiError(409, "not_running", "finished"), "Запуск уже завершён"],
			[new ApiError(503, "no_data", "no data"), "Данных пока нет"],
			[new ApiError(404, "no_log", "no log"), "Лог не найден"],
			[
				new ApiError(502, "docker_action", "docker failed"),
				"Docker: действие не удалось",
			],
			[
				new ApiError(502, "docker_logs", "docker failed"),
				"Docker: не удалось прочитать журнал",
			],
			[
				new ApiError(404, "docker_container", "missing"),
				"Docker: контейнер не найден",
			],
			[new ApiError(503, "docker_unavailable", "down"), "Docker недоступен"],
			[new ApiError(422, "bad_action", "bad action"), "Неизвестное действие"],
		];
		for (const [error, message] of cases) {
			expect(humanizeError(error)).toBe(message);
		}
	});

	it("appends the server detail for invalid_script", () => {
		expect(
			humanizeError(
				new ApiError(422, "invalid_script", "invalid", "path is outside roots"),
			),
		).toBe("Проверьте поля скрипта: path is outside roots");
		expect(humanizeError(new ApiError(422, "invalid_script", "invalid"))).toBe(
			"Проверьте поля скрипта",
		);
	});

	it("maps the monitoring and process codes to Russian copy", () => {
		expect(
			humanizeError(new ApiError(422, "invalid_interval", "bad interval")),
		).toBe("Недопустимый интервал обновления");
		expect(
			humanizeError(
				new ApiError(503, "proc_unavailable", "process list unavailable"),
			),
		).toBe("Список процессов недоступен");
	});

	it("maps body_too_large to Russian copy", () => {
		expect(
			humanizeError(new ApiError(413, "body_too_large", "request too large")),
		).toBe("Слишком большой запрос");
	});

	it("maps request-shape and process-signal codes to Russian copy", () => {
		const cases: Array<[ApiError, string]> = [
			[
				new ApiError(400, "bad_id", "run id must be a positive number"),
				"Некорректный идентификатор",
			],
			[
				new ApiError(400, "bad_json", "invalid body"),
				"Неверный формат запроса",
			],
			[
				new ApiError(400, "bad_limit", "limit must be a number"),
				"Недопустимый лимит",
			],
			[
				new ApiError(400, "bad_pid", "pid must be a positive number"),
				"Некорректный PID",
			],
			[
				new ApiError(400, "bad_start_ticks", "startTicks is required"),
				"Некорректная метка запуска процесса",
			],
			[
				new ApiError(400, "bad_tail", "tail must be a positive number"),
				"Некорректный запрос журнала",
			],
			[
				new ApiError(400, "signal_unsupported", "signal is not supported"),
				"Сигнал не поддерживается",
			],
			[
				new ApiError(500, "internal", "internal error"),
				"Что-то пошло не так, попробуйте позже",
			],
		];
		for (const [error, message] of cases) {
			expect(humanizeError(error)).toBe(message);
		}
	});

	it("falls back to the HTTP status when the code is unknown", () => {
		expect(humanizeError(new ApiError(401, "http", "Unauthorized"))).toBe(
			"Нужно снова подключить устройство",
		);
		expect(humanizeError(new ApiError(403, "http", "Forbidden"))).toBe(
			"Нет доступа",
		);
		expect(humanizeError(new ApiError(404, "http", "Not Found"))).toBe(
			"Не найдено",
		);
		expect(humanizeError(new ApiError(429, "http", "Too Many Requests"))).toBe(
			"Слишком много попыток",
		);
		expect(
			humanizeError(new ApiError(503, "http", "Service Unavailable")),
		).toBe("Сервер недоступен");
	});

	it("never surfaces English server text for unknown codes", () => {
		expect(humanizeError(new ApiError(418, "teapot", "I am a teapot"))).toBe(
			"Не удалось выполнить запрос",
		);
	});

	it("does not resolve prototype keys as known error copy", () => {
		for (const code of ["__proto__", "constructor", "toString"]) {
			expect(humanizeError(new ApiError(418, code, "boom"))).toBe(
				"Не удалось выполнить запрос",
			);
		}
	});

	it("hides transport errors behind generic Russian copy", () => {
		expect(humanizeError(new TypeError("network down"))).toBe(
			"Не удалось выполнить запрос",
		);
	});
});
