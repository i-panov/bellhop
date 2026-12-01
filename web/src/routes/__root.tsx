import { createRootRouteWithContext, Outlet } from "@tanstack/react-router";

import type { Session } from "../api/types";

export const Route = createRootRouteWithContext<{
	session: Session | undefined;
}>()({
	component: () => <Outlet />,
});
