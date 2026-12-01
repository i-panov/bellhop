# Bellhop v1 — фронтенд, PWA и деплой. План реализации

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** SPA на React с дашбордом, скриптами, Docker и настройками; PWA с офлайн-оболочкой и WebPush; установка одним скриптом под systemd и Caddy.

**Architecture:** Vite-SPA собирается в `internal/webui/dist` и эмбедится в Go-бинарник; роутинг — TanStack Router (file-based, `autoCodeSplitting`); потоковые данные — SSE, без кэш-слоя. Бэкенд и его API описаны в `2026-12-01-bellhop-backend.md` (задачи 1–12 выполняются первыми).

**Tech Stack:** React 19.2, TypeScript 6.0.2, Vite 8.3.8, TanStack Router 1.x, Tailwind 4, shadcn/ui (Radix), uPlot, vite-plugin-pwa 2.0 (injectManifest), workbox, Vitest 4.1, Biome 2.4.5, ESLint 9.39 (type-checked), knip, size-limit.

---

## Поправки после реализации задачи 1

- `"build"` = `vite build && tsc -b` (плагин TanStack генерирует `routeTree.gen.ts` до проверки типов).
- `size-limit`-пути в `web/package.json` — `../internal/webui/dist/...`, потому что npm запускает скрипты из `web/`.
- `web/go.mod` (`module bellhop/web`) изолирует `web/node_modules` от `./...` родительского модуля.
- `web/knip.json` содержит узкий `ignoreDependencies` на восемь UI-зависимостей, которые ещё не импортированы; список сокращать по мере появления импортов.
- `src/sw.ts` — рабочий каркас с `precacheAndRoute(self.__WB_MANIFEST)` (пустой `export {}` ломает injectManifest); задача 8 заменяет его целиком.
- Иконки PWA — временные копии из `fast_chat`, заменить на брендинг Bellhop.
- В задаче 2 появились заглушки `web/src/routes/scripts.tsx` и `docker.tsx` (нужны типизированному `Link`). В задачах 5 и 6 их **удалить** перед созданием `scripts/index.tsx`, `scripts/$id.tsx`, `docker/index.tsx`, `docker/$id.tsx`, иначе вложенные маршруты отрендерятся внутри заглушки без `<Outlet/>`.
- `pair.test.tsx` не должен ждать `dashboard-placeholder`: в задаче 2 он переведён на проверку `router.state.location.pathname`.
- Ошибки бэкенда приходят кодами на английском; переводить на русский на клиенте через `humanizeError` из `web/src/api/client.ts`.

## Правила выполнения

1. **Коммиты — только по явному разрешению автора.**
2. Node 24.19 / npm 12 (проверено на машине). `export PATH=/usr/local/go/bin:$PATH` — для сборки Go.
3. Гейт после задачи: `make lint` (biome + eslint + golangci) и `make test` (vitest + go test) зелёные.
4. Стиль: табы, двойные кавычки, LF — как в `fast_chat`, иначе Biome переформатирует.
5. Лимиты ESLint: файл ≤ 500 строк, функция ≤ 200, statements ≤ 65, complexity ≤ 30. Большие экраны делим на компоненты, а не отключаем правило.

## Карта файлов

```
web/package.json
web/tsconfig.json
web/vite.config.ts
web/biome.json                 копия из fast_chat
web/eslint.config.mjs          копия из fast_chat
web/index.html
web/src/main.tsx
web/src/test/setup.ts
web/src/router.tsx
web/src/routeTree.gen.ts       генерируется плагином
web/src/styles.css
web/src/api/client.ts          fetch-обёртка и типы API
web/src/api/types.ts
web/src/hooks/useSSE.ts
web/src/hooks/useMetrics.ts
web/src/hooks/usePush.ts
web/src/hooks/usePasskey.ts
web/src/components/Tile.tsx
web/src/components/MetricChart.tsx
web/src/components/Shell.tsx
web/src/routes/__root.tsx
web/src/routes/index.tsx
web/src/routes/scripts/index.tsx
web/src/routes/scripts/new.tsx
web/src/routes/scripts/$id.tsx
web/src/routes/runs/$runId.tsx
web/src/routes/docker/index.tsx
web/src/routes/docker/$id.tsx
web/src/routes/settings.tsx
web/src/routes/pair.tsx
web/src/sw.ts
internal/webui/embed.go       //go:embed all:dist + SPA-fallback
deploy/bellhop.service
deploy/bellhop.env.example
deploy/Caddyfile
deploy/install.sh
```

---

### Task 1: Каркас фронтенда и эмбед

**Files:**
- Create: `web/package.json`, `web/tsconfig.json`, `web/vite.config.ts`, `web/index.html`, `web/src/main.tsx`, `web/src/styles.css`, `internal/webui/embed.go`

- [ ] **Step 1: Создать `package.json`**

```json
{
  "name": "bellhop-web",
  "private": true,
  "type": "module",
  "scripts": {
    "dev": "vite",
    "build": "tsc -b && vite build",
    "preview": "vite preview",
    "test": "vitest run",
    "format": "biome format --write",
    "lint": "biome check && eslint .",
    "lint:fix": "biome check --write && eslint . --fix",
    "deadcode": "knip",
    "size": "size-limit"
  },
  "dependencies": {
    "@radix-ui/react-dialog": "^1.1.15",
    "@radix-ui/react-switch": "^1.2.6",
    "@simplewebauthn/browser": "^13.2.2",
    "@tanstack/react-router": "^1.114.3",
    "class-variance-authority": "^0.7.1",
    "clsx": "^2.1.1",
    "lucide-react": "^0.545.0",
    "react": "^19.2.0",
    "react-dom": "^19.2.0",
    "tailwind-merge": "^3.3.1",
    "uplot": "^1.6.32"
  },
  "devDependencies": {
    "@biomejs/biome": "2.4.5",
    "@eslint/js": "^9.39.5",
    "@playwright/test": "^1.64.1",
    "@size-limit/file": "^13.0.3",
    "@tailwindcss/vite": "^4.1.18",
    "@tanstack/router-plugin": "^1.132.0",
    "@testing-library/jest-dom": "^6.9.1",
    "@testing-library/react": "^16.3.2",
    "@types/node": "^25.9.1",
    "@types/react": "^19.2.0",
    "@types/react-dom": "^19.2.0",
    "@vitejs/plugin-react": "^6.0.1",
    "@vitest/coverage-v8": "^4.1.12",
    "eslint": "^9.39.4",
    "eslint-plugin-react": "^7.37.5",
    "eslint-plugin-react-hooks": "^7.1.1",
    "eslint-plugin-sonarjs": "^4.2.0",
    "globals": "^17.11.0",
    "jsdom": "^29.1.1",
    "knip": "^6.33.0",
    "size-limit": "^13.0.3",
    "tailwindcss": "^4.1.18",
    "typescript": "^6.0.2",
    "typescript-eslint": "^8.74.0",
    "vite": "^8.3.8",
    "vite-plugin-pwa": "^2.0.0",
    "vitest": "^4.1.12",
    "workbox-core": "^7.3.0",
    "workbox-precaching": "^7.3.0",
    "workbox-routing": "^7.3.0"
  },
  "size-limit": [
    { "path": "internal/webui/dist/assets/index-*.js", "limit": "350 kB" },
    { "path": "internal/webui/dist/assets/*.css", "limit": "120 kB" }
  ]
}
```

