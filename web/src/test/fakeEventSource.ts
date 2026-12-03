type Listener = (event: Event) => void;

// FakeEventSource — минимальная замена браузерного EventSource для тестов:
// запоминает инстансы и позволяет вручную доставлять именованные события.
export class FakeEventSource {
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSED = 2;

	static instances: FakeEventSource[] = [];

	readonly url: string;
	readyState: number = FakeEventSource.CONNECTING;
	closed = false;
	onopen: ((event: Event) => void) | null = null;
	onerror: ((event: Event) => void) | null = null;
	onmessage: ((event: MessageEvent) => void) | null = null;

	private readonly listeners = new Map<string, Set<Listener>>();

	constructor(url: string) {
		this.url = url;
		FakeEventSource.instances.push(this);
	}

	static reset() {
		FakeEventSource.instances = [];
	}

	static first(): FakeEventSource {
		const source = FakeEventSource.instances[0];
		if (source === undefined) {
			throw new Error("EventSource was not created");
		}
		return source;
	}

	// find ищет поток по URL: на авторизованных экранах всегда есть общий
	// /api/stream/events, поэтому «первый инстанс» — не экранный поток.
	static find(url: string): FakeEventSource | undefined {
		return FakeEventSource.instances.find((source) => source.url === url);
	}

	static require(url: string): FakeEventSource {
		const source = FakeEventSource.find(url);
		if (source === undefined) {
			throw new Error(`EventSource ${url} was not created`);
		}
		return source;
	}

	close() {
		this.closed = true;
		this.readyState = FakeEventSource.CLOSED;
	}

	addEventListener(type: string, listener: Listener) {
		const bucket = this.listeners.get(type) ?? new Set<Listener>();
		bucket.add(listener);
		this.listeners.set(type, bucket);
	}

	removeEventListener(type: string, listener: Listener) {
		this.listeners.get(type)?.delete(listener);
	}

	open() {
		this.readyState = FakeEventSource.OPEN;
		this.onopen?.(new Event("open"));
	}

	fail() {
		this.readyState = FakeEventSource.CLOSED;
		this.onerror?.(new Event("error"));
	}

	emit(type: string, data: unknown) {
		const event = new MessageEvent(type, { data: JSON.stringify(data) });
		if (type === "message") {
			this.onmessage?.(event);
			return;
		}
		for (const listener of this.listeners.get(type) ?? []) {
			listener(event);
		}
	}
}
