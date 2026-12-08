import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { setUnauthorizedHandler } from "../api/client";
import { invalidateSession } from "../api/session";
import { FakeEventSource } from "../test/fakeEventSource";
import { useSSE } from "./useSSE";

function firstSource(): FakeEventSource {
	return FakeEventSource.first();
}

let hidden = false;

function setHidden(value: boolean) {
	hidden = value;
	Object.defineProperty(document, "hidden", {
		configurable: true,
		get: () => hidden,
	});
	Object.defineProperty(document, "visibilityState", {
		configurable: true,
		get: () => (hidden ? "hidden" : "visible"),
	});
	document.dispatchEvent(new Event("visibilitychange"));
}

function resetHidden() {
	hidden = false;
	Reflect.deleteProperty(document, "hidden");
	Reflect.deleteProperty(document, "visibilityState");
}

describe("useSSE", () => {
	afterEach(() => {
		FakeEventSource.reset();
		vi.useRealTimers();
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
		resetHidden();
		setUnauthorizedHandler(() => undefined);
		invalidateSession();
	});

	it("opens when visible and delivers parsed messages, skipping broken JSON", () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const received: unknown[] = [];

		const { result } = renderHook(() =>
			useSSE<{ cpu: number }>("/api/stream/metrics", {
				onMessage: (data) => received.push(data),
			}),
		);

		const source = firstSource();
		expect(source.url).toBe("/api/stream/metrics");
		expect(result.current.status).toBe("connecting");

		act(() => source.open());
		expect(result.current.status).toBe("open");

		act(() => source.emit("message", { cpu: 42 }));
		expect(received).toEqual([{ cpu: 42 }]);

		act(() => {
			source.onmessage?.(new MessageEvent("message", { data: "{broken" }));
		});
		expect(received).toHaveLength(1);
	});

	it("listens to the named event the backend actually sends", () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const received: unknown[] = [];

		renderHook(() =>
			useSSE<{ cpu: number }>("/api/stream/metrics", {
				eventName: "metrics",
				onMessage: (data) => received.push(data),
			}),
		);

		act(() => firstSource().emit("metrics", { cpu: 7 }));
		expect(received).toEqual([{ cpu: 7 }]);
	});

	it("does not create a source while disabled", () => {
		vi.stubGlobal("EventSource", FakeEventSource);

		const { result, rerender } = renderHook(
			({ enabled }: { enabled: boolean }) =>
				useSSE("/api/stream/metrics", {
					enabled,
					onMessage: () => undefined,
				}),
			{ initialProps: { enabled: false } },
		);

		expect(FakeEventSource.instances).toHaveLength(0);
		expect(result.current.status).toBe("idle");

		rerender({ enabled: true });
		expect(FakeEventSource.instances).toHaveLength(1);
	});

	it("keeps the connection when only callbacks change", () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const received: string[] = [];

		const { rerender } = renderHook(
			({ suffix }: { suffix: string }) =>
				useSSE<{ value: string }>("/api/stream/metrics", {
					onMessage: (data) => received.push(`${data.value}${suffix}`),
				}),
			{ initialProps: { suffix: "a" } },
		);

		rerender({ suffix: "b" });
		expect(FakeEventSource.instances).toHaveLength(1);

		act(() => firstSource().emit("message", { value: "x" }));
		expect(received).toEqual(["xb"]);
	});

	it("keeps the documented behaviour when event names change for the same url", () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const onLine = vi.fn();
		const onDone = vi.fn();
		const initialEvents: Record<string, (data: unknown) => void> = {
			line: onLine,
		};

		const { rerender } = renderHook(
			({ events }: { events: Record<string, (data: unknown) => void> }) =>
				useSSE<unknown>("/api/stream/run/1", {
					eventName: "line",
					events,
					onMessage: () => undefined,
				}),
			{ initialProps: { events: initialEvents } },
		);
		const source = firstSource();

		act(() => source.emit("line", { line: "a" }));
		expect(onLine).toHaveBeenCalledTimes(1);

		// Имена событий постоянны для url: смена набора без смены url/enabled
		// не пересоздаёт соединение — нужен новый url или enabled-флип.
		rerender({ events: { done: onDone } });
		expect(FakeEventSource.instances).toHaveLength(1);

		// Подписки тоже сняты один раз при монтировании: новое имя без
		// слушателя не доставляется, а старое имя уже некому обработать —
		// оба молчат предсказуемо, а не падают.
		act(() => source.emit("done", { status: "ok" }));
		expect(onDone).not.toHaveBeenCalled();
		act(() => source.emit("line", { line: "b" }));
		expect(onLine).toHaveBeenCalledTimes(1);
	});

	it("closes on offline and reconnects with catch-up on online", () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const onReconnect = vi.fn();

		renderHook(() =>
			useSSE("/api/stream/metrics", {
				onMessage: () => undefined,
				onReconnect,
			}),
		);
		const first = firstSource();

		act(() => {
			window.dispatchEvent(new Event("offline"));
		});
		expect(first.closed).toBe(true);

		act(() => {
			window.dispatchEvent(new Event("online"));
		});
		expect(FakeEventSource.instances).toHaveLength(2);
		expect(onReconnect).toHaveBeenCalledTimes(1);
	});

	it("closes after the hidden debounce and reconnects with catch-up on return", async () => {
		vi.useFakeTimers();
		vi.stubGlobal("EventSource", FakeEventSource);
		let caughtUp = false;
		const onReconnect = vi.fn(async () => {
			await Promise.resolve();
			caughtUp = true;
		});

		const { result } = renderHook(() =>
			useSSE("/api/stream/metrics", {
				onMessage: () => undefined,
				onReconnect,
			}),
		);
		const first = firstSource();

		act(() => setHidden(true));
		act(() => {
			vi.advanceTimersByTime(9_999);
		});
		expect(first.closed).toBe(false);

		act(() => {
			vi.advanceTimersByTime(1);
		});
		expect(first.closed).toBe(true);
		expect(result.current.status).toBe("closed");
		expect(onReconnect).not.toHaveBeenCalled();

		act(() => setHidden(false));
		expect(FakeEventSource.instances).toHaveLength(2);
		expect(onReconnect).toHaveBeenCalledTimes(1);
		expect(result.current.status).toBe("connecting");

		await act(async () => {
			await Promise.resolve();
		});
		expect(caughtUp).toBe(true);
	});

	it("does not close or refetch on a quick hide/show within the debounce", () => {
		vi.useFakeTimers();
		vi.stubGlobal("EventSource", FakeEventSource);
		const onReconnect = vi.fn();

		renderHook(() =>
			useSSE("/api/stream/metrics", {
				onMessage: () => undefined,
				onReconnect,
			}),
		);
		const first = firstSource();

		act(() => setHidden(true));
		act(() => {
			vi.advanceTimersByTime(5_000);
		});
		act(() => setHidden(false));
		act(() => {
			vi.advanceTimersByTime(20_000);
		});

		expect(first.closed).toBe(false);
		expect(FakeEventSource.instances).toHaveLength(1);
		expect(onReconnect).not.toHaveBeenCalled();
	});

	it("closes immediately on pagehide and reconnects on pageshow", () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const onReconnect = vi.fn();

		renderHook(() =>
			useSSE("/api/stream/metrics", {
				onMessage: () => undefined,
				onReconnect,
			}),
		);
		const first = firstSource();

		act(() => {
			window.dispatchEvent(new Event("pagehide"));
		});
		expect(first.closed).toBe(true);

		act(() => {
			window.dispatchEvent(new Event("pageshow"));
		});
		expect(FakeEventSource.instances).toHaveLength(2);
		expect(onReconnect).toHaveBeenCalledTimes(1);
	});

	it("closes the source and reports unauthorized when a fatal error is a dead session", async () => {
		const unauthorized = vi.fn();
		setUnauthorizedHandler(unauthorized);
		invalidateSession();
		const fetchMock = vi.fn().mockResolvedValue(
			new Response(
				JSON.stringify({ code: "unauthorized", message: "No session" }),
				{
					status: 401,
					headers: { "Content-Type": "application/json" },
				},
			),
		);
		vi.stubGlobal("fetch", fetchMock);
		vi.stubGlobal("EventSource", FakeEventSource);

		const { result } = renderHook(() =>
			useSSE("/api/stream/metrics", { onMessage: () => undefined }),
		);
		const source = firstSource();

		act(() => source.fail());

		await waitFor(() => expect(source.closed).toBe(true));
		expect(unauthorized).toHaveBeenCalledTimes(1);
		expect(result.current.status).toBe("closed");
		expect(fetchMock).toHaveBeenCalledWith("/api/session", expect.anything());
	});

	it("reconnects after a fatal non-401 error and catches up on open", async () => {
		vi.useFakeTimers();
		vi.stubGlobal("EventSource", FakeEventSource);
		const fetchMock = vi.fn().mockResolvedValue(
			new Response(JSON.stringify({ deviceName: "phone", deviceId: 1 }), {
				status: 200,
				headers: { "Content-Type": "application/json" },
			}),
		);
		vi.stubGlobal("fetch", fetchMock);
		const onReconnect = vi.fn();

		const { result } = renderHook(() =>
			useSSE("/api/stream/metrics", {
				onMessage: () => undefined,
				onReconnect,
			}),
		);
		const first = firstSource();
		act(() => first.open());

		act(() => first.fail());

		// Проверка сессии и планирование повтора асинхронны: прокручиваем
		// микрозадачи и таймеры, пока не появится новый источник.
		await act(async () => {
			for (
				let step = 0;
				step < 20 && FakeEventSource.instances.length < 2;
				step += 1
			) {
				await Promise.resolve();
				vi.advanceTimersByTime(3_000);
			}
		});
		expect(first.closed).toBe(true);
		expect(result.current.status).toBe("connecting");
		expect(fetchMock).toHaveBeenCalledWith("/api/session", expect.anything());
		expect(FakeEventSource.instances).toHaveLength(2);

		const second = FakeEventSource.instances[1];
		act(() => second?.open());
		expect(result.current.status).toBe("open");
		expect(onReconnect).toHaveBeenCalledTimes(1);
	});

	it("catches up when the browser reconnects after a transient error", () => {
		vi.stubGlobal("EventSource", FakeEventSource);
		const onReconnect = vi.fn();

		renderHook(() =>
			useSSE("/api/stream/metrics", {
				onMessage: () => undefined,
				onReconnect,
			}),
		);
		const source = firstSource();
		act(() => source.open());
		expect(onReconnect).not.toHaveBeenCalled();

		act(() => {
			source.readyState = FakeEventSource.CONNECTING;
			source.onerror?.(new Event("error"));
		});
		act(() => source.open());

		expect(onReconnect).toHaveBeenCalledTimes(1);
	});

	it("closes the source and clears the hidden timer on unmount", () => {
		vi.useFakeTimers();
		vi.stubGlobal("EventSource", FakeEventSource);

		const { unmount } = renderHook(() =>
			useSSE("/api/stream/metrics", {
				onMessage: () => undefined,
				hiddenDebounceMs: 5_000,
			}),
		);
		const first = firstSource();

		act(() => setHidden(true));
		expect(vi.getTimerCount()).toBe(1);

		unmount();
		expect(first.closed).toBe(true);
		expect(vi.getTimerCount()).toBe(0);

		vi.advanceTimersByTime(10_000);
		expect(FakeEventSource.instances).toHaveLength(1);
	});
});