- [ ] **Step 2: Добавить setup для тестов**

```ts
// web/src/test/setup.ts
import "@testing-library/jest-dom/vitest";
```

Без него матчеры вроде `toBeInTheDocument()` не типизируются и падают в рантайме.

- [ ] **Step 3: Скопировать строгие конфиги линтеров**

```bash
cd /home/ilya/Projects/server-panel/web
cp ../../fast_chat/frontend/biome.json biome.json
cp ../../fast_chat/frontend/eslint.config.mjs eslint.config.mjs
cp ../../fast_chat/frontend/tsconfig.json tsconfig.json
grep -n 'routeTree.gen.ts' biome.json eslint.config.mjs
```
Expected: обе строки на месте (TanStack генерирует файл, его нельзя линтить).

- [ ] **Step 4: Настроить tsconfig под Vite-сборку**

В `web/tsconfig.json` привести `compilerOptions` к виду: `"types": ["vite/client", "node"]`, `"noEmit": true`, `"jsx": "react-jsx"`, `"moduleResolution": "bundler"`, `"paths": { "@/*": ["./src/*"] }`; `include` заменить на `["src", "*.config.ts"]`. Файл `routeTree.gen.ts` плагин добавляет в сборку сам, в `include` его не пишем.

- [ ] **Step 5: Создать `vite.config.ts`**

```ts
import tailwindcss from "@tailwindcss/vite";
import { tanstackRouter } from "@tanstack/router-plugin/vite";
import react from "@vitejs/plugin-react";
import { VitePWA } from "vite-plugin-pwa";
import { configDefaults, defineConfig } from "vitest/config";

export default defineConfig({
	plugins: [
		tanstackRouter({ target: "react", autoCodeSplitting: true }),
		react(),
		tailwindcss(),
		VitePWA({
			strategies: "injectManifest",
			srcDir: "src",
			filename: "sw.ts",
			injectRegister: false,
			manifest: {
				name: "Bellhop",
				short_name: "Bellhop",
				description: "Панель управления домашним сервером",
				theme_color: "#111827",
				background_color: "#111827",
				display: "standalone",
				start_url: "/",
				icons: [
					{ src: "icon-192.png", sizes: "192x192", type: "image/png" },
					{ src: "icon-512.png", sizes: "512x512", type: "image/png" },
					{ src: "icon-maskable-512.png", sizes: "512x512", type: "image/png", purpose: "maskable" },
				],
			},
			devOptions: { enabled: false },
		}),
	],
	build: {
		outDir: "../internal/webui/dist",
		emptyOutDir: true,
	},
	server: {
		proxy: { "/api": "http://127.0.0.1:8080" },
	},
	test: {
		environment: "jsdom",
		globals: true,
		setupFiles: ["./src/test/setup.ts"],
		exclude: [...configDefaults.exclude, "e2e/**"],
	},
});
```

- [ ] **Step 6: Написать `index.html` и точку входа**

```html
<!doctype html>
<html lang="ru">
	<head>
		<meta charset="UTF-8" />
		<meta name="viewport" content="width=device-width, initial-scale=1" />
		<meta name="theme-color" content="#111827" />
		<title>Bellhop</title>
	</head>
	<body>
		<div id="root"></div>
		<script type="module" src="/src/main.tsx"></script>
	</body>
</html>
```

```tsx
// web/src/main.tsx
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { router } from "./router";
import "./styles.css";

const root = document.getElementById("root");
if (!root) {
	throw new Error("root element is missing");
}

createRoot(root).render(
	<StrictMode>
		<RouterProvider router={router} />
	</StrictMode>,
);
```

```css
/* web/src/styles.css */
@import "tailwindcss";

:root {
	color-scheme: dark;
}

body {
	margin: 0;
	background: #0b1220;
	color: #e5e7eb;
	font-family: system-ui, -apple-system, "Segoe UI", sans-serif;
}
```

- [ ] **Step 7: Эмбед и SPA-fallback в Go**

```go
// internal/webui/embed.go
// Package webui отдаёт встроенную SPA и поддерживает history-fallback.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var files embed.FS

// Handler отдаёт статику, а на неизвестные не-API пути — index.html.
func Handler() http.Handler {
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		clean := path.Clean(r.URL.Path)
		if clean != "/" {
			if _, err := fs.Stat(sub, strings.TrimPrefix(clean, "/")); err != nil {
				r.URL.Path = "/"
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}
```

В `internal/httpapi/server.go` смонтировать fallback последним:

```go
s.mux.Handle("/", webui.Handler())
```

Порядок важен: более специфичные `/api/...` выигрывают у `/` в `http.ServeMux`.

- [ ] **Step 8: Проверить сборку и эмбед**

```bash
cd /home/ilya/Projects/server-panel/web
npm install
npm run build
cd ..
export PATH=/usr/local/go/bin:$PATH
go build ./... && go test ./internal/webui/ 2>/dev/null || true
```
Expected: `internal/webui/dist/index.html` существует, `go build ./...` проходит.

- [ ] **Step 9: `git add web internal/webui`

---

### Task 2: API-клиент, роутер и оболочка

**Files:**
- Create: `web/src/api/types.ts`, `web/src/api/client.ts`, `web/src/router.tsx`, `web/src/routes/__root.tsx`, `web/src/components/Shell.tsx`, `web/src/routes/pair.tsx`

- [ ] **Step 1: Типы API**

