import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

vi.mock("./api-client.js", () => ({
  apiGetOrError: vi.fn(),
  // Present-but-inert so real-ESM linking succeeds: the tab projection widened this graph and these
  // names are imported somewhere in it. No case here calls them.
  apiGet: vi.fn(),
  apiGetTyped: vi.fn(),
}));

vi.mock("./banner-stack.js", () => ({
  GLOBAL_BANNER: "*",
  showBanner: vi.fn(),
  clearBannerCodes: vi.fn(),
}));

const { mockOpenSetting } = vi.hoisted(() => ({ mockOpenSetting: vi.fn() }));
vi.mock("./settings-highlight.js", () => ({ openSetting: mockOpenSetting }));

// The sign-in CTA's destination. Mocked like the two above: a call into it is a command at this
// module's boundary, and the real one reads #login-modal out of the DOM registry.
const { mockShowLoginModal } = vi.hoisted(() => ({ mockShowLoginModal: vi.fn() }));
vi.mock("./modals.js", () => ({ showLoginModal: mockShowLoginModal }));

import { checkRuntimeHealth, runtimeStatusLine } from "./runtime-health.js";
import { apiGetOrError } from "./api-client.js";
import { showBanner, clearBannerCodes } from "./banner-stack.js";

const mockedGet = vi.mocked(apiGetOrError);
const mockedShow = vi.mocked(showBanner);
const mockedClear = vi.mocked(clearBannerCodes);

// The module re-arms a re-probe timer after every unready answer, and that timer is module state.
// Fake timers file-wide keep one case's pending probe from firing into another's mocks:
// useRealTimers discards the fake clock, so a pending re-probe goes with it.
beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
});

describe("runtime-health: degraded banner reconciliation", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("shows the global banner when health reports kiro-cli unavailable", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: ["kiro-cli unavailable"] },
    });
    await checkRuntimeHealth();
    expect(mockedShow).toHaveBeenCalledTimes(1);
    const [chatID, code, message, level, dismissible] = mockedShow.mock.calls[0]!;
    expect(chatID).toBe("*");
    expect(code).toBe("runtime_degraded");
    expect(message).toContain("kiro-cli");
    expect(message).toContain("restart the container");
    expect(level).toBe("error");
    expect(dismissible).toBe(false);
  });

  it("carries an in-app jump to Run diagnostics", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: ["kiro-cli installing"] },
    });
    await checkRuntimeHealth();

    const link = mockedShow.mock.calls[0]?.[5];
    expect(link?.label).toBe("Run diagnostics");
    // An href would be dropped by the banner's link gate (it refuses a relative URL), so an in-app jump
    // must be a callback, not a link.
    expect(link?.href).toBeUndefined();
    link?.onClick?.();
    expect(mockOpenSetting).toHaveBeenCalledWith("general", "diagnostics-run");
  });

  // The reasons are a LIFECYCLE, and a first boot spends minutes in the first one. Matching a
  // single literal would leave that window with no banner while every chat fails.
  it.each([
    ["kiro-cli installing", "info", "downloading"],
    ["kiro-cli install retrying", "info", "retried"],
    ["kiro-cli required settings not enforced", "error", "auto-update"],
    ["kiro-cli some future state", "error", "not installed"],
  ])("banners the %s state", async (reason, wantLevel, wantText) => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: [reason] },
    });
    await checkRuntimeHealth();
    expect(mockedShow).toHaveBeenCalledTimes(1);
    const [, , message, level, dismissible] = mockedShow.mock.calls[0]!;
    expect(message).toContain(wantText);
    expect(level).toBe(wantLevel);
    expect(dismissible).toBe(false);
  });

  it("clears the banner when health is ok", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: true,
      status: 200,
      data: { status: "ok" },
      error: "",
    });
    await checkRuntimeHealth();
    expect(mockedShow).not.toHaveBeenCalled();
    expect(mockedClear).toHaveBeenCalledWith("*", ["runtime_degraded"]);
  });

  it("says that the last night has no backup, jumps to its setting, and stops once it has one", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: true,
      status: 200,
      data: {},
      error: "",
      body: { status: "ok", warnings: ["chats not backed up"] },
    });
    await checkRuntimeHealth();
    const [chatID, code, message, level, , link] = mockedShow.mock.calls[0]!;
    expect([chatID, code, level]).toEqual(["*", "chats_not_backed_up", "warning"]);
    expect(message).toContain("no backup of your chats");
    link?.onClick();
    expect(mockOpenSetting).toHaveBeenCalledWith("general", "flag-nightly-backup");
    expect(mockedClear).not.toHaveBeenCalledWith("*", ["chats_not_backed_up"]);

    mockedGet.mockResolvedValueOnce({
      ok: true,
      status: 200,
      data: {},
      error: "",
      body: { status: "ok" },
    });
    await checkRuntimeHealth();
    expect(mockedClear).toHaveBeenCalledWith("*", ["chats_not_backed_up"]);
  });

  it("does not show the banner for a startup/shutdown 503", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: ["starting up or shutting down"] },
    });
    await checkRuntimeHealth();
    expect(mockedShow).not.toHaveBeenCalled();
    expect(mockedClear).toHaveBeenCalledWith("*", ["runtime_degraded"]);
  });

  it("does not show the banner on a plain network failure (no body)", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 0,
      data: null,
      error: "network error",
    });
    await checkRuntimeHealth();
    expect(mockedShow).not.toHaveBeenCalled();
    expect(mockedClear).toHaveBeenCalled();
  });
});

