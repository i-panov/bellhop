import { useEffect, useState } from "react";

// useVisible — единый источник видимости вкладки для опроса: начальное
// значение читается синхронно, дальше состояние обновляет visibilitychange.
// Скрытая вкладка не должна тратить трафик и будить радио.
export function useVisible(): boolean {
	const [visible, setVisible] = useState(() => !document.hidden);

	useEffect(() => {
		const handleVisibility = () => setVisible(!document.hidden);
		document.addEventListener("visibilitychange", handleVisibility);
		return () => {
			document.removeEventListener("visibilitychange", handleVisibility);
		};
	}, []);

	return visible;
}
