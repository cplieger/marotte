import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { IN_DOUBT } from "../__test-helpers__/in-doubt.js";

vi.mock("../toast.js", () =>
  import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock()),
);

import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import {
  clearClientSecret,
  reconnectServer,
  relayOAuthCallback,
  setClientSecret,
  signInOrganization,
  signInServer,
  signOutOrganization,
} from "./mcp.js";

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

function lastCall(): { url: string; init: RequestInit } {
  const call = mockFetch.mock.calls[0] as [string, RequestInit];
  return { url: call[0], init: call[1] };
}

describe("reconnectServer", () => {
  it("POSTs the server name to /api/mcp/reconnect and takes a 204 as done", async () => {
    const toast = await import("../toast.js");
    mockFetch.mockResolvedValue(new Response(null, { status: 204 }));
    const done = vi.fn();
    await reconnectServer.dispatch({ server: "everything" }, { onSuccess: done });
    const { url, init } = lastCall();
    expect(new URL(url, location.href).pathname).toBe("/api/mcp/reconnect");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body as string)).toEqual({ server: "everything" });
    expect(done).toHaveBeenCalledTimes(1);
    expect(toast.error).not.toHaveBeenCalled();
  });

  // internal/httpreply EngineDown: nothing reached kiro-cli, so the reset is resent and then worded as refused.
  it("a 503 engine_down is resent, then shows the server's sentence", async () => {
    const toast = await import("../toast.js");
    vi.mocked(toast.error).mockClear();
    const sentence = "The agent engine is not running. Try again once it is back.";
    mockFetch.mockImplementation(() =>
      Promise.resolve(
        new Response(JSON.stringify({ error: sentence, code: "engine_down" }), { status: 503 }),
      ),
    );
    vi.useRealTimers();
    const done = vi.fn();
    await reconnectServer.dispatch({ server: "everything" }, { onSuccess: done }).outcome;
    expect(mockFetch.mock.calls.length).toBeGreaterThan(1);
    expect(done).not.toHaveBeenCalled();
    expect(vi.mocked(toast.error).mock.calls.map((c) => c[0])).toEqual([
      `Could not reconnect integration: ${sentence}`,
    ]);
  });

  it.each([
    [503, "Service Unavailable"],
    [502, "kiro-cli did not reset the server."],
  ])(
    "an uncoded %i may have run: worded so, and never reports success",
    async (status, sentence) => {
      const toast = await import("../toast.js");
      vi.mocked(toast.error).mockClear();
      mockFetch.mockImplementation(() =>
        Promise.resolve(new Response(JSON.stringify({ error: sentence }), { status })),
      );
      const done = vi.fn();
      const settled = reconnectServer
        .dispatch({ server: "everything" }, { onSuccess: done })
        .catch(() => undefined);
      await vi.advanceTimersByTimeAsync(5_000);
      await settled;
      // An unkeyed write that may have run is never resent.
      expect(mockFetch).toHaveBeenCalledOnce();
      expect(done).not.toHaveBeenCalled();
      expect(toast.error).toHaveBeenCalledWith(
        `Could not reconnect integration: ${IN_DOUBT}`,
        // Unkeyed, so no Retry.
        undefined,
      );
    },
  );
});

describe("signInServer", () => {
  it("POSTs the server name to /api/mcp/sign-in and takes a 202 as started", async () => {
    mockFetch.mockResolvedValue(new Response(null, { status: 202 }));
    const done = vi.fn();

    await signInServer.dispatch({ server: "linear" }, { onSuccess: done });

    const { url, init } = lastCall();
    expect(new URL(url, location.href).pathname).toBe("/api/mcp/sign-in");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body as string)).toEqual({ server: "linear" });
    expect(done).toHaveBeenCalledTimes(1);
  });

  // A second sign-in discards the credentials the first is creating, so nothing resends it.
  it.each([
    ["a network failure", () => Promise.reject(new TypeError("Failed to fetch"))],
    [
      "an engine that is down",
      () => Promise.resolve(new Response(JSON.stringify({ error: "down" }), { status: 503 })),
    ],
  ])("never retries %s", async (_name, answer) => {
    mockFetch.mockImplementation(answer);

    await signInServer.dispatch({ server: "linear" }).catch(() => undefined);
    await vi.runAllTimersAsync();

    expect(mockFetch).toHaveBeenCalledTimes(1);
  });

  it("shows the server's refusal", async () => {
    const toast = await import("../toast.js");
    vi.mocked(toast.error).mockClear();
    const sentence =
      "another server's sign-in is in progress; finish it or let it time out, then try again";
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: sentence }), { status: 409 }));

    await signInServer.dispatch({ server: "linear" }).catch(() => undefined);
    await vi.runAllTimersAsync();

    expect(vi.mocked(toast.error).mock.calls[0]?.[0]).toBe(
      `Could not start the sign-in: ${sentence}`,
    );
  });
});

describe("relayOAuthCallback", () => {
  it("POSTs the server and the pasted address to /api/mcp/oauth-relay", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ status: 200 }), { status: 200 }));
    const pasted = "http://localhost:41234/oauth/callback?code=abc&state=st";

    await relayOAuthCallback.dispatch({ server: "linear", redirect_url: pasted });

    const { url, init } = lastCall();
    expect(url).toContain("/api/mcp/oauth-relay");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body as string)).toEqual({ server: "linear", redirect_url: pasted });
  });

  // An authorization code is single-use, so a retried relay could spend it twice.
  it("never retries — a replayed callback would spend the code twice", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "the local sign-in listener did not answer" }), {
        status: 502,
      }),
    );

    await relayOAuthCallback
      .dispatch({ server: "linear", redirect_url: "http://localhost:1/x?code=a&state=s" })
      .catch(() => undefined);
    await vi.runAllTimersAsync();

    expect(mockFetch).toHaveBeenCalledTimes(1);
  });

  // The server's reason names the wrong part of the pasted address, shown beside the box.
  it("raises no error toast, so the panel can show the reason inline", async () => {
    const toast = await import("../toast.js");
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "that address belongs to a different sign-in" }), {
        status: 400,
      }),
    );

    await relayOAuthCallback
      .dispatch({ server: "linear", redirect_url: "http://localhost:1/x?code=a&state=s" })
      .catch(() => undefined);
    await vi.runAllTimersAsync();

    expect(toast.error).not.toHaveBeenCalled();
    expect(toast.showToast).not.toHaveBeenCalled();
  });
});

// internal/httpreply EngineDown answers each of these while no engine runs: the request reached nothing.
describe("a request no engine was running to take", () => {
  const secret = { server: "linear", url: "https://mcp.example/mcp", clientId: "c", issuer: "" };
  it.each([
    ["sign-in", () => signInServer.dispatch({ server: "linear" }).outcome],
    ["set client secret", () => setClientSecret.dispatch({ ...secret, secret: "s" }).outcome],
    ["clear client secret", () => clearClientSecret.dispatch(secret).outcome],
    ["organization sign-in", () => signInOrganization.dispatch().outcome],
    ["organization sign-out", () => signOutOrganization.dispatch().outcome],
  ])("%s that answers 503 engine_down ran nothing", async (_name, send) => {
    mockFetch.mockImplementation(() =>
      Promise.resolve(
        new Response(
          JSON.stringify({ error: "The agent engine is not running.", code: "engine_down" }),
          { status: 503 },
        ),
      ),
    );
    vi.useRealTimers();
    const o = await send();
    expect(o.status === "error" ? [o.error.code, o.error.mayHaveRun === true] : o.status).toEqual([
      "engine_down",
      false,
    ]);
  });
});