```ts
// web/src/api/types.ts
export type Snapshot = {
	at: string;
	cpu: number;
	load1: number;
	load5: number;
	load15: number;
	memTotal: number;
	memUsed: number;
	swapTotal: number;
	swapUsed: number;
	tempC: number;
	diskUsed: number;
	diskTotal: number;
	uptimeSec: number;
};

export type Script = {
	id: number;
	name: string;
	description: string;
	kind: "path" | "inline";
	path: string;
	inline: string;
	args: string[];
	workdir: string;
	envFile: string;
	timeoutSec: number;
	requireConfirm: boolean;
	dangerous: boolean;
	notify: boolean;
	group: string;
	enabled: boolean;
};

export type Run = {
	id: number;
	scriptId: number;
	status: "running" | "success" | "failed" | "timeout" | "canceled";
	exitCode: number;
	startedAt: string;
	finishedAt: string;
	logPath: string;
};

export type Container = {
	id: string;
	name: string;
	image: string;
	state: string;
	health: string;
	project: string;
	cpu: number;
	memUsed: number;
	memMax: number;
};
```

- [ ] **Step 2: Клиент**

```ts
// web/src/api/client.ts
export class ApiError extends Error {
	readonly code: string;

	constructor(code: string, message: string) {
		super(message);
		this.code = code;
	}
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
	const response = await fetch(path, {
		...init,
		credentials: "same-origin",
		headers: {
			"Content-Type": "application/json",
			"X-Requested-With": "bellhop",
			...init?.headers,
		},
	});

	if (response.status === 204) {
		return undefined as T;
	}

	const body = await response.json().catch(() => null);
	if (!response.ok) {
		throw new ApiError(body?.code ?? "http", body?.message ?? response.statusText);
	}
	return body as T;
}

export const api = {
	get: <T,>(path: string) => request<T>(path),
	post: <T,>(path: string, body?: unknown) =>
		request<T>(path, { method: "POST", body: JSON.stringify(body ?? {}) }),
	patch: <T,>(path: string, body: unknown) =>
		request<T>(path, { method: "PATCH", body: JSON.stringify(body) }),
	del: <T,>(path: string) => request<T>(path, { method: "DELETE" }),
};

export const streamURL = (path: string) => path;
```

- [ ] **Step 3: Роутер и guard**

```tsx
// web/src/router.tsx
import { createRouter } from "@tanstack/react-router";

import { routeTree } from "./routeTree.gen";

export const router = createRouter({
	routeTree,
	defaultPreload: "intent",
	context: { session: undefined },
});

declare module "@tanstack/react-router" {
	interface Register {
		router: typeof router;
	}
}
```

```tsx
// web/src/routes/__root.tsx
import { createRootRouteWithContext, Outlet, redirect } from "@tanstack/react-router";

import { Shell } from "../components/Shell";
import { api } from "../api/client";

type Session = { deviceName: string };

export const Route = createRootRouteWithContext<{ session: Session | undefined }>()({
	beforeLoad: async ({ location }) => {
		if (location.pathname.startsWith("/pair")) {
			return { session: undefined };
		}
		try {
			const session = await api.get<Session>("/api/session");
			return { session };
		} catch {
			throw redirect({ to: "/pair" });
		}
	},
	component: () => (
		<Shell>
			<Outlet />
		</Shell>
	),
});
```

- [ ] **Step 4: Оболочка**

```tsx
// web/src/components/Shell.tsx
import { Link } from "@tanstack/react-router";
import { Container, LayoutDashboard, ScrollText, Settings } from "lucide-react";
import type { ReactNode } from "react";

const links = [
	{ to: "/", label: "Обзор", icon: LayoutDashboard },
	{ to: "/scripts", label: "Скрипты", icon: ScrollText },
	{ to: "/docker", label: "Docker", icon: Container },
	{ to: "/settings", label: "Настройки", icon: Settings },
] as const;

export function Shell({ children }: { children: ReactNode }) {
	return (
		<div className="mx-auto flex min-h-dvh max-w-3xl flex-col">
			<header className="sticky top-0 z-10 border-b border-slate-800 bg-slate-950/90 px-4 py-3 backdrop-blur">
				<strong className="text-lg">Bellhop</strong>
			</header>
			<main className="flex-1 px-4 py-4">{children}</main>
			<nav className="sticky bottom-0 grid grid-cols-4 border-t border-slate-800 bg-slate-950/95">
				{links.map(({ to, label, icon: Icon }) => (
					<Link
						key={to}
						to={to}
						className="flex flex-col items-center gap-1 py-2 text-xs text-slate-400 [&.active]:text-emerald-400"
					>
						<Icon size={18} aria-hidden />
						{label}
					</Link>
				))}
			</nav>
		</div>
	);
}
```

- [ ] **Step 5: Экран пейринга**

```tsx
// web/src/routes/pair.tsx
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useState } from "react";

import { api, ApiError } from "../api/client";

export const Route = createFileRoute("/pair")({
	component: PairPage,
});

function PairPage() {
	const navigate = useNavigate();
	const [error, setError] = useState<string>();
	const [busy, setBusy] = useState(false);

	async function submit() {
		const token = window.location.hash.replace(/^#t=/, "");
		if (!token) {
			setError("В ссылке нет токена пейринга");
			return;
		}
		setBusy(true);
		try {
			await api.post("/api/pair", { token });
			window.history.replaceState(null, "", "/pair");
			await navigate({ to: "/" });
		} catch (err) {
			setError(err instanceof ApiError ? err.message : "Не удалось спарить устройство");
		} finally {
			setBusy(false);
		}
	}

	return (
		<div className="mx-auto mt-16 max-w-sm space-y-4 text-center">
			<h1 className="text-xl font-semibold">Подключение устройства</h1>
			<p className="text-sm text-slate-400">
				Токен берётся из QR-кода и действует 10 минут.
			</p>
			<button
				type="button"
				onClick={submit}
				disabled={busy}
				className="w-full rounded-lg bg-emerald-600 px-4 py-2 font-medium disabled:opacity-50"
			>
				{busy ? "Подключаю…" : "Подключить"}
			</button>
			{error ? <p className="text-sm text-rose-400">{error}</p> : null}
		</div>
	);
}
```

- [ ] **Step 6: Проверить сборку и линтеры**

```bash
cd /home/ilya/Projects/server-panel/web
npm run build && npm run lint
```
Expected: сборка без ошибок TS, Biome и ESLint — 0 ошибок.

- [ ] **Step 7: `git add web/src`

---

### Task 3: SSE-хуки

**Files:**
- Create: `web/src/hooks/useSSE.ts`, `web/src/hooks/useMetrics.ts`

- [ ] **Step 1: Падающий тест хука**

