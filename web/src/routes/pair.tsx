import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useRef, useState } from "react";

import { api, humanizeError } from "../api/client";
import { getSession, invalidateSession } from "../api/session";
import { OfflineBanner } from "../components/OfflineBanner";
import { usePasskey } from "../hooks/usePasskey";
import { safeInternalPath } from "../lib/redirect";

const missingTokenError = "В ссылке нет токена пейринга";

type PairSearch = { redirect?: string };

function parsePairSearch(search: Record<string, unknown>): PairSearch {
	return {
		redirect: typeof search.redirect === "string" ? search.redirect : undefined,
	};
}

function readToken(): string | undefined {
	const hash = window.location.hash;
	if (!hash.startsWith("#t=")) {
		return;
	}
	const token = hash.slice(3);
	if (token === "") {
		return;
	}
	try {
		return decodeURIComponent(token);
	} catch {
		// Битую percent-кодировку отдаём серверу как есть: он ответит ошибкой.
		return token;
	}
}

function PairPage() {
	const navigate = useNavigate();
	const { redirect } = Route.useSearch();
	const { registerPasskey } = usePasskey();
	const submitting = useRef(false);
	const [error, setError] = useState<string>();
	const [busy, setBusy] = useState(false);
	const [promptOpen, setPromptOpen] = useState(false);
	const [passkeyBusy, setPasskeyBusy] = useState(false);
	const [passkeyError, setPasskeyError] = useState<string>();

	async function finish() {
		await navigate({
			href: safeInternalPath(redirect),
			replace: true,
			hash: "",
		});
	}

	async function pair() {
		if (submitting.current) {
			return;
		}
		submitting.current = true;
		try {
			const token = readToken();
			if (token === undefined) {
				setError(missingTokenError);
				return;
			}
			setError(undefined);
			setBusy(true);
			await api.post("/api/pair", { token });
			// Подтверждаем, что cookie сессии действительно работает, и только
			// затем предлагаем passkey либо уходим с экрана пейринга.
			invalidateSession();
			await getSession();
			setPromptOpen(true);
		} catch (err) {
			setError(humanizeError(err));
		} finally {
			submitting.current = false;
			setBusy(false);
		}
	}

	async function addPasskey() {
		if (passkeyBusy) {
			return;
		}
		setPasskeyBusy(true);
		setPasskeyError(undefined);
		try {
			await registerPasskey();
			await finish();
		} catch (cause) {
			// Не уводим пользователя: отказ от passkey всегда доступен
			// кнопкой «Позже», а ошибку показываем рядом.
			setPasskeyError(humanizeError(cause));
		} finally {
			setPasskeyBusy(false);
		}
	}

	return (
		<>
			<OfflineBanner />
			<div className="mx-auto mt-16 max-w-sm space-y-4 px-4 text-center">
				<h1 className="text-xl font-semibold">Подключение устройства</h1>
				<p className="text-sm text-slate-400">
					Токен берётся из QR-кода и действует 10 минут.
				</p>
				{promptOpen ? (
					<section
						aria-labelledby="passkey-prompt-title"
						className="space-y-3 rounded-xl border border-slate-800 bg-slate-900/60 p-4 text-left"
					>
						<h2 id="passkey-prompt-title" className="text-base font-semibold">
							Добавить Face ID для входа без QR?
						</h2>
						<p className="text-sm text-slate-400">
							Passkey позволит входить на этом устройстве отпечатком или Face
							ID, без новой ссылки пейринга.
						</p>
						{passkeyError === undefined ? null : (
							<p role="alert" className="text-sm text-rose-400">
								{passkeyError}
							</p>
						)}
						<div className="flex gap-2">
							<button
								type="button"
								onClick={() => {
									void addPasskey();
								}}
								disabled={passkeyBusy}
								className="rounded-lg bg-emerald-600 px-3 py-2 text-sm font-medium disabled:opacity-50"
							>
								{passkeyBusy ? "Добавляю…" : "Добавить"}
							</button>
							<button
								type="button"
								onClick={() => {
									void finish();
								}}
								disabled={passkeyBusy}
								className="rounded-lg border border-slate-700 px-3 py-2 text-sm disabled:opacity-50"
							>
								Позже
							</button>
						</div>
					</section>
				) : (
					<button
						type="button"
						onClick={() => {
							void pair();
						}}
						disabled={busy}
						className="w-full rounded-lg bg-emerald-600 px-4 py-2 font-medium disabled:opacity-50"
					>
						{busy ? "Подключаю устройство…" : "Подключить устройство"}
					</button>
				)}
				{error === undefined ? null : (
					<p role="alert" className="text-sm text-rose-400">
						{error}
					</p>
				)}
			</div>
		</>
	);
}

export const Route = createFileRoute("/pair")({
	validateSearch: parsePairSearch,
	component: PairPage,
});
