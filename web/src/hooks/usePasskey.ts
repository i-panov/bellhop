import {
	type AuthenticationResponseJSON,
	type PublicKeyCredentialCreationOptionsJSON,
	type PublicKeyCredentialRequestOptionsJSON,
	type RegistrationResponseJSON,
	startAuthentication,
	startRegistration,
} from "@simplewebauthn/browser";
import { useCallback } from "react";

import { ApiError, api } from "../api/client";

// passkeyBegin — конверт begin-маршрутов: идентификатор церемонии и опции,
// которые @simplewebauthn/browser принимает как optionsJSON без обёрток.
type PasskeyBegin<Options> = {
	challengeId: string;
	publicKey: Options;
};

export type PasskeyActions = {
	registerPasskey: () => Promise<void>;
	stepUp: () => Promise<void>;
	withStepUp: <T>(action: () => Promise<T>) => Promise<T>;
};

// step_up_required — единственный 403, который лечится подтверждением;
// остальные ошибки не должны запускать церемонию повторно.
function isStepUpRequired(error: unknown): boolean {
	return (
		error instanceof ApiError &&
		error.status === 403 &&
		error.code === "step_up_required"
	);
}

// usePasskey инкапсулирует обе церемонии WebAuthn и прозрачный повтор
// опасного действия после step-up. Экран только ловит итоговую ошибку.
export function usePasskey(): PasskeyActions {
	const registerPasskey = useCallback(async () => {
		const begin = await api.post<
			PasskeyBegin<PublicKeyCredentialCreationOptionsJSON>
		>("/api/auth/passkey/register/begin");
		const credential: RegistrationResponseJSON = await startRegistration({
			optionsJSON: begin.publicKey,
		});
		await api.post<void>("/api/auth/passkey/register/finish", {
			challengeId: begin.challengeId,
			credential,
		});
	}, []);

	const stepUp = useCallback(async () => {
		const begin =
			await api.post<PasskeyBegin<PublicKeyCredentialRequestOptionsJSON>>(
				"/api/stepup/begin",
			);
		const credential: AuthenticationResponseJSON = await startAuthentication({
			optionsJSON: begin.publicKey,
		});
		await api.post<void>("/api/stepup/finish", {
			challengeId: begin.challengeId,
			credential,
		});
	}, []);

	// Повтор ровно один: если бэкенд после подтверждения снова просит
	// step-up, значит повторять бессмысленно и ошибка уходит наверх.
	const withStepUp = useCallback(
		async <T>(action: () => Promise<T>): Promise<T> => {
			try {
				return await action();
			} catch (cause) {
				if (!isStepUpRequired(cause)) {
					throw cause;
				}
				await stepUp();
				return action();
			}
		},
		[stepUp],
	);

	return { registerPasskey, stepUp, withStepUp };
}