```tsx
// web/src/hooks/useSSE.test.tsx
import { renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { useSSE } from "./useSSE";

class FakeEventSource {
	static instances: FakeEventSource[] = [];
	onmessage: ((event: MessageEvent) => void) | null = null;
	closed = false;
	constructor(readonly url: string) {
		FakeEventSource.instances.push(this);
	}
	close() {
		this.closed = true;
	}
}

describe("useSSE", () => {
	afterEach(() => {
		FakeEventSource.instances = [];
	});

	it("delivers parsed messages", async () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const received: unknown[] = [];

		renderHook(() =>
			useSSE("/api/stream/metrics", (data) => received.push(data)),
		);

		const source = FakeEventSource.instances[0];
		source?.onmessage?.({ data: JSON.stringify({ cpu: 42 }) } as MessageEvent);

		await waitFor(() => expect(received).toEqual([{ cpu: 42 }]));
	});
});
```

- [ ] **Step 2: Прогнать — падает**

Run: `npm test -- --run src/hooks/useSSE.test.tsx`
Expected: FAIL — `useSSE` не существует.

- [ ] **Step 3: Реализовать хук**

```ts
// web/src/hooks/useSSE.ts
import { useEffect, useRef } from "react";

export function useSSE<T>(url: string, onEvent: (data: T) => void) {
	const handler = useRef(onEvent);
	handler.current = onEvent;

	useEffect(() => {
		const source = new EventSource(url);
		source.onmessage = (event) => {
			try {
				handler.current(JSON.parse(event.data) as T);
			} catch {
				// битое сообщение пропускаем: поток не должен ронять экран
			}
		};
		return () => source.close();
	}, [url]);
}
```

- [ ] **Step 4: Хук метрик**

```ts
// web/src/hooks/useMetrics.ts
import { useEffect, useState } from "react";

import { api } from "../api/client";
import type { Snapshot } from "../api/types";
import { useSSE } from "./useSSE";

type Range = "1h" | "24h";

export function useMetrics() {
	const [latest, setLatest] = useState<Snapshot | null>(null);
	const [series, setSeries] = useState<Snapshot[]>([]);
	const [range, setRange] = useState<Range>("1h");

	useEffect(() => {
		api.get<Snapshot>("/api/metrics/now").then(setLatest).catch(() => setLatest(null));
	}, []);

	useEffect(() => {
		api
			.get<Snapshot[]>(`/api/metrics/history?range=${range}`)
			.then(setSeries)
			.catch(() => setSeries([]));
	}, [range]);

	useSSE<Snapshot>("/api/stream/metrics", (snapshot) => {
		setLatest(snapshot);
		setSeries((prev) => [...prev.slice(-239), snapshot]);
	});

	return { latest, series, range, setRange };
}
```

- [ ] **Step 5: Прогнать тесты и линтеры**

```bash
npm test -- --run src/hooks/useSSE.test.tsx && npm run lint
```
Expected: PASS, 0 ошибок.

- [ ] **Step 6: `git add web/src/hooks`

---

### Task 4: Дашборд — плитки и графики

**Files:**
- Create: `web/src/components/Tile.tsx`, `web/src/components/MetricChart.tsx`, `web/src/routes/index.tsx`

- [ ] **Step 1: Плитка**

```tsx
// web/src/components/Tile.tsx
import type { ReactNode } from "react";

export function Tile({
	label,
	value,
	hint,
	children,
}: {
	label: string;
	value: string;
	hint?: string;
	children?: ReactNode;
}) {
	return (
		<section className="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
			<h2 className="text-xs uppercase tracking-wide text-slate-400">{label}</h2>
			<p className="mt-1 text-2xl font-semibold tabular-nums">{value}</p>
			{hint ? <p className="text-xs text-slate-500">{hint}</p> : null}
			{children}
		</section>
	);
}
```

- [ ] **Step 2: График на uPlot**

```tsx
// web/src/components/MetricChart.tsx
import { useEffect, useRef } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";

type Point = { at: string; value: number };

export function MetricChart({ points, unit }: { points: Point[]; unit: string }) {
	const host = useRef<HTMLDivElement>(null);
	const chart = useRef<uPlot | null>(null);

	useEffect(() => {
		if (!host.current) {
			return;
		}
		const opts: uPlot.Options = {
			width: host.current.clientWidth || 320,
			height: 160,
			series: [{}, { label: unit, stroke: "#34d399", width: 2 }],
			axes: [{ stroke: "#64748b" }, { stroke: "#64748b" }],
			legend: { show: false },
			cursor: { show: false },
		};
		chart.current = new uPlot(opts, [[], []], host.current);
		return () => {
			chart.current?.destroy();
			chart.current = null;
		};
	}, [unit]);

	useEffect(() => {
		if (!chart.current || points.length === 0) {
			return;
		}
		const xs = points.map((p) => new Date(p.at).getTime() / 1000);
		const ys = points.map((p) => p.value);
		chart.current.setData([xs, ys]);
	}, [points]);

	return <div ref={host} className="mt-3 w-full" />;
}
```

- [ ] **Step 3: Экран обзора**

```tsx
// web/src/routes/index.tsx
import { createFileRoute } from "@tanstack/react-router";

import { MetricChart } from "../components/MetricChart";
import { Tile } from "../components/Tile";
import { useMetrics } from "../hooks/useMetrics";

export const Route = createFileRoute("/")({
	component: Dashboard,
});

const gb = (bytes: number) => `${(bytes / 1024 ** 3).toFixed(1)} ГБ`;

function Dashboard() {
	const { latest, series, range, setRange } = useMetrics();

	if (!latest) {
		return <p className="text-sm text-slate-400">Жду первые замеры…</p>;
	}

	return (
		<div className="space-y-4">
			<div className="flex items-center justify-between">
				<h1 className="text-lg font-semibold">Сервер</h1>
				<div className="flex gap-1 rounded-lg bg-slate-900 p-1 text-xs">
					{(["1h", "24h"] as const).map((item) => (
						<button
							key={item}
							type="button"
							onClick={() => setRange(item)}
							className={`rounded px-2 py-1 ${range === item ? "bg-emerald-600" : "text-slate-400"}`}
						>
							{item === "1h" ? "час" : "сутки"}
						</button>
					))}
				</div>
			</div>

			<div className="grid grid-cols-2 gap-3">
				<Tile label="CPU" value={`${latest.cpu.toFixed(0)}%`} hint={`load ${latest.load1.toFixed(2)}`} />
				<Tile label="Температура" value={`${latest.tempC.toFixed(1)} °C`} />
				<Tile label="RAM" value={gb(latest.memUsed)} hint={`из ${gb(latest.memTotal)}`} />
				<Tile
					label="Диск"
					value={`${((latest.diskUsed / latest.diskTotal) * 100).toFixed(0)}%`}
					hint={`${gb(latest.diskUsed)} из ${gb(latest.diskTotal)}`}
				/>
			</div>

			<section className="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
				<h2 className="text-xs uppercase tracking-wide text-slate-400">CPU, {range}</h2>
				<MetricChart points={series.map((s) => ({ at: s.at, value: s.cpu }))} unit="%" />
			</section>
		</div>
	);
}
```

