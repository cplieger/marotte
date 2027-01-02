import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

vi.mock("../toast.js", () =>
  import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock()),
);

vi.mock("../api-client.js", () => ({
  API_TIMEOUT_MS: 30_000,
  withTimeout: (signal: AbortSignal | undefined) => signal ?? new AbortController().signal,
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  // Inert: present only so real-ESM linking succeeds. Kept in every sibling factory, since a
  // missing name is a link-time `SyntaxError` for the whole file once the graph reaches it.
  apiGetTyped: vi.fn(),
  apiGetOrError: vi.fn(),
}));

vi.mock("../push-util.js", () => ({
  urlBase64ToUint8Array: (s: string) => new Uint8Array(s.length),
}));

import { unsubscribePush, registerPush } from "./notify.js";
import { apiGetOrError, apiPost } from "../api-client.js";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import { getActionLog as recentLog } from "@cplieger/reactive/actions";
import * as toast from "../toast.js";

const mockFetch = vi.fn();

beforeEach(() => {
  resetActionFramework();
  vi.stubGlobal("fetch", mockFetch);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("unsubscribePush", () => {
  it("has correct action name", () => {
    expect(unsubscribePush.name).toBe("notify.unsubscribe_push");
  });

  it("POSTs to /api/push/unsubscribe", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    await unsubscribePush.dispatch({ endpoint: "https://push.example.com/sub1" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/push/unsubscribe`);
    expect(opts.method).toBe("POST");
    expect(JSON.parse(opts.body as string)).toEqual({ endpoint: "https://push.example.com/sub1" });
  });

  it("suppresses error toast on failure", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "gone" }), { status: 410 }));
    await unsubscribePush.dispatch({ endpoint: "x" });
    expect(toast.error).not.toHaveBeenCalled();
  });
});

describe("registerPush", () => {
  it("has correct action name", () => {
    expect(registerPush.name).toBe("notify.register_push");
  });

  it("throws when serviceWorker not supported", async () => {
    // Production asks `"serviceWorker" in navigator`, and the property is an accessor on
    // Navigator.prototype, so only removing it there (restored in finally) makes it absent.
    const proto = Object.getPrototypeOf(navigator) as object;
    const orig = Object.getOwnPropertyDescriptor(proto, "serviceWorker");
    Reflect.deleteProperty(proto, "serviceWorker");
    try {
      const result = await registerPush.dispatch(undefined);
      expect(result).toBeNull();
      const log = recentLog();
      expect(log[0]?.status).toBe("error");
      expect(log[0]?.error?.code).toBe("unsupported");
    } finally {
      if (orig) {
        Object.defineProperty(proto, "serviceWorker", orig);
      }
    }
  });

  it("fails when VAPID key fetch returns null", async () => {
    const mockReg = { pushManager: { subscribe: vi.fn() } };
    Object.defineProperty(navigator, "serviceWorker", {
      value: { register: () => Promise.resolve(mockReg) },
      configurable: true,
    });
    vi.mocked(apiGetOrError).mockResolvedValue({
      ok: false,
      status: 0,
      data: null,
      error: "",
      code: "network",
    });

    const result = await registerPush.dispatch(undefined);
    expect(result).toBeNull();
    const log = recentLog();
    expect(log[0]?.status).toBe("error");
    expect(log[0]?.error?.code).toBe("network");
  });

  it("names the server's reason when it holds no VAPID key", async () => {
    const mockReg = { pushManager: { subscribe: vi.fn() } };
    Object.defineProperty(navigator, "serviceWorker", {
      value: { register: () => Promise.resolve(mockReg), ready: Promise.resolve(mockReg) },
      configurable: true,
    });
    const reason =
      "notifications are off, because their key or the devices could not be read; the server log says why";
    vi.mocked(apiGetOrError).mockResolvedValue({
      ok: false,
      status: 503,
      data: null,
      error: reason,
    });

    const result = await registerPush.dispatch(undefined);
    expect(result).toBeNull();
    expect(recentLog()[0]?.error?.message).toBe(reason);
    expect(mockReg.pushManager.subscribe).not.toHaveBeenCalled();
  });

  it("unsubscribes by the endpoint it posted when cancelled after the post", async () => {
    const endpoint = "https://push.example.com/sub1";
    const sub = { endpoint, toJSON: () => ({ endpoint }), unsubscribe: vi.fn(async () => true) };
    const reg = { pushManager: { subscribe: vi.fn(async () => sub) } };
    Object.defineProperty(navigator, "serviceWorker", {
      value: { register: async () => reg, ready: Promise.resolve(reg) },
      configurable: true,
    });
    vi.mocked(apiGetOrError).mockResolvedValue({
      ok: true,
      status: 200,
      data: { publicKey: "key" },
      error: "",
    });
    let answerPost = (_v: unknown): void => undefined;
    vi.mocked(apiPost).mockImplementation(async (path: string) =>
      path === "/api/push/subscribe"
        ? new Promise((resolve) => {
            answerPost = resolve;
          })
        : {},
    );

    const done = registerPush.dispatch(undefined);
    await vi.waitFor(() => {
      expect(apiPost).toHaveBeenCalledWith("/api/push/subscribe", { endpoint }, expect.anything());
    });
    registerPush.cancel();
    answerPost({});
    await done;
    expect(apiPost).toHaveBeenCalledWith("/api/push/unsubscribe", { endpoint });
    expect(sub.unsubscribe).toHaveBeenCalledOnce();
  });

  it("rolls back toggle on failure", async () => {
    const toggle = document.createElement("input");
    toggle.type = "checkbox";
    toggle.id = "notify-toggle";
    toggle.checked = true;
    document.body.appendChild(toggle);

    // The rollback dispatches a custom event; wire the UI's listener to test the public contract.
    const onFailed = (): void => {
      toggle.checked = false;
    };
    document.addEventListener("notify:registration-failed", onFailed);

    Object.defineProperty(navigator, "serviceWorker", {
      value: undefined,
      configurable: true,
    });

    try {
      await registerPush.dispatch(undefined);
      expect(toggle.checked).toBe(false);
    } finally {
      document.removeEventListener("notify:registration-failed", onFailed);
      document.body.removeChild(toggle);
    }
  });
});
