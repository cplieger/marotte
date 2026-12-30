import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

vi.mock("../toast.js", () => ({
  info: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
  errorWithAction: vi.fn(),
  showToast: vi.fn(),
}));

vi.mock("../api-client.js", () => ({
  apiGetOrError: vi.fn(),
  API_TIMEOUT_MS: 30_000,
  withTimeout: (signal: AbortSignal | undefined) => signal ?? new AbortController().signal,
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  apiGetTyped: vi.fn().mockResolvedValue(null),
  CancellableSlot: class {
    start() {
      return new AbortController().signal;
    }
    // eslint-disable-next-line @typescript-eslint/no-empty-function
    abort() {}
  },
}));

import {
  loadTools,
  createTool,
  installTool,
  updateTools,
  patchTool,
  deleteTool,
  ensureTool,
  searchTools,
  getToolsJobs,
  cancelToolJob,
  runDiagnostics,
  getToolsStatus,
} from "./tools.js";
import { resetActionFramework, headerValue } from "./__test-helpers__/action-test-setup.js";
import { INVALID_PATH_SEGMENT } from "../path-segment.js";

const mockFetch = vi.fn();

beforeEach(() => {
  resetActionFramework();
  vi.useFakeTimers();
  vi.stubGlobal("fetch", mockFetch);
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const jobBody = JSON.stringify({
  job: { id: "tj-1", kind: "install", state: "queued", created_at: 1_700_000_000 },
});

describe("tools.load", () => {
  it("GETs /api/tools and dedupes", async () => {
    mockFetch.mockImplementation(
      () =>
        new Promise((r) =>
          setTimeout(() => {
            r(new Response(JSON.stringify({ tools: [], system: [] }), { status: 200 }));
          }, 50),
        ),
    );
    const p1 = loadTools.dispatch(undefined);
    const p2 = loadTools.dispatch(undefined);
    await vi.advanceTimersByTimeAsync(50);
    await Promise.all([p1, p2]);
    expect(mockFetch).toHaveBeenCalledTimes(1);
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools`);
    expect(opts.method).toBe("GET");
  });

  it("does not retry an answer from a tools engine that is down", async () => {
    mockFetch.mockImplementation(() =>
      Promise.resolve(
        new Response(
          JSON.stringify({ error: "tools.json is invalid: parse: x", code: "tools_unavailable" }),
          { status: 503, headers: { "Content-Type": "application/json" } },
        ),
      ),
    );
    const onError = vi.fn();
    const p = loadTools.dispatch(undefined, { onError });
    await vi.runAllTimersAsync();
    await p;
    expect(mockFetch).toHaveBeenCalledTimes(1);
    const err = onError.mock.calls[0]?.[0] as { code?: string; message?: string } | undefined;
    expect(err?.code).toBe("tools_unavailable");
    expect(err?.message).toBe("tools.json is invalid: parse: x");
  });

  it("still retries a transient 503", async () => {
    // Real timers: the retry's sleep is armed only after the body read, which a fake clock
    // advanced in one jump runs past.
    vi.useRealTimers();
    mockFetch.mockImplementation(() =>
      Promise.resolve(
        new Response(JSON.stringify({ error: "busy" }), {
          status: 503,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );
    await loadTools.dispatch(undefined, { onError: vi.fn() });
    expect(mockFetch).toHaveBeenCalledTimes(3);
  });
});

describe("tools.create", () => {
  it("POSTs to /api/tools and returns the 202 job envelope", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    expect(createTool.name).toBe("tools.create");
    const d = await createTool.dispatch({ name: "ripgrep" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools`);
    expect(opts.method).toBe("POST");
    expect(JSON.parse(opts.body as string).name).toBe("ripgrep");
    expect(d?.job?.id).toBe("tj-1");
  });

  it("includes Idempotency-Key header", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    await createTool.dispatch({ name: "x" });
    expect(headerValue(mockFetch.mock.calls[0]![1], "idempotency-key")).toEqual(expect.any(String));
  });

  it("hands a rate-limited 503's body to the caller, which words the failure", async () => {
    const body = {
      error: "GitHub API rate limit reached",
      code: "forge_rate_limited",
      rate_limit: { family: "github", authenticated: false, reset_at: 1791192600000 },
    };
    mockFetch.mockResolvedValue(new Response(JSON.stringify(body), { status: 503 }));
    const onError = vi.fn();
    const d = await createTool.dispatch({ name: "ripgrep" }, { onError });
    expect(d).toBeNull();
    expect(onError).toHaveBeenCalledTimes(1);
    const err = onError.mock.calls[0]![0] as { status?: number; code?: string; cause?: unknown };
    expect(err.status).toBe(503);
    expect(err.code).toBe("forge_rate_limited");
    expect(err.cause).toEqual(body);
  });
});