- [ ] **Step 4: Тест рендера плитки**

```tsx
// web/src/components/Tile.test.tsx
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Tile } from "./Tile";

describe("Tile", () => {
	it("renders label and value", () => {
		render(<Tile label="CPU" value="13%" hint="load 0.4" />);
		expect(screen.getByText("CPU")).toBeInTheDocument();
		expect(screen.getByText("13%")).toBeInTheDocument();
	});
});
```

- [ ] **Step 5: Прогон**

```bash
npm test -- --run src/components/Tile.test.tsx && npm run lint
```
Expected: PASS.

- [ ] **Step 6: `git add web/src/components web/src/routes/index.tsx`

---

### Task 5: Экраны скриптов и живой лог

**Files:**
- Create: `web/src/routes/scripts/index.tsx`, `web/src/routes/scripts/new.tsx`, `web/src/routes/scripts/$id.tsx`, `web/src/routes/runs/$runId.tsx`, `web/src/components/ConfirmDialog.tsx`

- [ ] **Step 1: Список скриптов**

```tsx
// web/src/routes/scripts/index.tsx
import { Link, createFileRoute } from "@tanstack/react-router";
import { Play } from "lucide-react";
import { useEffect, useState } from "react";

import { api } from "../../api/client";
import type { Script } from "../../api/types";

export const Route = createFileRoute("/scripts/")({
	component: ScriptsPage,
});

function ScriptsPage() {
	const [items, setItems] = useState<Script[]>([]);

	useEffect(() => {
		api.get<Script[]>("/api/scripts").then(setItems).catch(() => setItems([]));
	}, []);

	async function run(script: Script) {
		if (script.requireConfirm && !window.confirm(`Запустить «${script.name}»?`)) {
			return;
		}
		await api.post(`/api/scripts/${script.id}/run`);
	}

	return (
		<div className="space-y-3">
			<div className="flex items-center justify-between">
				<h1 className="text-lg font-semibold">Скрипты</h1>
				<Link to="/scripts/new" className="rounded-lg bg-emerald-600 px-3 py-1 text-sm">
					Добавить
				</Link>
			</div>

			{items.length === 0 ? <p className="text-sm text-slate-400">Пока пусто.</p> : null}

			<ul className="space-y-2">
				{items.map((script) => (
					<li key={script.id} className="flex items-center gap-3 rounded-xl border border-slate-800 bg-slate-900/60 p-3">
						<div className="min-w-0 flex-1">
							<Link to="/scripts/$id" params={{ id: String(script.id) }} className="font-medium">
								{script.name}
							</Link>
							<p className="truncate text-xs text-slate-500">
								{script.kind === "path" ? script.path : script.inline}
							</p>
						</div>
						<button
							type="button"
							onClick={() => run(script)}
							disabled={!script.enabled}
							aria-label={`Запустить ${script.name}`}
							className="rounded-lg bg-emerald-600 p-2 disabled:opacity-40"
						>
							<Play size={16} />
						</button>
					</li>
				))}
			</ul>
		</div>
	);
}
```

- [ ] **Step 2: Форма создания**

```tsx
// web/src/routes/scripts/new.tsx
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useState } from "react";

import { api } from "../../api/client";

export const Route = createFileRoute("/scripts/new")({
	component: NewScriptPage,
});

function NewScriptPage() {
	const navigate = useNavigate();
	const [name, setName] = useState("");
	const [path, setPath] = useState("/home/ilya/scripts/");
	const [timeout, setTimeoutSec] = useState(300);
	const [error, setError] = useState<string>();
	const [dangerous, setDangerous] = useState(false);
	const [notify, setNotify] = useState(true);

	async function submit(event: React.FormEvent) {
		event.preventDefault();
		setError(undefined);
		try {
			await api.post("/api/scripts", {
				name,
				kind: "path",
				path,
				timeoutSec: timeout,
				dangerous,
				notify,
				enabled: true,
			});
			await navigate({ to: "/scripts" });
		} catch (err) {
			setError(err instanceof Error ? err.message : "Не удалось сохранить");
		}
	}

	return (
		<form onSubmit={submit} className="space-y-3">
			<h1 className="text-lg font-semibold">Новый скрипт</h1>
			<label className="block text-sm">
				Имя
				<input value={name} onChange={(e) => setName(e.target.value)} required className="mt-1 w-full rounded-lg bg-slate-900 p-2" />
			</label>
			<label className="block text-sm">
				Путь
				<input value={path} onChange={(e) => setPath(e.target.value)} required className="mt-1 w-full rounded-lg bg-slate-900 p-2" />
			</label>
			<label className="block text-sm">
				Таймаут, секунд
				<input type="number" min={1} value={timeout} onChange={(e) => setTimeoutSec(Number(e.target.value))} className="mt-1 w-full rounded-lg bg-slate-900 p-2" />
			</label>
			<label className="flex items-center gap-2 text-sm">
				<input type="checkbox" checked={dangerous} onChange={(e) => setDangerous(e.target.checked)} />
				Опасный: требовать имя и биометрию
			</label>
			<label className="flex items-center gap-2 text-sm">
				<input type="checkbox" checked={notify} onChange={(e) => setNotify(e.target.checked)} />
				Присылать push по завершении
			</label>
			{error ? <p className="text-sm text-rose-400">{error}</p> : null}
			<button type="submit" className="rounded-lg bg-emerald-600 px-4 py-2">Сохранить</button>
		</form>
	);
}
```

- [ ] **Step 3: Экран запуска с живым логом**

