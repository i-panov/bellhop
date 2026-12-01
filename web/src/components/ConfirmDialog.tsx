import * as Dialog from "@radix-ui/react-dialog";
import { useId, useState } from "react";

export type ConfirmDialogProps = {
	open: boolean;
	title: string;
	description?: string;
	confirmLabel?: string;
	cancelLabel?: string;
	tone?: "primary" | "danger";
	busy?: boolean;
	/** Если задано, подтвердить можно только дословно введя это значение. */
	requireText?: string;
	requireTextLabel?: string;
	onCancel: () => void;
	onConfirm: () => void;
};

const confirmTones = new Map<string, string>([
	[
		"danger",
		"bg-rose-600 text-white hover:bg-rose-500 disabled:hover:bg-rose-600",
	],
	[
		"primary",
		"bg-emerald-600 text-white hover:bg-emerald-500 disabled:hover:bg-emerald-600",
	],
]);

// ConfirmDialog — единая модалка подтверждения: удаление скрипта и запуск
// с require_confirm/dangerous. Radix даёт фокус-ловушку и Escape из коробки.
export function ConfirmDialog(props: ConfirmDialogProps) {
	if (!props.open) {
		return null;
	}
	return <ConfirmDialogBody {...props} />;
}

function ConfirmDialogBody({
	title,
	description,
	confirmLabel = "Подтвердить",
	cancelLabel = "Отмена",
	tone = "primary",
	busy = false,
	requireText,
	requireTextLabel = "Введите для подтверждения",
	onCancel,
	onConfirm,
}: ConfirmDialogProps) {
	const [typed, setTyped] = useState("");
	const inputId = useId();
	const matches = requireText === undefined || typed === requireText;

	return (
		<Dialog.Root
			open
			onOpenChange={(next) => {
				if (!next) {
					onCancel();
				}
			}}
		>
			<Dialog.Portal>
				<Dialog.Overlay className="fixed inset-0 z-20 bg-black/70" />
				<Dialog.Content className="fixed top-1/2 left-1/2 z-30 w-[calc(100%-2rem)] max-w-sm -translate-x-1/2 -translate-y-1/2 rounded-2xl border border-slate-800 bg-[#0f172a] p-5 shadow-xl">
					<Dialog.Title className="text-base font-semibold">
						{title}
					</Dialog.Title>
					<Dialog.Description
						className={
							description === undefined
								? "sr-only"
								: "mt-1 text-sm text-slate-400"
						}
					>
						{description ?? "Подтвердите действие."}
					</Dialog.Description>

					{requireText === undefined ? null : (
						<div className="mt-4">
							<label htmlFor={inputId} className="block text-sm text-slate-300">
								{requireTextLabel}
							</label>
							<input
								id={inputId}
								value={typed}
								onChange={(event) => setTyped(event.target.value)}
								autoComplete="off"
								className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 text-sm outline-none focus:border-emerald-500"
							/>
						</div>
					)}

					<div className="mt-5 flex justify-end gap-2">
						<button
							type="button"
							onClick={onCancel}
							disabled={busy}
							className="rounded-lg border border-slate-700 px-3 py-2 text-sm disabled:opacity-40"
						>
							{cancelLabel}
						</button>
						<button
							type="button"
							onClick={onConfirm}
							disabled={!matches || busy}
							className={`rounded-lg px-3 py-2 text-sm font-medium disabled:opacity-40 ${
								confirmTones.get(tone) ?? ""
							}`}
						>
							{confirmLabel}
						</button>
					</div>
				</Dialog.Content>
			</Dialog.Portal>
		</Dialog.Root>
	);
}
