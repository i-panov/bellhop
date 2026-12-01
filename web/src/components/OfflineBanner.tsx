import { useOnline } from "../hooks/useOnline";

const bannerClass =
	"border-b border-amber-700/60 bg-amber-950/90 px-4 py-2 text-center text-sm text-amber-100";

// OfflineBanner — верхняя плашка «нет сети». Показывается только при
// navigator.onLine === false. Сетевые действия блокируются отдельно через
// useOnline — плашка лишь сообщает о состоянии.
export function OfflineBanner() {
	const online = useOnline();

	if (online) {
		return null;
	}

	return (
		// biome-ignore lint/a11y/useSemanticElements: контракт задачи — плашка объявляется через role="status".
		<div role="status" className={bannerClass}>
			Нет сети — данные могут быть неактуальны
		</div>
	);
}