describe("a create whose version lookup failed", () => {
  it.each([
    [
      "tool_upstream_failed",
      "the tool's registry failed or sent an answer marotte could not read. Try again later.",
    ],
    [
      "tool_upstream_refused",
      "the tool's registry refused the request, and trying again will not help. Check the tool's source and version.",
    ],
  ])("words a 502 %s itself and reads it as running nothing", async (code, words) => {
    const answer = () =>
      new Response(JSON.stringify({ error: "latest version lookup: HTTP 501", code }), {
        status: 502,
      });
    mockFetch.mockResolvedValueOnce(answer());
    const onError = vi.fn();
    expect(await createTool.dispatch({ name: "ripgrep" }, { onError })).toBeNull();
    expect(mockFetch).toHaveBeenCalledTimes(1);
    const err = onError.mock.calls[0]![0] as {
      message: string;
      code?: string;
      mayHaveRun?: boolean;
    };
    expect(err).toMatchObject({ message: words, code });
    expect(err.mayHaveRun).not.toBe(true);

    mockFetch.mockResolvedValueOnce(answer());
    const outcome = await ensureTool.dispatch({ name: "ripgrep" }).outcome;
    expect(outcome).toMatchObject({
      status: "error",
      error: { message: words, code, status: 502 },
    });
  });
});

describe("tools.install", () => {
  it("POSTs to the per-tool install path with URL encoding", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    await installTool.dispatch({ name: "c++@2" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools/c%2B%2B%402/install`);
    expect(opts.method).toBe("POST");
  });
});

describe("tools.update", () => {
  it("POSTs to /api/tools/update with empty body by default", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    await updateTools.dispatch(undefined);
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools/update`);
    expect(JSON.parse(opts.body as string)).toEqual({});
  });

  it("passes explicit names through", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    await updateTools.dispatch({ names: ["gh"] });
    expect(JSON.parse(mockFetch.mock.calls[0]![1].body as string).names).toEqual(["gh"]);
  });
});

describe("a job-starting action's 2xx body", () => {
  it.each([
    ["tools.create", () => createTool.dispatch({ name: "gh" }, { onError: () => undefined })],
    ["tools.install", () => installTool.dispatch({ name: "gh" }, { onError: () => undefined })],
    ["tools.update", () => updateTools.dispatch(undefined, { onError: () => undefined })],
  ])("%s fails when the body is not a job response", async (_name, dispatch) => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ job: { id: 7 } }), { status: 202 }));
    expect(await dispatch()).toBeNull();
  });
});

