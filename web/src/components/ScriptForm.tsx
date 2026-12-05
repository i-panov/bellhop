import { type FormEvent, useCallback, useEffect, useState } from "react";

import { humanizeError } from "../api/client";
import { type ScriptInput, scriptsApi } from "../api/scripts";
import type { ScriptFile } from "../api/types";
import { useOnline } from "../hooks/useOnline";
import { mapPasskeyProblem } from "../lib/confirmDangerous";
import { formatArgs, parseArgs } from "../lib/format";

const emptyScript: ScriptInput = {
	name: "",
	description: "",
	kind: "path",
	path: "",
	inline: "",
	args: [],
	workdir: "",
	envFile: "",
	timeoutSec: 300,
	requireConfirm: false,
	dangerous: false,
	notify: false,
	group: "",
	enabled: true,
};

const labelClass = "block text-sm text-slate-300";
const inputClass =
	"mt-1 w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 text-sm outline-none focus:border-emerald-500";

type FieldsProps = {
	values: ScriptInput;
	onChange: (patch: Partial<ScriptInput>) => void;
};

type CommandFieldsProps = FieldsProps & {
	argsText: string;
	onArgsTextChange: (value: string) => void;
	files: ScriptFile[];
	filesDir: string;
	filesBusy: boolean;
	filesError: string | null;
	onRefreshFiles: () => void;
};

function validateScript(input: ScriptInput): string | null {
	if (input.name === "") {
		return "Укажите имя";
	}
	if (input.path === "") {
		return "Выберите файл";
	}
	if (!Number.isInteger(input.timeoutSec) || input.timeoutSec <= 0) {
		return "Таймаут должен быть положительным числом секунд";
	}
	return null;
}

// toInput собирает только записываемые поля: Script с id/createdAt не должен
// уехать в PATCH, иначе сервер получает read-only данные.
function toInput(values: ScriptInput, argsText: string): ScriptInput {
	return {
		name: values.name.trim(),
		description: values.description,
		kind: "path",
		path: values.path,
		inline: "",
		args: parseArgs(argsText),
		workdir: values.workdir,
		envFile: values.envFile,
		timeoutSec: values.timeoutSec,
		requireConfirm: values.requireConfirm,
		dangerous: values.dangerous,
		notify: values.notify,
		group: values.group,
		enabled: values.enabled,
	};
}

function BasicsFields({ values, onChange }: FieldsProps) {
	return (
		<>
			<label className={labelClass} htmlFor="script-name">
				Имя
				<input
					id="script-name"
					value={values.name}
					onChange={(event) => onChange({ name: event.target.value })}
					className={inputClass}
				/>
			</label>
			<label className={labelClass} htmlFor="script-description">
				Описание
				<textarea
					id="script-description"
					value={values.description}
					onChange={(event) => onChange({ description: event.target.value })}
					rows={2}
					className={inputClass}
				/>
			</label>
		</>
	);
}

function CommandFields({
	values,
	argsText,
	onArgsTextChange,
	onChange,
	files,
	filesDir,
	filesBusy,
	filesError,
	onRefreshFiles,
}: CommandFieldsProps) {
	const knownPath = files.some((file) => file.path === values.path);
	return (
		<>
			<label className={labelClass} htmlFor="script-path">
				Файл
				<div className="mt-1 flex gap-2">
					<select
						id="script-path"
						value={values.path}
						onChange={(event) => onChange({ path: event.target.value })}
						className={`${inputClass} mt-0`}
					>
						<option value="">Выберите файл</option>
						{values.path !== "" && !knownPath ? (
							<option value={values.path}>{values.path} (нет в папке)</option>
						) : null}
						{files.map((file) => (
							<option key={file.path} value={file.path}>
								{file.target === undefined
									? file.name
									: `${file.name} → ${file.target}`}
							</option>
						))}
					</select>
					<button
						type="button"
						onClick={onRefreshFiles}
						disabled={filesBusy}
						className="shrink-0 rounded-lg border border-slate-700 px-3 py-2 text-sm disabled:opacity-40"
					>
						{filesBusy ? "Обновляю…" : "Обновить"}
					</button>
				</div>
			</label>
			<p className="text-xs text-slate-500">
				{filesDir === "" ? "Загружаю список файлов…" : `Папка: ${filesDir}`}
			</p>
			{filesError === null ? null : (
				<p role="alert" className="text-xs text-rose-400">
					{filesError}
				</p>
			)}
			{files.length === 0 && !filesBusy && filesError === null ? (
				<p className="text-xs text-slate-500">
					В папке нет исполняемых непустых файлов.
				</p>
			) : null}
			<label className={labelClass} htmlFor="script-args">
				Аргументы (через запятую)
				<input
					id="script-args"
					value={argsText}
					onChange={(event) => onArgsTextChange(event.target.value)}
					placeholder="--fast, /srv/data"
					className={inputClass}
				/>
			</label>
			<label className={labelClass} htmlFor="script-workdir">
				Рабочая папка
				<input
					id="script-workdir"
					value={values.workdir}
					onChange={(event) => onChange({ workdir: event.target.value })}
					placeholder="/home/ilya"
					className={inputClass}
				/>
			</label>
			<label className={labelClass} htmlFor="script-env-file">
				Файл окружения
				<input
					id="script-env-file"
					value={values.envFile}
					onChange={(event) => onChange({ envFile: event.target.value })}
					placeholder="/etc/bellhop/backup.env"
					className={inputClass}
				/>
			</label>
			<label className={labelClass} htmlFor="script-timeout">
				Таймаут, секунд
				<input
					id="script-timeout"
					type="number"
					min={1}
					value={values.timeoutSec}
					onChange={(event) =>
						onChange({ timeoutSec: Number(event.target.value) })
					}
					className={inputClass}
				/>
			</label>
		</>
	);
}

