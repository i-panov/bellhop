import { Link } from "@tanstack/react-router";
import { Container, LayoutDashboard, ScrollText, Settings } from "lucide-react";
import type { ReactNode } from "react";

import { OfflineBanner } from "./OfflineBanner";
import { UpdateBanner } from "./UpdateBanner";

const links = [
	{ to: "/", label: "Обзор", icon: LayoutDashboard },
	{ to: "/scripts", label: "Скрипты", icon: ScrollText },
	{ to: "/docker", label: "Docker", icon: Container },
	{ to: "/settings", label: "Настройки", icon: Settings },
] as const;

export function Shell({ children }: { children: ReactNode }) {
	return (
		<div
			data-testid="app-shell"
			className="mx-auto flex min-h-dvh max-w-3xl flex-col"
		>
			<OfflineBanner />
			<UpdateBanner />
			<header className="sticky top-0 z-10 border-b border-slate-800 bg-[#0b1220]/90 px-4 pt-[env(safe-area-inset-top)] pb-3 backdrop-blur">
				<strong className="block pt-3 text-lg">Bellhop</strong>
			</header>
			<main className="flex-1 px-4 py-4">{children}</main>
			<nav
				aria-label="Основная навигация"
				className="sticky bottom-0 grid grid-cols-4 border-t border-slate-800 bg-[#0b1220]/95 pb-[env(safe-area-inset-bottom)]"
			>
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