describe("tools.patch", () => {
  it("PATCHes pin without the name in the body", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await patchTool.dispatch({ name: "gh", pin: true });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools/gh`);
    expect(opts.method).toBe("PATCH");
    expect(JSON.parse(opts.body as string)).toEqual({ pin: true });
  });

  it("returns the 409 tool_has_dependents envelope instead of failing", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ code: "tool_has_dependents", dependents: ["jdtls"] }), {
        status: 409,
      }),
    );
    const d = await patchTool.dispatch({ name: "java", disabled: true });
    expect(d).toEqual({ code: "tool_has_dependents", dependents: ["jdtls"] });
  });

  it.each([
    [409, "tool_apt_unavailable"],
    [400, "bad_request"],
    [500, "internal_error"],
  ])("fails on a %i %s", async (status, code) => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "refused", code }), { status }),
    );
    const outcome = await patchTool.dispatch({ name: "gh", disabled: false }).outcome;
    expect(outcome).toMatchObject({ status: "error", error: { code, status } });
  });
});

describe("tools.delete", () => {
  it("DELETEs and returns the body on 200", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    const d = await deleteTool.dispatch({ name: "gh" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools/gh`);
    expect(opts.method).toBe("DELETE");
    expect(d).toEqual(JSON.parse(jobBody));
  });

  it("returns the 409 tool_has_dependents envelope instead of failing", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ code: "tool_has_dependents", dependents: ["jdtls"] }), {
        status: 409,
      }),
    );
    const d = await deleteTool.dispatch({ name: "java" });
    expect(d?.code).toBe("tool_has_dependents");
    expect(d?.dependents).toEqual(["jdtls"]);
  });

  it("returns the 409 tool_essential envelope with the tool and its essential dependent", async () => {
    const refusal = { code: "tool_essential", tool: "node", dependent: "npm" };
    mockFetch.mockResolvedValue(new Response(JSON.stringify(refusal), { status: 409 }));
    expect(await deleteTool.dispatch({ name: "node", force: ["npm"] })).toEqual(refusal);
  });

  it.each([
    [409, "tool_exists"],
    [503, "tool_queue_full"],
    [503, "tool_shutting_down"],
  ])("fails on a %i %s that ran nothing", async (status, code) => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "refused", code }), { status }),
    );
    const outcome = await deleteTool.dispatch({ name: "gh" }).outcome;
    expect(outcome).toMatchObject({ status: "error", error: { code, status } });
    expect(outcome.status === "error" && outcome.error.mayHaveRun).not.toBe(true);
  });

  it("names the tools the reader said yes to when cascading", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    await deleteTool.dispatch({ name: "java", force: ["jdtls", "maven"] });
    expect(mockFetch.mock.calls[0]![0]).toBe(
      `${location.origin}/api/tools/java?force=jdtls%2Cmaven`,
    );
  });
});