// The second reason family, and the reason it is a family of its own: a signed-out runtime is not
// an install state, so it must not inherit the install copy — which would tell the reader to
// restart the container, the one action that cannot help.
describe("runtime-health: the sign-in family", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  // The sign-in banner is signin-health.ts's, driven by the server's sign-in state; /healthz's sign-in reason
  // only words the status card's line, so the page never shows two sign-in banners.
  it("raises no banner for a signed-out runtime and clears the install family's", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: ["sign-in required"] },
    });
    await checkRuntimeHealth();

    expect(mockedShow).not.toHaveBeenCalled();
    expect(mockShowLoginModal).not.toHaveBeenCalled();
    expect(mockedClear).toHaveBeenCalledWith("*", ["runtime_degraded"]);
    expect(runtimeStatusLine()).toBe("kiro-cli signed out");
  });

  it("probes the health route", async () => {
    mockedGet.mockResolvedValueOnce({ ok: true, status: 200, data: { status: "ok" }, error: "" });
    await checkRuntimeHealth();
    expect(mockedGet).toHaveBeenCalledWith("/healthz");
  });

  // The server lists every standing fault with the kiro-cli install before sign-in, and a
  // signed-out runtime with no usable kiro-cli is an install problem first.
  it("banners the first reason when several faults stand", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: ["kiro-cli installing", "sign-in required"] },
    });
    await checkRuntimeHealth();
    expect(mockedShow).toHaveBeenCalledTimes(1);
    expect(mockedShow.mock.calls[0]?.[1]).toBe("runtime_degraded");
    expect(runtimeStatusLine()).toBe("kiro-cli installing");
  });

  it.each([
    { reasons: ["chats cannot be opened"], line: "ready" },
    { reasons: ["chats cannot be opened", "kiro-cli installing"], line: "kiro-cli installing" },
    { reasons: ["chats cannot be opened", "sign-in required"], line: "kiro-cli signed out" },
  ])(
    "banners chats that do not open before every other fault: $reasons",
    async ({ reasons, line }) => {
      mockedGet.mockResolvedValueOnce({
        ok: false,
        status: 503,
        data: null,
        error: "HTTP 503",
        body: { status: "unhealthy", reasons },
      });
      await checkRuntimeHealth();
      expect(mockedShow).toHaveBeenCalledTimes(1);
      const [, code, message, level, dismissible] = mockedShow.mock.calls[0]!;
      expect(code).toBe("runtime_degraded");
      expect(message).toContain("cannot open its chats");
      expect(message).toContain("deleted nothing");
      expect(level).toBe("error");
      expect(dismissible).toBe(false);
      expect(runtimeStatusLine()).toContain(line);
    },
  );

  it("does not read a kiro-cli install reason as a sign-in one", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: ["kiro-cli installing"] },
    });
    await checkRuntimeHealth();
    expect(mockedShow.mock.calls[0]?.[1]).toBe("runtime_degraded");
    expect(mockedShow.mock.calls[0]?.[5]?.label).toBe("Run diagnostics");
  });

  it("clears the install family's banner once a token vends again", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: true,
      status: 200,
      data: { status: "ok" },
      error: "",
    });
    await checkRuntimeHealth();
    expect(mockedShow).not.toHaveBeenCalled();
    expect(mockedClear).toHaveBeenCalledWith("*", ["runtime_degraded"]);
  });
});

