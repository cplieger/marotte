// Retry classification of the forge actions:
// - signOut: keyed, replayed under its key after a send that may have run (a second sign-out is harmless)
// - startDeviceFlow: retryable, no auto-retry, no toast
// - cloneRepo: NOT retryable (a partial destination makes a retry report "already exists")
// - connectPAT: keyed and sensitive, never resent automatically; the next press of the same fields resends it
//   under its key
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

vi.mock("../toast.js", () =>
  import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock()),
);

import * as toast from "../toast.js";
const IDEMPOTENCY_HEADER = "idempotency-key";
import { resetActionFramework, headerValue } from "./__test-helpers__/action-test-setup.js";
import { RETRY_STANDARD } from "./index.js";
import { signOut, startDeviceFlow, cloneRepo, connectPAT } from "./forge.js";

const GITHUB_START = { kind: "github", host: "github.com", clientId: "", options: {} } as const;

beforeEach(() => {
  resetActionFramework();
  vi.clearAllMocks();
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function networkError(): never {
  throw new TypeError("Failed to fetch");
}

describe("forge.signOut retry", () => {
  it("replays under its key after a network error", async () => {
    const fetchSpy = vi
      .fn<typeof fetch>()
      .mockImplementationOnce(networkError)
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ token_ended: true, token_page: "" }), { status: 200 }),
      );
    vi.stubGlobal("fetch", fetchSpy);

    const h = signOut.dispatch({ forgeId: "gh:user", account: "sign-in-1" });
    await vi.advanceTimersByTimeAsync(1000);
    const o = await h.outcome;

    expect(o.status).toBe("success");
    const keys = fetchSpy.mock.calls.map((c) => headerValue(c[1], IDEMPOTENCY_HEADER));
    expect(keys).toHaveLength(2);
    expect(keys[0]).toEqual(expect.any(String));
    expect(keys[1]).toBe(keys[0]);
  });

  it("gives the row the error, with no toast, once its replays end", async () => {
    const fetchSpy = vi.fn<typeof fetch>(networkError);
    vi.stubGlobal("fetch", fetchSpy);

    const h = signOut.dispatch({ forgeId: "gh:user", account: "sign-in-1" });
    await vi.advanceTimersByTimeAsync(5000);
    const o = await h.outcome;

    expect(o).toMatchObject({ status: "error", error: { mayHaveRun: true } });
    expect(toast.error).not.toHaveBeenCalled();
    const keys = fetchSpy.mock.calls.map((c) => headerValue(c[1], IDEMPOTENCY_HEADER));
    expect(keys).toHaveLength(RETRY_STANDARD.count + 1);
    expect(new Set(keys)).toEqual(new Set([expect.any(String)]));
  });

  it("does NOT auto-retry or toast on HTTP 403", async () => {
    const fetchSpy = vi.fn<typeof fetch>(() =>
      Promise.resolve(new Response('{"error":"forbidden"}', { status: 403 })),
    );
    vi.stubGlobal("fetch", fetchSpy);

    await signOut.dispatch({ forgeId: "gh:user", account: "sign-in-1" });

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(toast.error).not.toHaveBeenCalled();
  });
});

describe("forge.cloneRepo retry", () => {
  it("does NOT auto-retry on network error", async () => {
    const fetchSpy = vi.fn<typeof fetch>(networkError);
    vi.stubGlobal("fetch", fetchSpy);

    const p = cloneRepo.dispatch({ url: "https://github.com/org/repo" });
    // Give any (wrong) retry schedule room to fire.
    await vi.advanceTimersByTimeAsync(1000);
    const result = await p;

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(result).toBeNull();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("gives up only on a STALLED stream, never on elapsed time", async () => {
    // One chunk, then silence: the stall detector must abort. Liveness is measured from chunks (the
    // slow-but-streaming inverse is in forge-actions.test.ts).
    let controller!: ReadableStreamDefaultController<Uint8Array>;
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        controller = c;
      },
    });
    const fetchSpy = vi.fn<typeof fetch>(() => Promise.resolve(new Response(body)));
    vi.stubGlobal("fetch", fetchSpy);

    const p = cloneRepo.dispatch({ url: "https://github.com/org/repo" });
    // Let the fetch resolve and the reader attach before feeding a chunk.
    await vi.advanceTimersByTimeAsync(0);
    controller.enqueue(new TextEncoder().encode('{"progress":"Receiving objects: 1%"}\n'));
    // Past the 3-minute stall window with nothing arriving: abort.
    await vi.advanceTimersByTimeAsync(4 * 60_000);
    const result = await p;
    expect(result).toBeNull();
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(toast.error).not.toHaveBeenCalled();
  });
});

