import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";

import { type ScriptInput, scriptsApi } from "../../../api/scripts";
import { ScriptForm } from "../../../components/ScriptForm";
import { usePasskey } from "../../../hooks/usePasskey";

export const Route = createFileRoute("/_authed/scripts/new")({
	component: NewScriptPage,
});

function NewScriptPage() {
	const navigate = useNavigate();
	const { withStepUp } = usePasskey();

	async function create(input: ScriptInput) {
		// Сохранение dangerous-скрипта защищено step-up: 403 step_up_required
		// лечится passkey и ровно одним повтором.
		await withStepUp(() => scriptsApi.create(input));
		await navigate({ to: "/scripts" });
	}

	return (
		<div className="space-y-4">
			<Link
				to="/scripts"
				className="text-sm text-slate-400 hover:text-slate-200"
			>
				← Все скрипты
			</Link>
			<h1 className="text-lg font-semibold">Новый скрипт</h1>
			<ScriptForm submitLabel="Сохранить" onSubmit={create} />
		</div>
	);
}