```tsx
// web/src/routes/runs/$runId.tsx
import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";

import { api } from "../../api/client";
import type { Run } from "../../api/types";
import { useSSE } from "../../hooks/useSSE";

export const Route = createFileRoute("/runs/$runId")({
	component: RunPage,
});

function RunPage() {
	const { runId } = Route.useParams();
	const [lines, setLines] = useState<string[]>([]);
	const [run, setRun] = useState<Run | null>(null);
	const tail = useRef<HTMLDivElement>(null);

	useEffect(() => {
		api
			.get<Run>(`/api/runs/${runId}`)
			.then(setRun)
			.catch(() => setRun(null));
	}, [runId]);

	useSSE<{ line: string }>(`/api/stream/runs/${runId}`, ({ line }) => {
		setLines((prev) => (prev.length > 2000 ? [...prev.slice(-1500), line] : [...prev, line]));
	});

	useEffect(() => {
		tail.current?.scrollIntoView({ block: "end" });
	}, []);

	return (
		<div className="space-y-3">
			<h1 className="text-lg font-semibold">Запуск #{runId}</h1>
			{run ? (
				<p className="text-sm text-slate-400">
					{run.status} · код {run.exitCode}
				</p>
			) : null}
			<pre className="max-h-[60dvh] overflow-auto rounded-xl bg-black/60 p-3 text-xs text-slate-200">
				{lines.join("\n")}
				<div ref={tail} />
			</pre>
			{run?.status === "running" ? (
				<button
					type="button"
					onClick={() => api.post(`/api/runs/${runId}/cancel`)}
					className="rounded-lg bg-rose-600 px-4 py-2 text-sm"
				>
					Остановить
				</button>
			) : null}
		</div>
	);
}
```

- [ ] **Step 4: Прогон**

```bash
npm test -- --run && npm run lint
```
Expected: PASS, линтеры чистые. Если ESLint ругается на `window.confirm`, заменить на `@radix-ui/react-dialog` в отдельном компоненте `ConfirmDialog`.

- [ ] **Step 5: Экран одного скрипта**

```tsx
// web/src/routes/scripts/$id.tsx
import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";

import { api } from "../../api/client";
import type { Run, Script } from "../../api/types";

export const Route = createFileRoute("/scripts/$id")({
	component: ScriptPage,
});

function ScriptPage() {
	const { id } = Route.useParams();
	const [script, setScript] = useState<Script | null>(null);
	const [runs, setRuns] = useState<Run[]>([]);

	useEffect(() => {
		api
			.get<Script[]>("/api/scripts")
			.then((items) => setScript(items.find((item) => String(item.id) === id) ?? null))
			.catch(() => setScript(null));
		api
			.get<Run[]>(`/api/runs?script_id=${id}&limit=20`)
			.then(setRuns)
			.catch(() => setRuns([]));
	}, [id]);

	if (!script) {
		return <p className="text-sm text-slate-400">Скрипт не найден.</p>;
	}

	return (
		<div className="space-y-4">
			<h1 className="text-lg font-semibold">{script.name}</h1>
			<p className="text-xs text-slate-500">{script.kind === "path" ? script.path : script.inline}</p>
			<p className="text-xs text-slate-500">
				таймаут {script.timeoutSec} с · {script.dangerous ? "опасный" : "обычный"} ·{" "}
				{script.notify ? "push включён" : "без push"}
			</p>
			<ul className="space-y-1">
				{runs.map((run) => (
					<li key={run.id} className="flex justify-between rounded-lg bg-slate-900/60 p-2 text-xs">
						<a href={`/runs/${run.id}`} className="text-emerald-400">
							#{run.id} · {run.status}
						</a>
						<span className="text-slate-500">код {run.exitCode}</span>
					</li>
				))}
			</ul>
		</div>
	);
}
```

- [ ] **Step 6: `git add web/src/routes`

---

### Task 6: Docker-экран

**Files:**
- Create: `web/src/routes/docker/index.tsx`, `web/src/routes/docker/$id.tsx`

- [ ] **Step 1: Список и действия**

```tsx
// web/src/routes/docker/index.tsx
import { Link, createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";

import { api } from "../../api/client";
import type { Container } from "../../api/types";

export const Route = createFileRoute("/docker/")({
	component: DockerPage,
});

function DockerPage() {
	const [items, setItems] = useState<Container[]>([]);
	const [error, setError] = useState<string>();

	useEffect(() => {
		api
			.get<Container[]>("/api/docker/containers")
			.then(setItems)
			.catch((err) => setError(err instanceof Error ? err.message : "Docker недоступен"));
	}, []);

	async function action(id: string, name: string) {
		if (!window.confirm(`Перезапустить ${name}?`)) {
			return;
		}
		await api.post(`/api/docker/containers/${id}/restart`);
		setItems((prev) => prev.map((item) => (item.id === id ? { ...item, state: "restarting" } : item)));
	}

	if (error) {
		return <p className="text-sm text-rose-400">{error}</p>;
	}

	return (
		<ul className="space-y-2">
			{items.map((item) => (
				<li key={item.id} className="rounded-xl border border-slate-800 bg-slate-900/60 p-3">
					<div className="flex items-center justify-between gap-2">
						<Link to="/docker/$id" params={{ id: item.id }} className="font-medium">
							{item.name}
						</Link>
						<span className="text-xs text-slate-400">{item.state}</span>
					</div>
					<p className="text-xs text-slate-500">
						{item.image} · CPU {item.cpu.toFixed(1)}% · RAM {(item.memUsed / 1024 ** 2).toFixed(0)} МБ
					</p>
					<button
						type="button"
						onClick={() => action(item.id, item.name)}
						className="mt-2 rounded-lg border border-slate-700 px-3 py-1 text-xs"
					>
						Перезапустить
					</button>
				</li>
			))}
		</ul>
	);
}
```

- [ ] **Step 2: Логи контейнера**

```tsx
// web/src/routes/docker/$id.tsx
import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";

import { useSSE } from "../../hooks/useSSE";

export const Route = createFileRoute("/docker/$id")({
	component: ContainerLogsPage,
});

function ContainerLogsPage() {
	const { id } = Route.useParams();
	const [lines, setLines] = useState<string[]>([]);

	useSSE<string>(`/api/stream/docker/${id}/logs`, (line) => {
		setLines((prev) => (prev.length > 1000 ? [...prev.slice(-800), line] : [...prev, line]));
	});

	return (
		<pre className="max-h-[70dvh] overflow-auto rounded-xl bg-black/60 p-3 text-xs">
			{lines.join("\n")}
		</pre>
	);
}
```

Импорты в файле: `createFileRoute`, `useState`, `useSSE`.

- [ ] **Step 3: Прогон**

```bash
npm run build && npm run lint
```
Expected: PASS.

- [ ] **Step 4: `git add web/src/routes/docker`

---

### Task 7: Настройки, passkey, push

**Files:**
- Create: `web/src/routes/settings.tsx`, `web/src/hooks/usePasskey.ts`, `web/src/hooks/usePush.ts`

- [ ] **Step 1: Passkey-хук**