describe("tools.ensure", () => {
  it("falls back to per-tool install when create says the tool exists", async () => {
    mockFetch
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: "tool already exists: gh", code: "tool_exists" }), {
          status: 409,
        }),
      )
      .mockResolvedValueOnce(new Response(jobBody, { status: 202 }));
    const d = await ensureTool.dispatch({ name: "gh" });
    expect(mockFetch).toHaveBeenCalledTimes(2);
    expect(mockFetch.mock.calls[0]![0]).toBe("/api/tools");
    expect(mockFetch.mock.calls[1]![0]).toBe("/api/tools/gh/install");
    expect(d?.job?.id).toBe("tj-1");
  });

  it("enables a disabled template when its install answers tool_disabled", async () => {
    mockFetch
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: "tool already exists: gh", code: "tool_exists" }), {
          status: 409,
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: "tool is disabled", code: "tool_disabled" }), {
          status: 409,
        }),
      )
      .mockResolvedValueOnce(new Response(jobBody, { status: 202 }));
    const d = await ensureTool.dispatch({ name: "gh" });
    expect(mockFetch).toHaveBeenCalledTimes(3);
    expect(mockFetch.mock.calls[2]![0]).toBe("/api/tools/gh");
    expect(mockFetch.mock.calls[2]![1].method).toBe("PATCH");
    expect(JSON.parse(mockFetch.mock.calls[2]![1].body as string)).toEqual({ disabled: false });
    expect(d?.job?.id).toBe("tj-1");
  });

  it.each([
    ["create", 1],
    ["the install fallback", 2],
  ])("ends at a tool_apt_unavailable answer to %s", async (_, calls) => {
    const apt = new Response(
      JSON.stringify({ error: "apt cannot install here", code: "tool_apt_unavailable" }),
      { status: 409 },
    );
    if (calls === 2) {
      mockFetch.mockResolvedValueOnce(
        new Response(JSON.stringify({ error: "tool already exists: gh", code: "tool_exists" }), {
          status: 409,
        }),
      );
    }
    mockFetch.mockResolvedValueOnce(apt);
    const outcome = await ensureTool.dispatch({ name: "gh" }).outcome;
    expect(mockFetch).toHaveBeenCalledTimes(calls);
    expect(outcome).toMatchObject({
      status: "error",
      error: { code: "tool_apt_unavailable", status: 409 },
    });
  });

  it("carries a rate limit's body as the error's cause", async () => {
    const body = {
      error: "GitHub API rate limit exceeded",
      code: "forge_rate_limited",
      rate_limit: { family: "github", authenticated: false },
    };
    mockFetch.mockResolvedValue(new Response(JSON.stringify(body), { status: 503 }));
    const outcome = await ensureTool.dispatch({ name: "gh" }).outcome;
    expect(outcome).toMatchObject({
      status: "error",
      error: { code: "forge_rate_limited", cause: body },
    });
  });

  it.each([
    ["a toolbelt refusal", "tool_queue_full", "job queue is full"],
    ["the engine down", "tools_unavailable", "tools.json is invalid: parse: x"],
  ])("fails with the envelope's error on %s", async (_, code, error) => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error, code }), {
        status: 503,
      }),
    );
    const outcome = await ensureTool.dispatch({ name: "gh" }).outcome;
    expect(mockFetch).toHaveBeenCalledTimes(1);
    expect(outcome).toMatchObject({
      status: "error",
      error: { message: error, code, status: 503 },
    });
  });

  it("returns the job directly when create succeeds", async () => {
    mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
    const d = await ensureTool.dispatch({ name: "gh" });
    expect(mockFetch).toHaveBeenCalledTimes(1);
    expect(d?.job?.id).toBe("tj-1");
  });

  it("fails on a 2xx body that is not a job response", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ job: { id: 7 } }), { status: 202 }));
    const d = await ensureTool.dispatch({ name: "gh" });
    expect(d).toBeNull();
  });
});

describe("a tool name the URL parser would drop or climb", () => {
  const actions = [
    ["tools.install", (name: string) => installTool.dispatch({ name })],
    ["tools.patch", (name: string) => patchTool.dispatch({ name, pin: true })],
    ["tools.delete", (name: string) => deleteTool.dispatch({ name })],
    ["tools.ensure", (name: string) => ensureTool.dispatch({ name })],
  ] as const;
  for (const [action, dispatch] of actions) {
    it.each(["", ".", ".."])(`${action} fails on %j and sends no request`, async (name) => {
      mockFetch.mockResolvedValue(new Response(jobBody, { status: 202 }));
      const o = await dispatch(name).outcome;
      expect(o).toMatchObject({ status: "error", error: { code: INVALID_PATH_SEGMENT } });
      expect(mockFetch).not.toHaveBeenCalled();
    });
  }
});

