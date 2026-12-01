import { useNavigate } from "@tanstack/react-router";
import { Play } from "lucide-react";
import { useState } from "react";

import { ApiError, humanizeError } from "../api/client";
import { scriptsApi } from "../api/scripts";
import type { Script } from "../api/types";
import { useOnline } from "../hooks/useOnline";
import { usePasskey } from "../hooks/usePasskey";
import {
	confirmDangerous,
	PasskeyRequiredError,
} from "../lib/confirmDangerous";
import { ConfirmDialog } from "./ConfirmDialog";

export type ScriptRunButtonProps = {
	script: Script;
};

/**
 * ScriptRunButton запускает скрипт: модалка для require_confirm, ввод имени
 * для dangerous, переход в живой журнал запуска. Обработка 409 already_running
 * живёт здесь же — экраны список/детали просто ставят кнопку.
 */
export function ScriptRunButton({ script }: ScriptRunButtonProps) {
	const navigate = useNavigate();
	const online = useOnline();
	const { withStepUp } = usePasskey();
	const [confirming, setConfirming] = useState(false);
	const [pending, setPending] = useState(false);
	const [error, setError] = useState<string | null>(null);

	async function execute() {
		setPending(true);
		setError(null);
		try {
			const run = () => scriptsApi.run(script.id);
			// Опасный запуск идёт через step-up; обычный — напрямую и без
			// passkey-церемонии.
			const result = script.dangerous
				? await confirmDangerous(script.name, withStepUp, run)
				: await run();
			const { runId } = result;
			setConfirming(false);
			await navigate({
				to: "/runs/$runId",
				params: { runId: String(runId) },
			});
		} catch (cause) {
			setConfirming(false);
			setError(
				cause instanceof PasskeyRequiredError
					? cause.message
					: humanizeError(cause),
			);
			// 409 already_running: бэкенд отдаёт id активного запуска, чтобы
			// пользователь попал в его журнал, а не остался у списка.
			if (cause instanceof ApiError && cause.runId !== undefined) {
				await navigate({
					to: "/runs/$runId",
					params: { runId: String(cause.runId) },
				});
			}
		} finally {
			setPending(false);
		}
	}

	function requestRun() {
		if (!online) {
			return;
		}
		setError(null);
		if (script.requireConfirm || script.dangerous) {
			setConfirming(true);
			return;
		}
		void execute();
	}

	return (
		<div className="flex flex-col items-stretch gap-1">
			<button
				type="button"
				onClick={requestRun}
				disabled={!online || !script.enabled || pending}
				title={
					online ? (script.enabled ? undefined : "Скрипт выключен") : "Нет сети"
				}
				aria-disabled={online ? undefined : true}
				className="flex items-center justify-center gap-1 rounded-lg bg-emerald-600 px-3 py-2 text-sm font-medium disabled:opacity-40"
			>
				<Play size={14} aria-hidden />
				{pending ? "Запуск…" : "Запустить"}
			</button>
			{error === null ? null : (
				<p role="alert" className="text-xs text-rose-400">
					{error}
				</p>
			)}
			<ConfirmDialog
				open={confirming}
				title={`Запустить «${script.name}»?`}
				description={
					script.dangerous
						? "Опасный скрипт выполнится на сервере. Введите имя, чтобы подтвердить запуск."
						: "Скрипт выполнится на сервере. Подтвердите запуск."
				}
				requireText={script.dangerous ? script.name : undefined}
				requireTextLabel={`Введите имя «${script.name}»`}
				confirmLabel="Запустить"
				busy={pending}
				onCancel={() => {
					if (!pending) {
						setConfirming(false);
					}
				}}
				onConfirm={() => {
					void execute();
				}}
			/>
		</div>
	);
}
