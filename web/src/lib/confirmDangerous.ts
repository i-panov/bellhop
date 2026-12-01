import { ApiError } from "../api/client";

/** StepUp — прозрачный повтор действия после passkey-подтверждения. */
export type StepUp = <T>(action: () => Promise<T>) => Promise<T>;

const passkeyRequiredHint =
	"Добавьте passkey в настройках — без него опасные скрипты не запускаются";

// PasskeyRequiredError отделяет «нет passkey» от обычных ошибок API: экран
// показывает не общий текст, а подсказку про настройки.
export class PasskeyRequiredError extends Error {
	constructor(message: string) {
		super(message);
		this.name = "PasskeyRequiredError";
	}
}

export function mapPasskeyProblem(cause: unknown): PasskeyRequiredError | null {
	if (
		cause instanceof ApiError &&
		(cause.code === "no_passkey" || cause.code === "passkey_unavailable")
	) {
		return new PasskeyRequiredError(passkeyRequiredHint);
	}
	return null;
}

/**
 * confirmDangerous — единственная точка опасного запуска после модалки с
 * вводом имени. Действие идёт через usePasskey().withStepUp: 403
 * step_up_required лечится церемонией passkey и ровно одним повтором.
 * Отсутствие passkey превращаем в понятную подсказку вместо общего текста.
 */
export async function confirmDangerous<T>(
	name: string,
	stepUp: StepUp,
	run: () => Promise<T>,
): Promise<T> {
	if (name.trim() === "") {
		throw new Error("Имя скрипта не подтверждено");
	}
	try {
		return await stepUp(run);
	} catch (cause) {
		const problem = mapPasskeyProblem(cause);
		if (problem !== null) {
			throw problem;
		}
		throw cause;
	}
}
