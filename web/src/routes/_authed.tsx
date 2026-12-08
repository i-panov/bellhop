import {
	createFileRoute,
	type ErrorComponentProps,
	Outlet,
	redirect,
	useRouter,
} from "@tanstack/react-router";

import { ApiError, humanizeError } from "../api/client";
import { getSession } from "../api/session";
import { Shell } from "../components/Shell";
import { LiveProvider } from "../hooks/useLiveEvents";
import { useOnline } from "../hooks/useOnline";

export const Route = createFileRoute("/_authed")({
	beforeLoad: async ({ location }) => {
		try {
			await getSession();
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) {
				// Без хэша: в нём может лежать токен пейринга (`#t=…`), а он не
				// должен уезжать в открытый query-параметр redirect.
				const { pathname, searchStr } = location;
				// TanStack Router распознаёт редирект по объекту, а не по Error.
				// eslint-disable-next-line @typescript-eslint/only-throw-error
				throw redirect({
					to: "/login",
					search: { redirect: `${pathname}${searchStr}` },
				});
			}
			throw error instanceof Error
				? error
				: new Error("session request failed");
		}
	},
	component: () => (
		<LiveProvider>
			<Shell>
				<Outlet />
			</Shell>
		</LiveProvider>
	),
	errorComponent: AuthedError,
});

function AuthedError({ error, reset }: ErrorComponentProps) {
	const router = useRouter();
	const online = useOnline();

	function retry() {
		reset();
		void router.invalidate();
	}

	return (
		<Shell>
			<div className="mx-auto mt-16 max-w-sm space-y-4 text-center">
				<p role="alert" className="text-sm text-rose-400">
					{online ? humanizeError(error) : "Нет сети — проверьте подключение"}
				</p>
				<button
					type="button"
					onClick={retry}
					className="w-full rounded-lg bg-emerald-600 px-4 py-2 font-medium"
				>
					Повторить
				</button>
			</div>
		</Shell>
	);
}
