import { createRouter, type RouterHistory } from "@tanstack/react-router";

import { setUnauthorizedHandler } from "./api/client";
import { invalidateSession } from "./api/session";
import type { Session } from "./api/types";
import { routeTree } from "./routeTree.gen";

// createAppRouter — единственная точка создания роутера: приложение
// подставляет браузерную history, тесты — memory-history.
export function createAppRouter(history?: RouterHistory) {
	const router = createRouter({
		routeTree,
		history,
		context: { session: undefined as Session | undefined },
	});

	setUnauthorizedHandler(() => {
		// Без хеша: в нём может лежать токен пейринга (`#t=…`), а он не должен
		// уезжать в открытый query-параметр redirect.
		const { pathname, searchStr } = router.state.location;
		invalidateSession();
		void router
			.navigate({
				to: "/login",
				search: { redirect: `${pathname}${searchStr}` },
				replace: true,
			})
			.catch(() => undefined);
	});

	return router;
}

export type AppRouter = ReturnType<typeof createAppRouter>;

declare module "@tanstack/react-router" {
	interface Register {
		router: AppRouter;
	}
}
