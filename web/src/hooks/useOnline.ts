import { useEffect, useState } from "react";

// useOnline — единый источник navigator.onLine для плашки «нет сети» и для
// блокировки сетевых действий. События online/offline приходят от браузера,
// начальное значение читаем синхронно, чтобы первый рендер не мигал.
export function useOnline(): boolean {
	const [online, setOnline] = useState(() => navigator.onLine);

	useEffect(() => {
		const goOnline = () => setOnline(true);
		const goOffline = () => setOnline(false);
		window.addEventListener("online", goOnline);
		window.addEventListener("offline", goOffline);
		return () => {
			window.removeEventListener("online", goOnline);
			window.removeEventListener("offline", goOffline);
		};
	}, []);

	return online;
}
