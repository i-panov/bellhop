import { api } from "./client";
import type { Session } from "./types";

const sessionTtlMs = 8_000;

type CachedSession = { value: Session; at: number };

let cache: CachedSession | undefined;
let inFlight: Promise<Session> | undefined;
let generation = 0;

// getSession кеширует сессию на короткий TTL и склеивает одновременные
// запросы, чтобы переходы по вкладкам не дёргали /api/session каждый раз.
export function getSession(): Promise<Session> {
	if (cache !== undefined && Date.now() - cache.at < sessionTtlMs) {
		return Promise.resolve(cache.value);
	}
	if (inFlight !== undefined) {
		return inFlight;
	}

	const requestGeneration = generation;
	const flight = api
		.get<Session>("/api/session")
		.then((session) => {
			if (requestGeneration === generation) {
				cache = { value: session, at: Date.now() };
			}
			return session;
		})
		.finally(() => {
			if (inFlight === flight) {
				inFlight = undefined;
			}
		});

	inFlight = flight;
	return flight;
}

export function invalidateSession(): void {
	generation += 1;
	cache = undefined;
	inFlight = undefined;
}
