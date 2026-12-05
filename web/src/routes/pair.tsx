import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useCallback, useEffect, useRef, useState } from "react";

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
	const pairStarted = useRef(false);
	const [tokenPresent] = useState(() => readToken() !== undefined);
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

	const pair = useCallback(async () => {
		if (submitting.current) {
			return;
		}
		submitting.current = true;
		pairStarted.current = true;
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
			// Токен потрачен и одноразовый: убираем его из адресной строки,
			// не дожидаясь, пока пользователь закроет passkey-промпт.
			window.history.replaceState(
				window.history.state,
				"",
				`${window.location.pathname}${window.location.search}`,
			);
			setPromptOpen(true);
		} catch (err) {
			setError(humanizeError(err));
		} finally {
			submitting.current = false;
			setBusy(false);
		}
	}, []);

	// Ссылка пейринга подключает сразу: токен одноразовый и живёт 10 минут,
	// а лишний клик легко забыть. Без токена (например, после logout) ничего не
	// запускаем и не показываем ошибку. Кнопка ниже нужна для повтора после
	// ошибки. Таймер выводит setState из тела эффекта: React не любит
	// синхронные обновления состояния на монтировании.
	useEffect(() => {
		if (!tokenPresent) {
			return;
		}
		const timer = setTimeout(() => {
			if (pairStarted.current) {
				return;
			}
			void pair();
		}, 0);
		return () => {
			clearTimeout(timer);
		};
	}, [pair, tokenPresent]);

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
							Добавить passkey для входа без QR?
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
				) : tokenPresent ? (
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
				) : (
					<>
						<p className="text-sm text-slate-400">
							Откройте ссылку из QR-кода, который показывает{" "}
							<code className="rounded bg-slate-800 px-1 py-0.5 text-slate-200">
								bellhop pair
							</code>{" "}
							на сервере.
						</p>
						<p className="text-sm text-slate-400">
							Уже подключены?{" "}
							<Link
								to="/login"
								className="text-emerald-400 underline-offset-2 hover:underline"
							>
								Войти по passkey
							</Link>
						</p>
					</>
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