```ts
// web/src/hooks/usePasskey.ts
import { startAuthentication, startRegistration } from "@simplewebauthn/browser";

import { api } from "../api/client";

export async function registerPasskey() {
	const options = await api.post<PublicKeyCredentialCreationOptionsJSON>(
		"/api/auth/passkey/register/begin",
	);
	const credential = await startRegistration({ optionsJSON: options });
	await api.post("/api/auth/passkey/register/finish", credential);
}

export async function loginWithPasskey() {
	const options = await api.post<PublicKeyCredentialRequestOptionsJSON>("/api/auth/login/begin");
	const assertion = await startAuthentication({ optionsJSON: options });
	await api.post("/api/auth/login/finish", assertion);
}

export async function stepUp() {
	const options = await api.post<PublicKeyCredentialRequestOptionsJSON>("/api/stepup/begin");
	const assertion = await startAuthentication({ optionsJSON: options });
	await api.post("/api/stepup/finish", assertion);
}
```

Типы `PublicKeyCredentialCreationOptionsJSON` и `PublicKeyCredentialRequestOptionsJSON` импортировать из `@simplewebauthn/browser`, не описывать вручную.

- [ ] **Step 2: Push-хук**

```ts
// web/src/hooks/usePush.ts
import { api } from "../api/client";

function base64ToBytes(value: string): Uint8Array {
	const padded = value.replace(/-/g, "+").replace(/_/g, "/");
	const raw = atob(padded + "=".repeat((4 - (padded.length % 4)) % 4));
	return Uint8Array.from(raw, (char) => char.charCodeAt(0));
}

export async function enablePush(): Promise<void> {
	const permission = await Notification.requestPermission();
	if (permission !== "granted") {
		throw new Error("Уведомления запрещены в браузере");
	}
	const { publicKey } = await api.get<{ publicKey: string }>("/api/push/vapid");
	const registration = await navigator.serviceWorker.ready;
	const subscription = await registration.pushManager.subscribe({
		userVisibleOnly: true,
		applicationServerKey: base64ToBytes(publicKey),
	});
	const json = subscription.toJSON() as { endpoint: string; keys: { p256dh: string; auth: string } };
	await api.post("/api/push/subscribe", {
		endpoint: json.endpoint,
		p256dh: json.keys.p256dh,
		auth: json.keys.auth,
	});
}
```

- [ ] **Step 3: Экран настроек**

```tsx
// web/src/routes/settings.tsx
import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";

import { api } from "../api/client";
import { registerPasskey, stepUp } from "../hooks/usePasskey";
import { enablePush } from "../hooks/usePush";

export const Route = createFileRoute("/settings")({
	component: SettingsPage,
});

type Device = { id: number; name: string; lastSeen: string };

function SettingsPage() {
	const [devices, setDevices] = useState<Device[]>([]);
	const [message, setMessage] = useState<string>();

	useEffect(() => {
		api.get<Device[]>("/api/devices").then(setDevices).catch(() => setDevices([]));
	}, []);

	async function revoke(id: number) {
		await stepUp();
		await api.del(`/api/devices/${id}`);
		setDevices((prev) => prev.filter((item) => item.id !== id));
	}

	return (
		<div className="space-y-6">
			<section className="space-y-2">
				<h2 className="text-sm uppercase text-slate-400">Это устройство</h2>
				<button
					type="button"
					onClick={() => registerPasskey().then(() => setMessage("Passkey добавлен"))}
					className="rounded-lg bg-emerald-600 px-3 py-2 text-sm"
				>
					Добавить passkey
				</button>
				<button
					type="button"
					onClick={() => enablePush().then(() => setMessage("Push включён"))}
					className="ml-2 rounded-lg border border-slate-700 px-3 py-2 text-sm"
				>
					Включить уведомления
				</button>
				{message ? <p className="text-xs text-emerald-400">{message}</p> : null}
			</section>

			<section className="space-y-2">
				<h2 className="text-sm uppercase text-slate-400">Устройства</h2>
				<ul className="space-y-2">
					{devices.map((device) => (
						<li key={device.id} className="flex items-center justify-between rounded-lg bg-slate-900/60 p-3 text-sm">
							<span>{device.name}</span>
							<button type="button" onClick={() => revoke(device.id)} className="text-rose-400">
								Отозвать
							</button>
						</li>
					))}
				</ul>
			</section>
		</div>
	);
}
```

- [ ] **Step 4: Прогон**

```bash
npm run build && npm run lint
```
Expected: PASS.

- [ ] **Step 5: `git add web/src/routes/settings.tsx web/src/hooks`

---

### Task 8: Service worker, PWA и регистрация

**Files:**
- Create: `web/src/sw.ts`, `web/src/pwa.ts`
- Modify: `web/src/main.tsx`

- [ ] **Step 1: Service worker**

```ts
// web/src/sw.ts
import { cleanupOutdatedCaches, precacheAndRoute } from "workbox-precaching";

declare const self: ServiceWorkerGlobalScope & {
	__WB_MANIFEST: Array<{ url: string; revision: string | null }>;
};

precacheAndRoute(self.__WB_MANIFEST);
cleanupOutdatedCaches();

self.addEventListener("install", () => {
	void self.skipWaiting();
});

self.addEventListener("activate", (event) => {
	event.waitUntil(self.clients.claim());
});

self.addEventListener("fetch", (event) => {
	const url = new URL(event.request.url);
	if (url.pathname.startsWith("/api/")) {
		event.respondWith(fetch(event.request));
	}
});

self.addEventListener("push", (event) => {
	const payload = event.data?.json() as { title?: string; body?: string; url?: string } | undefined;
	event.waitUntil(
		self.registration.showNotification(payload?.title ?? "Bellhop", {
			body: payload?.body ?? "",
			data: { url: payload?.url ?? "/" },
		}),
	);
});

self.addEventListener("notificationclick", (event) => {
	event.notification.close();
	const url = event.notification.data?.url ?? "/";
	event.waitUntil(self.clients.openWindow(url));
});

export {};
```

- [ ] **Step 2: Регистрация и обработка обновлений**

```ts
// web/src/pwa.ts
export function registerServiceWorker(): void {
	if (!("serviceWorker" in navigator) || import.meta.env.DEV) {
		return;
	}
	window.addEventListener("load", () => {
		void navigator.serviceWorker.register("/sw.js", { scope: "/" });
	});
}
```

```tsx
// web/src/main.tsx — полная версия
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { registerServiceWorker } from "./pwa";
import { router } from "./router";
import "./styles.css";

const root = document.getElementById("root");
if (!root) {
	throw new Error("root element is missing");
}

registerServiceWorker();

createRoot(root).render(
	<StrictMode>
		<RouterProvider router={router} />
	</StrictMode>,
);
```

- [ ] **Step 3: Офлайн-плашка**

