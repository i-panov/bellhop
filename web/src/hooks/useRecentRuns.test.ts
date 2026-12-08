import { renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { invalidateSession } from "../api/session";
import type { Run, Script } from "../api/types";
import { jsonResponse, stubFetch } from "../test/apiHarness";
import { useRecentRuns } from "./useRecentRuns";

const runs: Run[] = [
	{
		id: 7,
		scriptId: 1,
		status: "success",
		exitCode: 0,
		startedAt: "2026-12-01T10:00:00Z",
		finishedAt: "2026-12-01T10:00:03Z",
		device: "Pixel",
	},
];

const scripts: Script[] = [
	{
		id: 1,
		name: "Бэкап",
		description: "",
		kind: "path",
		path: "/srv/backup.sh",
		args: [],
		timeoutSec: 60,
		requireConfirm: false,
		dangerous: false,
		notify: false,
		group: "",
		enabled: true,
	},
];

function recentFetch(
	options: {
		runs?: () => Response | Promise<Response>;
		scripts?: () => Response | Promise<Response>;
	} = {},
) {
	return stubFetch((url) => {
		if (url === "/api/runs?limit=5") {
			return options.runs?.() ?? jsonResponse(runs);
		}
		if (url === "/api/scripts") {
			return options.scripts?.() ?? jsonResponse(scripts);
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

describe("useRecentRuns", () => {
	it("загружает запуски и подставляет имена скриптов", async () => {
		recentFetch();
		const { result } = renderHook(() => useRecentRuns(0));

		await waitFor(() => expect(result.current.kind).toBe("ready"));
		expect(result.current).toEqual({
			kind: "ready",
			runs,
			names: new Map([[1, "Бэкап"]]),
		});
	});

	it("отдаёт пустой список без ошибки", async () => {
		recentFetch({ runs: () => jsonResponse([]) });
		const { result } = renderHook(() => useRecentRuns(0));

		await waitFor(() => expect(result.current.kind).toBe("ready"));
		expect(result.current).toEqual({
			kind: "ready",
			runs: [],
			names: new Map([[1, "Бэкап"]]),
		});
	});

	it("терпит падение списка скриптов: запуски видны без имён", async () => {
		recentFetch({
			scripts: () => jsonResponse({ code: "internal", message: "boom" }, 500),
		});
		const { result } = renderHook(() => useRecentRuns(0));

		await waitFor(() => expect(result.current.kind).toBe("ready"));
		expect(result.current).toEqual({ kind: "ready", runs, names: new Map() });
	});

	it("нормализует не-массив вместо падения разметки", async () => {
		recentFetch({ runs: () => jsonResponse({ runs: [] }) });
		const { result } = renderHook(() => useRecentRuns(0));

		await waitFor(() => expect(result.current.kind).toBe("ready"));
		expect(result.current).toEqual({
			kind: "ready",
			runs: [],
			names: new Map([[1, "Бэкап"]]),
		});
	});

	it("показывает ошибку, когда не загрузились запуски", async () => {
		recentFetch({
			runs: () => jsonResponse({ code: "internal", message: "boom" }, 500),
		});
		const { result } = renderHook(() => useRecentRuns(0));

		await waitFor(() => expect(result.current.kind).toBe("error"));
		expect(result.current).toEqual({
			kind: "error",
			message: "Что-то пошло не так, попробуйте позже",
		});
	});

	it("перечитывает список, когда меняется refetchKey", async () => {
		let calls = 0;
		recentFetch({
			runs: () => {
				calls += 1;
				return jsonResponse(calls === 1 ? [] : runs);
			},
		});
		const { result, rerender } = renderHook(
			({ key }: { key: number }) => useRecentRuns(key),
			{ initialProps: { key: 0 } },
		);

		await waitFor(() => expect(result.current.kind).toBe("ready"));
		expect(result.current).toEqual({
			kind: "ready",
			runs: [],
			names: new Map([[1, "Бэкап"]]),
		});

		rerender({ key: 1 });

		await waitFor(() =>
			expect(result.current).toEqual({
				kind: "ready",
				runs,
				names: new Map([[1, "Бэкап"]]),
			}),
		);
		expect(calls).toBe(2);
	});
});
