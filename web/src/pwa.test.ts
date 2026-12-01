import { act, render, screen } from "@testing-library/react";
import { createElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { UpdateBanner } from "./components/UpdateBanner";
import { registerServiceWorker } from "./pwa";

type Listener = () => void;

type FakeWorker = {
	state: ServiceWorkerState;
	postMessage: ReturnType<typeof vi.fn>;
	addEventListener: (type: string, listener: Listener) => void;
	emit: (type: string) => void;
};

type FakeRegistration = {
	installing: FakeWorker;
	waiting: FakeWorker;
	addEventListener: (type: string, listener: Listener) => void;
	emit: (type: string) => void;
};

function createWorker(): FakeWorker {
	const listeners = new Map<string, Listener[]>();
	return {
		state: "installing",
		postMessage: vi.fn(),
		addEventListener: (type, listener) => {
			listeners.set(type, [...(listeners.get(type) ?? []), listener]);
		},
		emit: (type) => {
			for (const listener of listeners.get(type) ?? []) {
				listener();
			}
		},
	};
}

function createRegistration(worker: FakeWorker): FakeRegistration {
	const listeners = new Map<string, Listener[]>();
	return {
		installing: worker,
		waiting: worker,
		addEventListener: (type, listener) => {
			listeners.set(type, [...(listeners.get(type) ?? []), listener]);
		},
		emit: (type) => {
			for (const listener of listeners.get(type) ?? []) {
				listener();
			}
		},
	};
}

function mockServiceWorker(container: {
	register: ReturnType<typeof vi.fn>;
	controller?: ServiceWorker | null;
}) {
	const serviceWorker = {
		register: container.register,
		controller: container.controller ?? null,
		addEventListener: vi.fn(),
	};
	Object.defineProperty(navigator, "serviceWorker", {
		value: serviceWorker,
		configurable: true,
	});
	return serviceWorker;
}

function emitUpdate(registration: FakeRegistration, worker: FakeWorker): void {
	act(() => {
		registration.emit("updatefound");
		worker.state = "installed";
		worker.emit("statechange");
	});
}

describe("service worker registration", () => {
	afterEach(() => {
		vi.unstubAllEnvs();
		vi.restoreAllMocks();
		Reflect.deleteProperty(navigator, "serviceWorker");
	});

	it("does not register in development", async () => {
		vi.stubEnv("PROD", false);
		const register = vi.fn();
		mockServiceWorker({ register });

		await expect(registerServiceWorker()).resolves.toBeNull();

		expect(register).not.toHaveBeenCalled();
	});

	it("registers /sw.js with the root scope in production", async () => {
		vi.stubEnv("PROD", true);
		const register = vi
			.fn()
			.mockResolvedValue(createRegistration(createWorker()));
		mockServiceWorker({ register });

		await registerServiceWorker();

		expect(register).toHaveBeenCalledTimes(1);
		expect(register).toHaveBeenCalledWith("/sw.js", { scope: "/" });
	});

	it("prompts on an update and posts SKIP_WAITING when confirmed", async () => {
		vi.stubEnv("PROD", true);
		const worker = createWorker();
		const registration = createRegistration(worker);
		mockServiceWorker({
			register: vi.fn().mockResolvedValue(registration),
			controller: {} as ServiceWorker,
		});

		await registerServiceWorker();
		render(createElement(UpdateBanner));
		expect(
			screen.queryByRole("button", { name: "Обновить" }),
		).not.toBeInTheDocument();

		emitUpdate(registration, worker);

		expect(screen.getByRole("status")).toHaveTextContent("Доступно обновление");
		act(() => {
			screen.getByRole("button", { name: "Обновить" }).click();
		});

		expect(worker.postMessage).toHaveBeenCalledWith({
			type: "SKIP_WAITING",
		});
	});

	it("does not prompt on the first install without a controller", async () => {
		vi.stubEnv("PROD", true);
		const worker = createWorker();
		const registration = createRegistration(worker);
		mockServiceWorker({
			register: vi.fn().mockResolvedValue(registration),
			controller: null,
		});

		await registerServiceWorker();
		render(createElement(UpdateBanner));
		emitUpdate(registration, worker);

		expect(screen.queryByRole("status")).not.toBeInTheDocument();
		expect(worker.postMessage).not.toHaveBeenCalled();
	});
});
