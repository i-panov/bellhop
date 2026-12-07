// SecurityNotice — результат passkey-операции, который показывает экран
// настроек. Тип живёт вне components, чтобы hooks не зависели от UI.
export type SecurityNotice =
	| { kind: "registered" }
	| { kind: "unavailable" }
	| { kind: "no_passkey" }
	| { kind: "error"; message: string };
