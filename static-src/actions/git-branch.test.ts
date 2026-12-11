import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

vi.mock("../toast.js", () =>
  import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock()),
);

// The TOTAL store mock; only `get` is overridden. It carries a real `activeSession` signal, so an
// effect in this graph does not die at import.
vi.mock("../store.js", async () => ({
  ...(await import("../__test-helpers__/store-mock.js")).storeMock,
  get: () => ({ id: "c1", model: "m1" }),
}));

vi.mock("../api-client.js", () => ({
  apiGetOrError: vi.fn(),
  API_TIMEOUT_MS: 30_000,
  withTimeout: (signal: AbortSignal | undefined) => signal ?? new AbortController().signal,

  apiGet: vi.fn(),
  apiPost: vi.fn(),
  // Inert: present only so real-ESM linking succeeds.
  apiGetTyped: vi.fn(),
}));
import { headerValue, resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import * as toast from "../toast.js";
import { IN_DOUBT } from "../__test-helpers__/in-doubt.js";
import { checkoutBranch, createBranch } from "./git-branch.js";

const mockFetch = vi.fn();

beforeEach(() => {
  vi.useFakeTimers();
  resetActionFramework();
  mockFetch.mockReset();
  vi.stubGlobal("fetch", mockFetch);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("checkoutBranch", () => {
  it("dispatches successfully (UI is caller's responsibility)", async () => {
    mockFetch.mockResolvedValue(new Response("{}", { status: 200 }));
    await checkoutBranch.dispatch({ repo: "", branch: "feature" });
    expect(mockFetch).toHaveBeenCalled();
    const call = mockFetch.mock.calls[0]!;
    const url = call[0] as string;
    expect(url).toContain("/api/git/checkout");
  });

  it("returns null on HTTP error", async () => {
    mockFetch.mockRejectedValue(new TypeError("Failed to fetch"));
    const p = checkoutBranch.dispatch({ repo: "", branch: "feature" });
    await vi.advanceTimersByTimeAsync(300); // first retry
    await vi.advanceTimersByTimeAsync(600); // second retry
    const result = await p;
    expect(result).toBeNull();
  });

  it("handles empty 200 body gracefully", async () => {
    mockFetch.mockResolvedValue(new Response("", { status: 200 }));
    const result = await createBranch.dispatch({ repo: "", branch: "dev" });
    expect(result).toBeUndefined();
  });
});

const OK = (): Response => new Response(JSON.stringify({ output: "" }), { status: 200 });

function keysSent(): (string | undefined)[] {
  return mockFetch.mock.calls.map(([, init]) =>
    headerValue(init as RequestInit, "Idempotency-Key"),
  );
}

describe("a branch move lost to the network", () => {
  it("replays a checkout under its key", async () => {
    mockFetch.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValueOnce(OK());
    const handle = checkoutBranch.dispatch({ repo: "", branch: "feature" });
    await vi.advanceTimersByTimeAsync(300);
    expect((await handle.outcome).status).toBe("success");
    const keys = keysSent();
    expect(keys).toHaveLength(2);
    expect(keys[0]).toBeDefined();
    expect(keys[1]).toBe(keys[0]);
  });

  it("sends a create once and offers Retry under the same key", async () => {
    mockFetch.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValueOnce(OK());
    expect((await createBranch.dispatch({ repo: "", branch: "topic" }).outcome).status).toBe(
      "error",
    );
    expect(mockFetch).toHaveBeenCalledTimes(1);
    const [message, retry] = vi.mocked(toast.error).mock.calls[0]!;
    expect(message).toBe(`Could not create "topic": ${IN_DOUBT}`);
    (retry as { onClick: () => void }).onClick();
    await vi.advanceTimersByTimeAsync(0);
    const keys = keysSent();
    expect(keys).toHaveLength(2);
    expect(keys[1]).toBe(keys[0]);
  });
});

describe("a branch move git refused", () => {
  it("keeps git's words beside the in-doubt ones", async () => {
    mockFetch.mockResolvedValueOnce(
      new Response(JSON.stringify({ error: "fatal: a branch named 'topic' already exists" }), {
        status: 200,
      }),
    );
    expect((await createBranch.dispatch({ repo: "", branch: "topic" }).outcome).status).toBe(
      "error",
    );
    expect(vi.mocked(toast.error).mock.calls[0]?.[0]).toBe(
      `Could not create "topic": fatal: a branch named 'topic' already exists: it may have gone through, so check before you try again`,
    );
  });
});
