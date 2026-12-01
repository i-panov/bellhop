import { useEffect, useState } from "react";

import { applyUpdate, UPDATE_AVAILABLE_EVENT } from "../pwa";

const bannerClass =
	"flex items-center justify-between gap-3 border-b border-emerald-700/60 bg-emerald-950/90 px-4 py-2 text-sm text-emerald-50";

// UpdateBanner — плашка о готовой новой версии. Появляется только когда
// service worker уже контролирует страницу (см. pwa.ts), а перезагрузка
// происходит лишь после нажатия «Обновить».
export function UpdateBanner() {
	const [available, setAvailable] = useState(false);

	useEffect(() => {
		const show = () => setAvailable(true);
		window.addEventListener(UPDATE_AVAILABLE_EVENT, show);
		return () => {
			window.removeEventListener(UPDATE_AVAILABLE_EVENT, show);
		};
	}, []);

	if (!available) {
		return null;
	}

	return (
		// biome-ignore lint/a11y/useSemanticElements: контракт задачи — плашка объявляется через role="status".
		<div role="status" className={bannerClass}>
			<span>Доступно обновление</span>
			<button
				type="button"
				onClick={applyUpdate}
				className="rounded-md bg-emerald-600 px-3 py-1 font-medium"
			>
				Обновить
			</button>
		</div>
	);
}
