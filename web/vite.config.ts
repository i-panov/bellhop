import path from "node:path";

import tailwindcss from "@tailwindcss/vite";
import { tanstackRouter } from "@tanstack/router-plugin/vite";
import react from "@vitejs/plugin-react";
import { VitePWA } from "vite-plugin-pwa";
import { defineConfig } from "vitest/config";

export default defineConfig({
	plugins: [
		tanstackRouter({
			target: "react",
			autoCodeSplitting: true,
			// Тесты живут рядом с роутами, но роутами не являются.
			routeFileIgnorePattern: ".*\\.test\\.tsx?",
		}),
		react(),
		tailwindcss(),
		VitePWA({
			strategies: "injectManifest",
			srcDir: "src",
			filename: "sw.ts",
			injectRegister: false,
			injectManifest: {
				// Иконки и manifest.webmanifest плагин добавляет сам (по
				// манифесту), здесь — только остальная статика оболочки.
				globPatterns: ["**/*.{js,css,html,svg,woff,woff2}"],
				// SW не минифицируем: он грузится один раз, а читаемые имена
				// событий ("push", "notificationclick") упрощают отладку.
				minify: false,
			},
			manifest: {
				id: "/",
				name: "Bellhop",
				short_name: "Bellhop",
				description: "Панель управления домашним сервером",
				lang: "ru",
				theme_color: "#0b1220",
				background_color: "#0b1220",
				display: "standalone",
				orientation: "portrait",
				scope: "/",
				start_url: "/",
				icons: [
					{
						src: "icon-192.png",
						sizes: "192x192",
						type: "image/png",
						purpose: "any",
					},
					{
						src: "icon-512.png",
						sizes: "512x512",
						type: "image/png",
						purpose: "any",
					},
					{
						src: "icon-maskable-512.png",
						sizes: "512x512",
						type: "image/png",
						purpose: "maskable",
					},
				],
			},
			devOptions: { enabled: false },
		}),
	],
	build: { outDir: "../internal/webui/dist", emptyOutDir: true },
	resolve: {
		alias: { "@": path.resolve(import.meta.dirname, "src") },
	},
	server: { proxy: { "/api": "http://127.0.0.1:8080" } },
	test: {
		environment: "jsdom",
		globals: true,
		setupFiles: ["./src/test/setup.ts"],
	},
});