function CheckboxField({
	label,
	checked,
	onChange,
}: {
	label: string;
	checked: boolean;
	onChange: (checked: boolean) => void;
}) {
	return (
		<label className="flex items-center gap-2 text-sm">
			<input
				type="checkbox"
				checked={checked}
				onChange={(event) => onChange(event.target.checked)}
				className="accent-emerald-500"
			/>
			{label}
		</label>
	);
}

function FlagsFields({ values, onChange }: FieldsProps) {
	return (
		<fieldset className="space-y-2 rounded-xl border border-slate-800 p-3">
			<legend className="px-1 text-sm text-slate-300">Дополнительно</legend>
			<CheckboxField
				label="Спрашивать подтверждение перед запуском"
				checked={values.requireConfirm}
				onChange={(checked) => onChange({ requireConfirm: checked })}
			/>
			<CheckboxField
				label="Опасный скрипт: ввод имени и step-up"
				checked={values.dangerous}
				onChange={(checked) => onChange({ dangerous: checked })}
			/>
			<CheckboxField
				label="Присылать уведомление о завершении"
				checked={values.notify}
				onChange={(checked) => onChange({ notify: checked })}
			/>
			<CheckboxField
				label="Скрипт включён"
				checked={values.enabled}
				onChange={(checked) => onChange({ enabled: checked })}
			/>
			<label className={labelClass} htmlFor="script-group">
				Группа
				<input
					id="script-group"
					value={values.group}
					onChange={(event) => onChange({ group: event.target.value })}
					placeholder="Бэкапы"
					className={inputClass}
				/>
			</label>
		</fieldset>
	);
}

export type ScriptFormProps = {
	initial?: ScriptInput;
	submitLabel: string;
	onSubmit: (input: ScriptInput) => Promise<void>;
	onCancel?: () => void;
};

// ScriptForm общий для создания и редактирования: клиентская валидация,
// разбор аргументов и показ серверных ошибок через humanizeError.
export function ScriptForm({
	initial,
	submitLabel,
	onSubmit,
	onCancel,
}: ScriptFormProps) {
	const [values, setValues] = useState<ScriptInput>(() =>
		initial === undefined
			? emptyScript
			: toInput(initial, formatArgs(initial.args)),
	);
	const [argsText, setArgsText] = useState(() =>
		formatArgs((initial ?? emptyScript).args),
	);
	const [error, setError] = useState<string | null>(null);
	const [saved, setSaved] = useState(false);
	const [busy, setBusy] = useState(false);
	const [files, setFiles] = useState<ScriptFile[]>([]);
	const [filesDir, setFilesDir] = useState("");
	const [filesBusy, setFilesBusy] = useState(false);
	const [filesError, setFilesError] = useState<string | null>(null);
	const online = useOnline();

	const loadFiles = useCallback(async () => {
		setFilesBusy(true);
		setFilesError(null);
		try {
			const list = await scriptsApi.files();
			setFiles(list.files);
			setFilesDir(list.dir);
		} catch (cause) {
			setFilesError(humanizeError(cause));
		} finally {
			setFilesBusy(false);
		}
	}, []);

	// Список файлов читается с сервера; таймер выводит setState из тела
	// эффекта, как и в остальных экранах.
	useEffect(() => {
		const timer = setTimeout(() => {
			void loadFiles();
		}, 0);
		return () => {
			clearTimeout(timer);
		};
	}, [loadFiles]);

	const patch = useCallback((next: Partial<ScriptInput>) => {
		setValues((prev) => ({ ...prev, ...next }));
		setSaved(false);
	}, []);

	const changeArgs = useCallback((value: string) => {
		setArgsText(value);
		setSaved(false);
	}, []);

	async function handleSubmit(event: FormEvent<HTMLFormElement>) {
		event.preventDefault();
		if (!online) {
			return;
		}
		const input = toInput(values, argsText);
		const message = validateScript(input);
		if (message !== null) {
			setError(message);
			return;
		}
		setBusy(true);
		setError(null);
		setSaved(false);
		try {
			await onSubmit(input);
			setSaved(true);
		} catch (cause) {
			const problem = mapPasskeyProblem(cause);
			setError(problem === null ? humanizeError(cause) : problem.message);
		} finally {
			setBusy(false);
		}
	}

	return (
		<form
			className="space-y-4"
			onSubmit={(event) => {
				void handleSubmit(event);
			}}
			noValidate
		>
			<BasicsFields values={values} onChange={patch} />
			<CommandFields
				values={values}
				argsText={argsText}
				onArgsTextChange={changeArgs}
				onChange={patch}
				files={files}
				filesDir={filesDir}
				filesBusy={filesBusy}
				filesError={filesError}
				onRefreshFiles={() => {
					void loadFiles();
				}}
			/>
			<FlagsFields values={values} onChange={patch} />
			{error === null ? null : (
				<p role="alert" className="text-sm text-rose-400">
					{error}
				</p>
			)}
			{saved ? (
				<output className="block text-sm text-emerald-400">Сохранено</output>
			) : null}
			<div className="flex gap-2">
				<button
					type="submit"
					disabled={busy || !online}
					title={online ? undefined : "Нет сети"}
					aria-disabled={online ? undefined : true}
					className="rounded-lg bg-emerald-600 px-4 py-2 text-sm font-medium disabled:opacity-40"
				>
					{busy ? "Сохраняем…" : submitLabel}
				</button>
				{onCancel === undefined ? null : (
					<button
						type="button"
						onClick={onCancel}
						className="rounded-lg border border-slate-700 px-4 py-2 text-sm"
					>
						Отмена
					</button>
				)}
			</div>
		</form>
	);
}