describe("forge.connectPAT retry", () => {
  it("sends once, keyed, on a network error, and fails as a connect that may have run", async () => {
    const fetchSpy = vi.fn<typeof fetch>(networkError);
    vi.stubGlobal("fetch", fetchSpy);

    const h = connectPAT.dispatch({
      kind: "github",
      host: "github.com",
      token: "ghp_xxx",
      options: {},
    });
    await vi.advanceTimersByTimeAsync(1000);
    const o = await h.outcome;

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(headerValue(fetchSpy.mock.calls[0]![1], IDEMPOTENCY_HEADER)).toBeDefined();
    expect(o).toMatchObject({ status: "error", error: { mayHaveRun: true } });
  });

  it("resends under its key on the next press of the same fields, and under a new one once they change", async () => {
    const fetchSpy = vi.fn<typeof fetch>(networkError);
    vi.stubGlobal("fetch", fetchSpy);
    const args = { kind: "github", host: "github.com", token: "ghp_xxx", options: {} } as const;

    await connectPAT.dispatch(args);
    await connectPAT.dispatch(args);
    await connectPAT.dispatch({ ...args, token: "ghp_yyy" });

    const keys = fetchSpy.mock.calls.map((c) => headerValue(c[1], IDEMPOTENCY_HEADER));
    expect(keys).toHaveLength(3);
    expect(keys[1]).toBe(keys[0]);
    expect(keys[2]).not.toBe(keys[0]);
  });

  // Its meaning is that the same 25-second wait already ran out once.
  it("does not retry a sign-in that ran out of time", async () => {
    const fetchSpy = vi.fn<typeof fetch>(() =>
      Promise.resolve(
        new Response('{"error":"ran out of time","code":"sign_in_timed_out"}', { status: 504 }),
      ),
    );
    vi.stubGlobal("fetch", fetchSpy);

    const p = connectPAT.dispatch({ kind: "github", host: "github.com", token: "t", options: {} });
    await vi.advanceTimersByTimeAsync(5000);
    await p;

    expect(fetchSpy).toHaveBeenCalledTimes(1);
  });

  it("no toast emitted (error: false)", async () => {
    const fetchSpy = vi.fn<typeof fetch>(networkError);
    vi.stubGlobal("fetch", fetchSpy);

    const p = connectPAT.dispatch({
      kind: "github",
      host: "github.com",
      token: "ghp_xxx",
      options: {},
    });
    await vi.advanceTimersByTimeAsync(300);
    await vi.advanceTimersByTimeAsync(600);
    await p;

    expect(toast.error).not.toHaveBeenCalled();
  });
});

describe("forge.startDeviceFlow retry", () => {
  it("no auto-retry (no retry config), returns null on network error", async () => {
    const fetchSpy = vi.fn<typeof fetch>(networkError);
    vi.stubGlobal("fetch", fetchSpy);

    const result = await startDeviceFlow.dispatch(GITHUB_START);

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(result).toBeNull();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("retryable flag enables manual retry via onError callback", async () => {
    // `error: false` drops the toast's Retry, but the retryable classification still reaches onError.
    let attempt = 0;
    const fetchSpy = vi.fn<typeof fetch>(() => {
      attempt++;
      if (attempt === 1) {
        return Promise.reject(new TypeError("Failed to fetch"));
      }
      return Promise.resolve(new Response('{"grant_id":"abc"}', { status: 200 }));
    });
    vi.stubGlobal("fetch", fetchSpy);

    const onError = vi.fn();
    await startDeviceFlow.dispatch(GITHUB_START, { onError });

    expect(onError).toHaveBeenCalledTimes(1);
    expect(onError.mock.calls[0]![0]).toMatchObject({ code: "network" });
  });
});
