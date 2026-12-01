import "@testing-library/jest-dom/vitest";

// jsdom не реализует scrollTo, а роутер вызывает его при навигации.
window.scrollTo = () => {};

// jsdom не реализует matchMedia, а uPlot читает его уже на импорте.
if (typeof window.matchMedia !== "function") {
	window.matchMedia = (query: string) => ({
		matches: false,
		media: query,
		onchange: null,
		addListener: () => {},
		removeListener: () => {},
		addEventListener: () => {},
		removeEventListener: () => {},
		dispatchEvent: () => false,
	});
}

// jsdom не реализует EventSource. Тесты, которым поток не важен (например,
// переход на дашборд после пейринга), получают молчаливую заглушку; тесты
// потока подменяют её FakeEventSource.
if (typeof globalThis.EventSource === "undefined") {
	globalThis.EventSource = class {
		static readonly CONNECTING = 0;
		static readonly OPEN = 1;
		static readonly CLOSED = 2;
		readonly url: string;
		readyState = 0;
		onopen: ((event: Event) => void) | null = null;
		onerror: ((event: Event) => void) | null = null;
		onmessage: ((event: MessageEvent) => void) | null = null;
		constructor(url: string | URL) {
			this.url = String(url);
		}
		close() {}
		addEventListener() {}
		removeEventListener() {}
		dispatchEvent() {
			return false;
		}
	} as unknown as typeof EventSource;
}