// The status card's agent-runtime line. It had no writer from the first commit and rendered a
// literal "-" forever; these pin that it now follows the same verdict the banner does, so the popup
// and the banner cannot disagree about whether chats can start.
describe("runtime-health: the status card's agent-runtime line", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it.each([
    ["kiro-cli installing"],
    ["kiro-cli install retrying"],
    ["kiro-cli unavailable"],
    ["kiro-cli required settings not enforced"],
    ["kiro-cli some future state"],
  ])("renders the %s reason verbatim", async (reason) => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: [reason] },
    });
    await checkRuntimeHealth();
    // Verbatim on purpose, including an unknown state: the server already phrases the reason as a
    // status line, so a translation table here would add a second vocabulary to keep in step and
    // would render a future state as the wrong one of today's.
    expect(runtimeStatusLine()).toBe(reason);
  });

  it("reads ready on a healthy probe", async () => {
    mockedGet.mockResolvedValueOnce({ ok: true, status: 200, data: { status: "ok" }, error: "" });
    await checkRuntimeHealth();
    expect(runtimeStatusLine()).toBe("kiro-cli ready");
  });

  it("reads signed out for the sign-in family", async () => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: ["sign-in required"] },
    });
    await checkRuntimeHealth();
    expect(runtimeStatusLine()).toBe("kiro-cli signed out");
  });

  // Neither ready nor degraded, and the distinction matters: claiming "ready" here would assert
  // something the probe never established, and reusing a degraded reason would blame kiro-cli for
  // the server being mid-restart.
  it.each([
    ["a startup/shutdown 503", { status: "unhealthy", reasons: ["starting up or shutting down"] }],
    ["a network failure", undefined],
  ])("reads unknown for %s", async (_label, body) => {
    mockedGet.mockResolvedValueOnce({
      ok: false,
      status: body === undefined ? 0 : 503,
      data: null,
      error: "unreachable",
      ...(body === undefined ? {} : { body }),
    });
    await checkRuntimeHealth();
    expect(runtimeStatusLine()).toBe("kiro-cli unknown");
  });
});

