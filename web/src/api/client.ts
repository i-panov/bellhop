export class ApiError extends Error {
	readonly status: number;
	readonly code: string;
	readonly detail?: string;
	/**
	 * Активный запуск из 409 already_running: бэкенд кладёт его в тело
	 * ответа, чтобы интерфейс мог открыть уже идущий журнал вместо тупика.
	 */
	readonly runId?: number;

	constructor(
		status: number,
		code: string,
		message: string,
		detail?: string,
		runId?: number,
	) {
		super(message);
		this.name = "ApiError";
		this.status = status;
		this.code = code;
		this.detail = detail;
		this.runId = runId;
	}
}

// Бэкенд отвечает английскими кодами и сообщениями; интерфейс — русский.
// Map, а не объект: код из ответа не должен попадать в цепочку прототипов
// (`__proto__`, `constructor` и т. п. вернули бы не строку).
const knownErrors = new Map<string, string>([
	["pair_failed", "Ссылка недействительна или истекла"],
	["unauthorized", "Нужно снова подключить устройство"],
	["forbidden", "Действие запрещено"],
	["not_found", "Не найдено"],
	["login_failed", "Не удалось войти"],
	["too_many_attempts", "Слишком много попыток"],
	["invalid_script", "Проверьте поля скрипта"],
	["not_running", "Запуск уже завершён"],
	["no_data", "Данных пока нет"],
	["no_log", "Лог не найден"],
	["docker_action", "Docker: действие не удалось"],
	["docker_unavailable", "Docker недоступен"],
	["docker_logs", "Docker: не удалось прочитать журнал"],
	["docker_container", "Docker: контейнер не найден"],
	["bad_action", "Неизвестное действие"],
	["already_running", "Скрипт уже выполняется"],
	["script_running", "Скрипт выполняется — сначала остановите его"],
	["script_disabled", "Скрипт выключен"],
	["cancel_pending", "Останавливаю, попробуйте ещё раз"],
	["not_active", "Запуск уже завершён"],
	["body_too_large", "Слишком большой запрос"],
	["too_many_runs", "Слишком много запусков одновременно"],
	["step_up_required", "Нужно подтвердить действие passkey"],
	["passkey_unavailable", "Passkey доступны только по HTTPS на домене"],
	["no_passkey", "Сначала добавьте passkey на это устройство"],
	["push_unavailable", "Уведомления отключены на сервере"],
	["bad_credential", "Не удалось подтвердить passkey"],
	["bad_subscription", "Не удалось сохранить подписку на уведомления"],
	["invalid_interval", "Недопустимый интервал обновления"],
	["invalid_device_name", "Недопустимое имя устройства"],
	["proc_unavailable", "Список процессов недоступен"],
	["process_protected", "Этот процесс защищён"],
	["process_not_allowed", "Процесс не разрешён в конфиге панели"],
	["process_not_found", "Процесс уже завершился"],
	["process_changed", "PID уже занят другим процессом"],
	["process_permission", "Недостаточно прав для сигнала"],
	["sensors_unavailable", "Датчики недоступны"],
	["bad_range", "Неизвестный диапазон истории"],
	["unknown_series", "Неизвестный датчик"],
	["bad_id", "Некорректный идентификатор"],
	["bad_json", "Неверный формат запроса"],
	["bad_limit", "Недопустимый лимит"],
	["bad_pid", "Некорректный PID"],
	["bad_start_ticks", "Некорректная метка запуска процесса"],
	["bad_tail", "Некорректный запрос журнала"],
	["signal_unsupported", "Сигнал не поддерживается"],
	["internal", "Что-то пошло не так, попробуйте позже"],
]);

const genericErrorMessage = "Не удалось выполнить запрос";

function messageForStatus(status: number): string | undefined {
	if (status === 401) {
		return "Нужно снова подключить устройство";
	}
	if (status === 403) {
		return "Нет доступа";
	}
	if (status === 404) {
		return "Не найдено";
	}
	if (status === 429) {
		return "Слишком много попыток";
	}
	if (status >= 500 && status < 600) {
		return "Сервер недоступен";
	}
	return;
}