```tsx
// web/src/components/OfflineBanner.tsx
import { useEffect, useState } from "react";

export function OfflineBanner() {
	const [offline, setOffline] = useState(!navigator.onLine);

	useEffect(() => {
		const on = () => setOffline(false);
		const off = () => setOffline(true);
		window.addEventListener("online", on);
		window.addEventListener("offline", off);
		return () => {
			window.removeEventListener("online", on);
			window.removeEventListener("offline", off);
		};
	}, []);

	return offline ? (
		<div className="bg-amber-600/90 px-4 py-2 text-center text-sm">Нет связи — данные не обновляются</div>
	) : null;
}
```

Вставить `<OfflineBanner />` в `Shell` первым элементом.

- [ ] **Step 4: Собрать и проверить манифест**

```bash
npm run build
node -e "const m=require('./internal/webui/dist/manifest.webmanifest');console.log(m.name,m.display,m.start_url)"
```
Expected: `Bellhop standalone /`. Если `require` не читает `.webmanifest`, открыть файл и проверить глазами.

- [ ] **Step 5: Проверить офлайн вручную**

`npm run preview` → DevTools → Application → Service Workers: активен; Network → Offline → перезагрузка: страница открывается, виден баннер «Нет связи».

- [ ] **Step 6: `git add web/src/sw.ts web/src/pwa.ts web/src/main.tsx web/src/components/OfflineBanner.tsx`

---

### Task 9: Деплой — unit, env, Caddy, install.sh

**Files:**
- Create: `deploy/bellhop.service`, `deploy/bellhop.env.example`, `deploy/Caddyfile`, `deploy/install.sh`

- [ ] **Step 1: Unit**

```ini
[Unit]
Description=Bellhop server panel
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
User=root
EnvironmentFile=-/etc/bellhop/bellhop.env
ExecStart=/usr/local/bin/bellhop serve
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
```

- [ ] **Step 2: Пример окружения**

```bash
# deploy/bellhop.env.example
BELLHOP_LISTEN=127.0.0.1:8080
BELLHOP_PUBLIC_URL=https://bellhop.example.com
BELLHOP_DATA_DIR=/var/lib/bellhop
BELLHOP_SCRIPT_ROOTS=/home/ilya/scripts
BELLHOP_DOCKER_HOST=unix:///var/run/docker.sock
BELLHOP_PAIR_TTL=10m
BELLHOP_SESSION_TTL=720h
BELLHOP_STEPUP_TTL=5m
BELLHOP_RUN_LOG_MAX=10485760
BELLHOP_RUN_PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
BELLHOP_RUN_HOME=/root
BELLHOP_TRUST_PROXY=true
```

- [ ] **Step 3: Caddyfile**

```
bellhop.example.com {
    encode zstd gzip
    header {
        Strict-Transport-Security "max-age=31536000; includeSubDomains"
        X-Content-Type-Options "nosniff"
        Referrer-Policy "no-referrer"
        X-Frame-Options "DENY"
    }
    reverse_proxy 127.0.0.1:8080 {
        flush_interval -1
    }
}
```

- [ ] **Step 4: install.sh**

```bash
#!/usr/bin/env bash
set -euo pipefail

BIN_SRC="${1:-./bin/bellhop}"
PREFIX="/usr/local/bin"
CONF_DIR="/etc/bellhop"
DATA_DIR="/var/lib/bellhop"

if [[ $EUID -ne 0 ]]; then
	echo "install.sh запускается от root" >&2
	exit 1
fi
if [[ ! -x "$BIN_SRC" ]]; then
	echo "бинарник $BIN_SRC не найден: сначала make build" >&2
	exit 1
fi

install -Dm755 "$BIN_SRC" "$PREFIX/bellhop"
install -d -m755 "$CONF_DIR"
install -d -m700 "$DATA_DIR"
if [[ ! -f "$CONF_DIR/bellhop.env" ]]; then
	install -m600 deploy/bellhop.env.example "$CONF_DIR/bellhop.env"
	echo "создан $CONF_DIR/bellhop.env — впиши BELLHOP_PUBLIC_URL"
fi
install -Dm644 deploy/bellhop.service /etc/systemd/system/bellhop.service

systemctl daemon-reload
echo "дальше: systemctl enable --now bellhop, затем bellhop pair"
```

- [ ] **Step 5: Проверить скрипт и unit синтаксически**

```bash
bash -n deploy/install.sh
systemd-analyze verify deploy/bellhop.service 2>&1 | head -5 || true
```
Expected: `bash -n` без вывода; `systemd-analyze` не сообщает об ошибках (предупреждения о путях допустимы).

- [ ] **Step 6: `git add deploy`

---

### Task 10: Финальные гейты

**Files:** нет новых, только проверки.

- [ ] **Step 1: Собрать всё**

```bash
cd /home/ilya/Projects/server-panel
export PATH=/usr/local/go/bin:$PATH
make build
ls -lh bin/bellhop
```
Expected: бинарник существует, `bin/bellhop version` печатает версию.

- [ ] **Step 2: Линтеры и тесты**

```bash
make lint
make test
cd web && npm run lint && npm test -- --run && cd ..
```
Expected: 0 issues, все тесты PASS.

- [ ] **Step 3: Мёртвый код и бюджет бандла**

```bash
cd web && npm run deadcode && npm run size
```
Expected: knip не находит неиспользуемых экспортов; size-limit — в пределах лимитов.

- [ ] **Step 4: Установка на сервере (ручной пункт)**

Пометить как `[manual]`: `sudo ./deploy/install.sh`, правка `/etc/bellhop/bellhop.env`, `systemctl enable --now bellhop`, `bellhop pair`, сканирование QR телефоном, проверка дашборда, запуск скрипта, включение push на iPhone (только установленная PWA, iOS 16.4+).

- [ ] **Step 5: Итоговая сверка со спекой**

Пройти чек-лист приёмки из спеки (раздел 3) по пунктам и записать результат в `docs/superpowers/plans/2026-12-01-bellhop-acceptance.md`.

---

## Проверка полноты (spec coverage)

| Требование спеки | Задача |
|---|---|
| SPA на React, TanStack Router, deep links | 1, 2, 5 |
| дашборд, плитки, графики 1ч/24ч | 4 |
| скрипты: список, форма, запуск, живой лог, стоп | 5 |
| Docker: список, действия, логи | 6 |
| настройки: устройства, passkey, push | 7 |
| PWA: манифест, SW, офлайн | 8 |
| systemd, Caddy, install.sh | 9 |
| линтеры Biome/ESLint, бюджеты бандла | 1, 10 |
| SPA-fallback в Go | 1 |