describe("tools.search", () => {
  // ABSENT must read as unstated, not as `matched: 0` or `apt_state: "unavailable"`.
  it("leaves the optional fields absent when the engine states none", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ results: [], apt_available: true, truncated: false }), {
        status: 200,
      }),
    );
    const d = await searchTools.dispatch({ q: "rg" });
    expect(d).not.toBeNull();
    expect(d).not.toHaveProperty("apt_state");
    expect(d).not.toHaveProperty("matched");
    expect(d).not.toHaveProperty("apt_reason");
    expect(d?.apt_available).toBe(true);
    expect(d?.truncated).toBe(false);
  });

  it("reads the apt reason the engine states with an unavailable apt", async () => {
    mockFetch.mockResolvedValue(
      new Response(
        JSON.stringify({
          results: [],
          apt_available: false,
          apt_state: "unavailable",
          apt_reason: "apt packages need the container to run as root",
          truncated: false,
        }),
        { status: 200 },
      ),
    );
    const d = await searchTools.dispatch({ q: "sl" });
    expect(d?.apt_state).toBe("unavailable");
    expect(d?.apt_reason).toBe("apt packages need the container to run as root");
  });

  it("reads both additive fields when the engine states them", async () => {
    mockFetch.mockResolvedValue(
      new Response(
        JSON.stringify({
          results: [],
          apt_available: false,
          apt_state: "indexing",
          matched: 6627,
          truncated: true,
        }),
        { status: 200 },
      ),
    );
    const d = await searchTools.dispatch({ q: "python" });
    expect(d?.apt_state).toBe("indexing");
    expect(d?.matched).toBe(6627);
  });

  // The body is cast, not decoded, so a wrong-shaped value is unstated, never rendered.
  it("treats a wrong-shaped optional field as unstated", async () => {
    mockFetch.mockResolvedValue(
      new Response(
        JSON.stringify({
          results: [],
          apt_available: true,
          apt_state: "warming",
          apt_reason: { text: "root" },
          matched: "many",
          truncated: false,
        }),
        { status: 200 },
      ),
    );
    const d = await searchTools.dispatch({ q: "rg" });
    expect(d).not.toHaveProperty("apt_state");
    expect(d).not.toHaveProperty("apt_reason");
    expect(d).not.toHaveProperty("matched");
  });

  it("GETs with the query encoded and dedupes", async () => {
    mockFetch.mockImplementation(
      () =>
        new Promise((r) =>
          setTimeout(() => {
            r(new Response(JSON.stringify({ results: [] }), { status: 200 }));
          }, 50),
        ),
    );
    const p1 = searchTools.dispatch({ q: "rip grep" });
    const p2 = searchTools.dispatch({ q: "rip grep" });
    await vi.advanceTimersByTimeAsync(50);
    await Promise.all([p1, p2]);
    expect(mockFetch).toHaveBeenCalledTimes(1);
    expect(mockFetch.mock.calls[0]![0]).toBe(`${location.origin}/api/tools/search?q=rip%20grep`);
  });
});

describe("tools.jobs", () => {
  it("GETs /api/tools/jobs", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ recent: [] }), { status: 200 }));
    await getToolsJobs.dispatch(undefined);
    expect(mockFetch.mock.calls[0]![0]).toBe(`${location.origin}/api/tools/jobs`);
  });
});

describe("tools.cancel_job", () => {
  it("POSTs to the job cancel path", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await cancelToolJob.dispatch({ id: "tj-9" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools/jobs/tj-9/cancel`);
    expect(opts.method).toBe("POST");
  });
});

describe("tools.run_diagnostics", () => {
  it("dedupes concurrent dispatches", async () => {
    mockFetch.mockImplementation(
      () =>
        new Promise((r) =>
          setTimeout(() => {
            r(new Response(JSON.stringify({}), { status: 200 }));
          }, 50),
        ),
    );
    const p1 = runDiagnostics.dispatch(undefined);
    const p2 = runDiagnostics.dispatch(undefined);
    await vi.advanceTimersByTimeAsync(50);
    await Promise.all([p1, p2]);
    expect(mockFetch).toHaveBeenCalledTimes(1);
  });
});

describe("tools.status", () => {
  it("GETs /api/tools/status and dedupes", async () => {
    mockFetch.mockImplementation(
      () =>
        new Promise((r) =>
          setTimeout(() => {
            r(new Response(JSON.stringify({ npx: false, gh: true }), { status: 200 }));
          }, 50),
        ),
    );
    const p1 = getToolsStatus.dispatch(undefined);
    const p2 = getToolsStatus.dispatch(undefined);
    await vi.advanceTimersByTimeAsync(50);
    const [r1] = await Promise.all([p1, p2]);
    expect(mockFetch).toHaveBeenCalledTimes(1);
    expect(r1).toEqual({ npx: false, gh: true });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/tools/status`);
    expect(opts.method).toBe("GET");
  });
});