// humanizeError — единая точка перевода ошибок API на язык интерфейса.
export function humanizeError(error: unknown): string {
	// WebAuthn-церемонии реджектят DOMException: отмена промпта — не сбой сервера.
	if (typeof DOMException !== "undefined" && error instanceof DOMException) {
		switch (error.name) {
			case "NotAllowedError":
			case "AbortError":
				return "Подтверждение отменено";
			case "InvalidStateError":
				return "Этот passkey уже зарегистрирован на устройстве";
			case "NotSupportedError":
				return "Passkey не поддерживаются на этом устройстве";
			case "SecurityError":
				return "Passkey доступны только по HTTPS на домене";
			default:
				return genericErrorMessage;
		}
	}
	if (!(error instanceof ApiError)) {
		return genericErrorMessage;
	}
	const known = knownErrors.get(error.code);
	// Валидация скрипта приходит с человекочитаемым detail: без него
	// пользователь не поймёт, что именно не так с полями.
	if (error.code === "invalid_script") {
		const base = known ?? genericErrorMessage;
		return error.detail === undefined || error.detail === ""
			? base
			: `${base}: ${error.detail}`;
	}
	return known ?? messageForStatus(error.status) ?? genericErrorMessage;
}

type UnauthorizedHandler = () => void;

let unauthorizedHandler: UnauthorizedHandler | undefined;

export function setUnauthorizedHandler(handler: UnauthorizedHandler): void {
	unauthorizedHandler = handler;
}

const requestTimeoutMs = 10_000;

function requestHeaders(init?: RequestInit): Headers {
	const headers = new Headers(init?.headers);
	headers.set("X-Requested-With", "bellhop");
	if (init?.body !== undefined && init.body !== null) {
		headers.set("Content-Type", "application/json");
	}
	return headers;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
	const response = await fetch(path, {
		...init,
		credentials: "same-origin",
		signal: init?.signal ?? AbortSignal.timeout(requestTimeoutMs),
		headers: requestHeaders(init),
	});

	if (response.status === 204) {
		return undefined as T;
	}

	// Журналы запусков отдаются как text/plain, остальные ответы — JSON.
	// Разбор по Content-Type позволяет читать оба вида одним request.
	const contentType = response.headers.get("Content-Type") ?? "";
	const body: unknown = contentType.includes("application/json")
		? await response.json().catch(() => null)
		: await response.text();
	if (!response.ok) {
		const envelope = body as {
			code?: unknown;
			message?: unknown;
			detail?: unknown;
			runId?: unknown;
		} | null;
		const code = typeof envelope?.code === "string" ? envelope.code : "http";
		const message =
			typeof envelope?.message === "string"
				? envelope.message
				: response.statusText;
		const detail =
			typeof envelope?.detail === "string" ? envelope.detail : undefined;
		const runId =
			typeof envelope?.runId === "number" ? envelope.runId : undefined;

		if (
			response.status === 401 &&
			path !== "/api/pair" &&
			!path.startsWith("/api/auth/login")
		) {
			unauthorizedHandler?.();
		}

		throw new ApiError(response.status, code, message, detail, runId);
	}
	return body as T;
}

export const api = {
	get: <T>(path: string, init?: RequestInit) => request<T>(path, init),
	post: <T>(path: string, body?: unknown) =>
		request<T>(path, {
			method: "POST",
			body: body === undefined ? undefined : JSON.stringify(body),
		}),
	patch: <T>(path: string, body: unknown) =>
		request<T>(path, { method: "PATCH", body: JSON.stringify(body) }),
	put: <T>(path: string, body: unknown) =>
		request<T>(path, { method: "PUT", body: JSON.stringify(body) }),
	del: <T>(path: string, body?: unknown) =>
		request<T>(path, {
			method: "DELETE",
			body: body === undefined ? undefined : JSON.stringify(body),
		}),
};
