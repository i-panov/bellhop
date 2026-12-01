import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { registerServiceWorker } from "./pwa";
import { createAppRouter } from "./router";
import "./styles.css";

const root = document.getElementById("root");
if (!root) {
	throw new Error("root element is missing");
}

const router = createAppRouter();

createRoot(root).render(
	<StrictMode>
		<RouterProvider router={router} />
	</StrictMode>,
);

void registerServiceWorker();
