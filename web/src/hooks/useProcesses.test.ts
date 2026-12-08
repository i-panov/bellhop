import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { invalidateSession } from "../api/session";
import type { ProcessEntry, ProcessList } from "../api/types";
import { jsonResponse, requestUrl, stubFetch } from "../test/apiHarness";
import { useProcesses } from "./useProcesses";

const entry: ProcessEntry = {
	pid: 2,
	name: "bellhop",
	cmdline: ".cache/smoke/bellhop serve",
	cpu: 12.5,
	rss: 20 * 1024 ** 2,
	state: "S",
	startTicks: 1,
	killable: false,
	self: false,
};

const list: ProcessList = {
	generatedAt: "2026-12-01T18:39:44+03:00",
	topCPU: [entry],
	topRAM: [entry],
};

function processesFetch(
	handler: (url: string) => Response | Promise<Response>,
) {
	return stubFetch((url) => {
		if (url === "/api/processes") {
			return handler(url);
		}
		return jsonResponse({ code: "not_found", message: "not found" }, 404);
	});
}

beforeEach(() => {
	invalidateSession();
});

afterEach(() => {
	invalidateSession();
});

describe("useProcesses", () => {
	it("не ходит в сеть на монтировании и отдаёт пустое начальное состояние", () => {
		const fetchMock = processesFetch(() => jsonResponse(list));

		const { result } = renderHook(() => useProcesses());

		expect(result.current.list).toBeNull();
		expect(result.current.busy).toBe(false);
		expect(result.current.error).toBeNull();
		expect(fetchMock).not.toHaveBeenCalled();
	});

	it("загружает список по refresh", async () => {
		processesFetch(() => jsonResponse(list));
		const { result } = renderHook(() => useProcesses());

		act(() => result.current.refresh());

		await waitFor(() => expect(result.current.list).toEqual(list));
		expect(result.current.busy).toBe(false);
		expect(result.current.error).toBeNull();
	});

	it("нормализует кривой ответ вместо падения разметки", async () => {
		processesFetch(() => jsonResponse({ generatedAt: 123, topCPU: null }));
		const { result } = renderHook(() => useProcesses());

		act(() => result.current.refresh());

		await waitFor(() => expect(result.current.list).not.toBeNull());
		expect(result.current.list).toEqual({
			generatedAt: "",
			topCPU: [],
			topRAM: [],
		});
		expect(result.current.error).toBeNull();
	});

	it("блокирует параллельные запросы через busyRef", async () => {
		let release: (response: Response) => void = () => {};
		const pending = new Promise<Response>((resolve) => {
			release = resolve;
		});
		let calls = 0;
		const fetchMock = processesFetch(() => {
			calls += 1;
			return calls === 1 ? pending : jsonResponse(list);
		});
		const { result } = renderHook(() => useProcesses());

		act(() => result.current.refresh());
		expect(result.current.busy).toBe(true);

		act(() => result.current.refresh());
		expect(calls).toBe(1);

		act(() => release(jsonResponse(list)));

		await waitFor(() => expect(result.current.list).toEqual(list));
		expect(result.current.busy).toBe(false);
		expect(
			fetchMock.mock.calls.filter(
				([input]) => requestUrl(input) === "/api/processes",
			),
		).toHaveLength(1);
	});

	it("переводит proc_unavailable в состояние ошибки с retry", async () => {
		let attempts = 0;
		processesFetch(() => {
			attempts += 1;
			return attempts === 1
				? jsonResponse(
						{ code: "proc_unavailable", message: "process list unavailable" },
						503,
					)
				: jsonResponse(list);
		});
		const { result } = renderHook(() => useProcesses());

		act(() => result.current.refresh());

		await waitFor(() =>
			expect(result.current.error).toEqual({ kind: "unavailable" }),
		);
		expect(result.current.list).toBeNull();
		expect(result.current.busy).toBe(false);

		act(() => result.current.refresh());

		await waitFor(() => expect(result.current.list).toEqual(list));
		expect(result.current.error).toBeNull();
	});

	it("показывает человекочитаемую ошибку при обрыве сети", async () => {
		processesFetch(() => Promise.reject(new TypeError("network down")));
		const { result } = renderHook(() => useProcesses());

		act(() => result.current.refresh());

		await waitFor(() =>
			expect(result.current.error).toEqual({
				kind: "message",
				message: "Не удалось выполнить запрос",
			}),
		);
		expect(result.current.list).toBeNull();
		expect(result.current.busy).toBe(false);
	});
});
