import {
	type PublicKeyCredentialRequestOptionsJSON,
	startAuthentication,
} from "@simplewebauthn/browser";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useRef, useState } from "react";

import { ApiError, api, humanizeError } from "../api/client";
import { invalidateSession } from "../api/session";
import { OfflineBanner } from "../components/OfflineBanner";
import { safeInternalPath } from "../lib/redirect";

type LoginSearch = { redirect?: string };

function parseLoginSearch(search: Record<string, unknown>): LoginSearch {
	return {
		redirect: typeof search.redirect === "string" ? search.redirect : undefined,
	};
}

type LoginBegin = {
	challengeId: string;
	publicKey: PublicKeyCredentialRequestOptionsJSON;
};

type LoginError = { message: string; pairFallback: boolean };

function LoginPage() {
	const navigate = useNavigate();
	const { redirect } = Route.useSearch();
	const submitting = useRef(false);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<LoginError | null>(null);

	async function login() {
		if (submitting.current) {
			return;
		}
		submitting.current = true;
		setBusy(true);
		setError(null);
		try {
			const begin = await api.post<LoginBegin>("/api/auth/login/begin");
			const credential = await startAuthentication({
				optionsJSON: begin.publicKey,
			});
			await api.post<void>("/api/auth/login/finish", {
				challengeId: begin.challengeId,
				credential,
			});
			// Сессионная cookie уже выставлена; кеш старой сессии не должен
			// переживать вход под другим устройством.
			invalidateSession();
			await navigate({
				href: safeInternalPath(redirect),
				replace: true,
				hash: "",
			});
		} catch (cause) {
			if (cause instanceof ApiError && cause.code === "passkey_unavailable") {
				setError({ message: humanizeError(cause), pairFallback: true });
			} else {
				setError({ message: humanizeError(cause), pairFallback: false });
			}
		} finally {
			submitting.current = false;
			setBusy(false);
		}
	}

	return (
		<>
			<OfflineBanner />
			<div className="mx-auto mt-16 w-full max-w-sm space-y-4 px-4 text-center">
				<h1 className="text-xl font-semibold">Вход в панель</h1>
				<p className="text-sm text-slate-400">
					Подтвердите вход отпечатком пальца или Face ID. Passkey хранится на
					этом устройстве и не заменяет QR-код для новых устройств.
				</p>

				<button
					type="button"
					onClick={() => {
						void login();
					}}
					disabled={busy}
					className="w-full rounded-lg bg-emerald-600 px-4 py-2 font-medium disabled:opacity-50"
				>
					{busy ? "Вхожу…" : "Войти по отпечатку / Face ID"}
				</button>

				{error === null ? null : (
					<>
						<p role="alert" className="text-sm text-rose-400">
							{error.message}
						</p>
						{error.pairFallback ? (
							<Link
								to="/pair"
								className="inline-block text-sm text-emerald-400 underline-offset-2 hover:underline"
							>
								Подключить по QR
							</Link>
						) : null}
					</>
				)}

				<p className="border-t border-slate-800 pt-3 text-sm text-slate-400">
					<Link
						to="/pair"
						className="text-emerald-400 underline-offset-2 hover:underline"
					>
						Подключить новое устройство по QR
					</Link>
				</p>
			</div>
		</>
	);
}

export const Route = createFileRoute("/login")({
	validateSearch: parseLoginSearch,
	component: LoginPage,
});