// The install banner says it clears itself, and nothing made that true: one boot probe plus a
// transport-gap listener, while a first boot installing for minutes keeps its SSE stream, so no gap
// ever fired.
describe("runtime-health: the unready re-probe", () => {
  const PAST_ANY_CADENCE_MS = 60_000;

  function answer(reason: string): void {
    mockedGet.mockResolvedValue({
      ok: false,
      status: 503,
      data: null,
      error: "HTTP 503",
      body: { status: "unhealthy", reasons: [reason] },
    });
  }

  function ready(): void {
    mockedGet.mockResolvedValue({ ok: true, status: 200, data: { status: "ok" }, error: "" });
  }

  // The re-probe BACKS OFF, and how far it has backed off is module state that a ready answer
  // resets — so every case here starts from a recovered runtime, or it inherits the previous case's
  // interval and its window carries no probe.
  beforeEach(async () => {
    ready();
    await checkRuntimeHealth();
    vi.clearAllMocks();
  });

  it("re-probes an installing runtime and stops on the first ready answer", async () => {
    answer("kiro-cli installing");
    await checkRuntimeHealth();
    expect(mockedGet).toHaveBeenCalledTimes(1);

    ready();
    await vi.advanceTimersByTimeAsync(PAST_ANY_CADENCE_MS);
    // Exactly one re-probe: it found the runtime ready, so the next one is an hour away.
    expect(mockedGet).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(PAST_ANY_CADENCE_MS * 3);
    expect(mockedGet).toHaveBeenCalledTimes(2);
  });

  it("asks a healthy server again within the hour, so an open page hears of a missing backup and of its end", async () => {
    ready();
    await checkRuntimeHealth();
    await vi.advanceTimersByTimeAsync(PAST_ANY_CADENCE_MS);
    expect(mockedGet).toHaveBeenCalledTimes(1);

    const HOUR_MS = 3_600_000;
    mockedGet.mockResolvedValue({
      ok: true,
      status: 200,
      data: {},
      error: "",
      body: { status: "ok", warnings: ["chats not backed up"] },
    });
    await vi.advanceTimersByTimeAsync(HOUR_MS);
    expect(mockedShow.mock.calls.map((c) => c[1])).toEqual(["chats_not_backed_up"]);

    mockedClear.mockClear();
    ready();
    await vi.advanceTimersByTimeAsync(HOUR_MS);
    expect(mockedClear).toHaveBeenCalledWith("*", ["chats_not_backed_up"]);
  });

  it("keeps re-probing a startup 503 that raises no banner at all", async () => {
    // The window an install BEGINS in: the server is still starting, so this reason names neither
    // family and clears both banners. Without a re-probe here nothing would ever ask again, and the
    // installing banner would never appear in the first place.
    answer("starting up or shutting down");
    await checkRuntimeHealth();
    expect(mockedShow).not.toHaveBeenCalled();

    await vi.advanceTimersByTimeAsync(PAST_ANY_CADENCE_MS);
    expect(mockedGet.mock.calls.length).toBeGreaterThan(1);
  });

  // An install converges in minutes; a page left open against a STOPPED server never does, so a
  // flat cadence is one /healthz per tick for as long as that tab lives. These two bind to the
  // GROWTH rather than to the numbers.
  it("backs off rather than probing at the initial cadence forever", async () => {
    const TEN_MINUTES_MS = 600_000;
    answer("kiro-cli unavailable");
    await checkRuntimeHealth();

    await vi.advanceTimersByTimeAsync(TEN_MINUTES_MS);

    // A flat initial cadence would issue tens of probes over this window.
    expect(mockedGet.mock.calls.length).toBeLessThan(15);
    // Still probing, though: a permanently degraded runtime is a state the banner must keep
    // reflecting, so this backs OFF rather than giving up.
    expect(mockedGet.mock.calls.length).toBeGreaterThan(3);
  });

  it("hands the fast cadence back once the runtime recovers", async () => {
    const TEN_MINUTES_MS = 600_000;
    // Longer than the first interval and far shorter than the ceiling, which is the only window the
    // reset is observable through.
    const SHORT_WINDOW_MS = 30_000;
    answer("kiro-cli unavailable");
    await checkRuntimeHealth();
    await vi.advanceTimersByTimeAsync(TEN_MINUTES_MS);
    ready();
    await vi.advanceTimersByTimeAsync(TEN_MINUTES_MS);
    const settled = mockedGet.mock.calls.length;

    answer("kiro-cli installing");
    await checkRuntimeHealth();
    await vi.advanceTimersByTimeAsync(SHORT_WINDOW_MS);

    // Without the reset the next probe would still be at the previous outage's ceiling, so this
    // window would carry none.
    expect(mockedGet.mock.calls.length).toBeGreaterThan(settled + 1);
  });

  it("holds one pending re-probe however many times it is asked", async () => {
    answer("kiro-cli install retrying");
    await checkRuntimeHealth();
    await checkRuntimeHealth();
    await checkRuntimeHealth();
    expect(mockedGet).toHaveBeenCalledTimes(3);

    ready();
    await vi.advanceTimersByTimeAsync(PAST_ANY_CADENCE_MS);
    // One slot, so three arms leave one timer rather than three.
    expect(mockedGet).toHaveBeenCalledTimes(4);
  });
});
