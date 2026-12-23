import { describe, it, expect, vi, beforeEach, afterEach, type Mock } from "vitest";
import { settingsPayload } from "./__test-helpers__/settings.js";

vi.mock("./api-client.js", () => ({
  apiGet: vi.fn(() => Promise.resolve({})),
  withTimeout: () => AbortSignal.timeout(30000),
  API_TIMEOUT_MS: 30000,
  // Present-but-inert so real-ESM linking succeeds: the tab projection widened this graph and these
  // names are imported somewhere in it. No case here calls them.
  apiGetTyped: vi.fn(),
}));
vi.mock("./save-indicator.js", () => ({
  showSaving: vi.fn(),
  showSaved: vi.fn(),
  showError: vi.fn(),
}));
vi.mock("./toast.js", () => ({
  info: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
  showToast: vi.fn(),
}));

import {
  patchSettings,
  loadSettings,
  noteSettingsEvent,
  newestSettings,
  refreshSettings,
  adoptSettings,
  settingsAsShown,
  shownSettingsSignal,
  showFallbackAnswer,
  __testResetTracking,
} from "./persist.js";
import type { EffectiveSettings } from "./persist.js";
import { decodeEffectiveSettings } from "./wire/decoders.gen.js";
import { isPending } from "./actions/index.js";

// A write settling after the next case's reset would record its answer in that case's tracker.
afterEach(async () => {
  await vi.waitFor(() => {
    expect(isPending("settings.patch"), "every write settled").toBe(false);
  });
});

/** The server's answer to a settings PATCH: the default settings with the write's body committed. */
let commits = 0;

/** A server that commits each write at the next revision, above any settings a test seeds. */
function committed(_url: unknown, init?: RequestInit): Promise<Response> {
  const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : {};
  return Promise.resolve(
    Response.json(
      settingsPayload({
        ...(body as Partial<EffectiveSettings>),
        settings_epoch: 1,
        settings_revision: ++commits,
      }),
    ),
  );
}

describe("patchSettings debounce coalescing", () => {
  let fetchSpy: Mock<(url: unknown, init?: RequestInit) => Promise<Response>>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    fetchSpy = vi.fn(committed);
    vi.stubGlobal("fetch", fetchSpy);
    // Reset the settings state so tests don't bleed state between each other. Without this,
    // patchSettings({last_merge_method: "model-x"}) in test N+1 would be filtered out as a duplicate of
    // test N's value.
    __testResetTracking();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("coalesces multiple rapid calls into a single PATCH with merged body", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(patchSettings({ notifications_enabled: true }));
    kept.push(patchSettings({ debug_logs: true }));
    kept.push(patchSettings({ last_merge_method: "model-x" }));

    // Advance past debounce.
    await vi.advanceTimersByTimeAsync(350);

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/settings`);
    expect(init!.method).toBe("PATCH");
    expect(JSON.parse(init!.body as string)).toEqual({
      notifications_enabled: true,
      debug_logs: true,
      last_merge_method: "model-x",
    });
    await Promise.all(kept);
  });

  it("last-writer-wins for same key across rapid calls", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(patchSettings({ last_merge_method: "model-e-4" }));
    kept.push(patchSettings({ last_merge_method: "model-x" }));
    kept.push(patchSettings({ last_merge_method: "model-f" }));

    await vi.advanceTimersByTimeAsync(350);

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [, init] = fetchSpy.mock.calls[0]!;
    expect(JSON.parse(init!.body as string)).toEqual({
      last_merge_method: "model-f",
    });
    await Promise.all(kept);
  });

  it("property: N rapid calls produce merged result matching Object.assign", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    // NOTE: This property test uses Math.random for fuzzing. Failures may not be reproducible
    // without seeding. Log `iter` on failure to narrow down.
    const iterations = 50;
    for (let iter = 0; iter < iterations; iter++) {
      fetchSpy.mockClear();
      // Each iteration is an independent batch; reset the settings state so values from prior
      // iterations don't filter out patches in this one.
      __testResetTracking();
      const keys = ["notifications_enabled", "debug_logs", "last_merge_method"] as const;
      const patches: Record<string, unknown>[] = [];
      const count = 1 + Math.floor(Math.random() * 5);
      for (let i = 0; i < count; i++) {
        const patch: Record<string, unknown> = {};
        for (const k of keys) {
          if (Math.random() > 0.5) {
            patch[k] =
              k === "last_merge_method"
                ? ["a", "b", "c"][Math.floor(Math.random() * 3)]
                : Math.random() > 0.5;
          }
        }
        if (Object.keys(patch).length > 0) {
          patches.push(patch);
        }
      }
      if (patches.length === 0) {
        continue;
      }

      for (const patch of patches) {
        kept.push(patchSettings(patch as Parameters<typeof patchSettings>[0]));
      }
      await vi.advanceTimersByTimeAsync(350);

      const expected: Record<string, unknown> = {};
      for (const patch of patches) {
        Object.assign(expected, patch);
      }

      const calls = fetchSpy.mock.calls;
      expect(calls.length).toBe(1);
      const [, init] = calls[0]!;
      expect(JSON.parse(init!.body as string)).toEqual(expected);
    }
    await Promise.all(kept);
  });
});

describe("patchSettings no-op dedup", () => {
  let fetchSpy: Mock<(url: unknown, init?: RequestInit) => Promise<Response>>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    fetchSpy = vi.fn(committed);
    vi.stubGlobal("fetch", fetchSpy);
    __testResetTracking();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("skips PATCH when the value matches the seeded server state (page-reload bootstrap case)", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ supervised_default: false, last_merge_method: "model-x" }));
    // Simulate the bootstrap fire from onSelectionChange: same supervised_default value the server
    // already has.
    kept.push(patchSettings({ supervised_default: false }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("PATCHes only the changed key when bootstrap and a real change overlap", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ supervised_default: false, last_merge_method: "model-x" }));
    // supervised_default unchanged, last_merge_method changed.
    kept.push(patchSettings({ supervised_default: false }));
    kept.push(patchSettings({ last_merge_method: "model-f" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(JSON.parse((fetchSpy.mock.calls[0]![1] as RequestInit).body as string)).toEqual({
      last_merge_method: "model-f",
    });
    await Promise.all(kept);
  });

  it("the second identical patch in a session is also filtered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(patchSettings({ last_merge_method: "model-x" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    fetchSpy.mockClear();
    kept.push(patchSettings({ last_merge_method: "model-x" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("PATCHes again when the value changes back after a different value", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ last_merge_method: "model-x" }));
    kept.push(patchSettings({ last_merge_method: "model-f" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    fetchSpy.mockClear();
    // Round-tripping back to "model-x" IS a change (current is "model-f").
    kept.push(patchSettings({ last_merge_method: "model-x" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(JSON.parse((fetchSpy.mock.calls[0]![1] as RequestInit).body as string)).toEqual({
      last_merge_method: "model-x",
    });
    await Promise.all(kept);
  });

  it("array-valued settings dedup correctly", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ agent_ignore_files: ["a", "b", "c"] }));
    kept.push(patchSettings({ agent_ignore_files: ["a", "b", "c"] }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).not.toHaveBeenCalled();
    // Different order is treated as different (we use deterministic JSON).
    kept.push(patchSettings({ agent_ignore_files: ["c", "b", "a"] }));
    await vi.advanceTimersByTimeAsync(350);
    expect(JSON.parse((fetchSpy.mock.calls[0]![1] as RequestInit).body as string)).toEqual({
      agent_ignore_files: ["c", "b", "a"],
    });
    await Promise.all(kept);
  });

  it("does not fire showSaving when every key in the patch is filtered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ supervised_default: true }));
    const { showSaving } = await import("./save-indicator.js");
    kept.push(patchSettings({ supervised_default: true }));
    await vi.advanceTimersByTimeAsync(350);
    expect(showSaving).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("resolvers fire even when showSaved throws (try/finally guarantee)", async () => {
    const { showSaved } = await import("./save-indicator.js");
    const consoleErr = vi.spyOn(console, "error").mockImplementation(() => undefined);
    vi.mocked(showSaved).mockImplementation(() => {
      throw new Error("indicator boom");
    });
    const p = patchSettings({ last_merge_method: "model-a" });
    await vi.advanceTimersByTimeAsync(350);
    // The promise should still resolve (resolvers fire in finally block).
    const result = await p;
    expect(result).not.toBeUndefined();
    expect(consoleErr).toHaveBeenCalled();
    consoleErr.mockRestore();
    vi.mocked(showSaved).mockReset();
  });
});

describe("patchSettings unload flush", () => {
  let fetchSpy: Mock<(url: unknown, init?: RequestInit) => Promise<Response>>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    fetchSpy = vi.fn(committed);
    vi.stubGlobal("fetch", fetchSpy);
    __testResetTracking();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("sends a still-debounced PATCH when the page is about to unload", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(patchSettings({ last_merge_method: "model-a" }));
    // Inside the 300ms debounce: nothing has gone out yet, so navigating away now is where a
    // setting gets silently lost.
    expect(fetchSpy).not.toHaveBeenCalled();

    window.dispatchEvent(new Event("beforeunload"));
    await vi.advanceTimersByTimeAsync(0);

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(JSON.parse((fetchSpy.mock.calls[0]![1] as RequestInit).body as string)).toEqual({
      last_merge_method: "model-a",
    });
    await Promise.all(kept);
  });

  it("sends nothing on unload when there is no pending write", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(patchSettings({ last_merge_method: "model-a" }));
    window.dispatchEvent(new Event("beforeunload"));
    await vi.advanceTimersByTimeAsync(0);
    fetchSpy.mockClear();

    // The queue drained on the first unload; a second one must not PATCH an empty body.
    window.dispatchEvent(new Event("beforeunload"));
    await vi.advanceTimersByTimeAsync(350);

    expect(fetchSpy).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("answers every write the tracking reset cancels as failed and never sends them", async () => {
    const cancelled = [
      patchSettings({ last_merge_method: "model-a" }),
      patchSettings({ last_merge_method: "model-b" }),
    ];
    __testResetTracking();
    await expect(Promise.all(cancelled)).resolves.toEqual([
      { outcome: "failed" },
      { outcome: "failed" },
    ]);
    await vi.advanceTimersByTimeAsync(350);
    // The reset disarms the debounce: a timer left armed would send the dropped edit into a later test.
    expect(fetchSpy).not.toHaveBeenCalled();
  });
});

describe("patchSettings failure handling", () => {
  let fetchSpy: Mock<(url: unknown, init?: RequestInit) => Promise<Response>>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    fetchSpy = vi.fn(committed);
    vi.stubGlobal("fetch", fetchSpy);
    __testResetTracking();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("shows the error indicator when the server rejects the write", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const { showError } = await import("./save-indicator.js");
    fetchSpy.mockImplementation(() => Promise.resolve(new Response("nope", { status: 500 })));
    kept.push(patchSettings({ last_merge_method: "model-a" }));
    // waitFor rather than a fixed advance: a real browser reads a failed response's body through a
    // stream, so the error path settles a macrotask or two after the debounce fires. The assertion
    // is unchanged; only the wait is event-driven instead of a guessed constant.
    await vi.waitFor(() => {
      expect(showError).toHaveBeenCalled();
    });
    await Promise.all(kept);
  });

  it("re-sends a value the server rejected instead of filtering it as sent", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ last_merge_method: "model-x" }));
    fetchSpy.mockImplementation(() => Promise.resolve(new Response("nope", { status: 500 })));
    kept.push(patchSettings({ last_merge_method: "model-a" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).toHaveBeenCalledTimes(1);

    // The failed write left the settings state at what the server holds, so asking for it again is
    // a change, not a repeat. Otherwise the retry is dropped on the floor and the setting
    // never reaches the server.
    fetchSpy.mockClear();
    fetchSpy.mockImplementation(committed);
    kept.push(patchSettings({ last_merge_method: "model-a" }));
    await vi.advanceTimersByTimeAsync(350);

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(JSON.parse((fetchSpy.mock.calls[0]![1] as RequestInit).body as string)).toEqual({
      last_merge_method: "model-a",
    });
    await Promise.all(kept);
  });

  it("keeps the first pre-patch value when a key is written twice before flushing", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ last_merge_method: "model-x" }));
    fetchSpy.mockImplementation(() => Promise.resolve(new Response("nope", { status: 500 })));
    // Two writes coalesce into one PATCH; after its failure the state shows the value the server
    // still holds ("model-x"), not the intermediate one.
    kept.push(patchSettings({ last_merge_method: "model-a" }));
    kept.push(patchSettings({ last_merge_method: "model-b" }));
    await vi.advanceTimersByTimeAsync(350);

    fetchSpy.mockClear();
    fetchSpy.mockImplementation(committed);
    kept.push(patchSettings({ last_merge_method: "model-x" }));
    await vi.advanceTimersByTimeAsync(350);

    // "model-x" is what the server has, so this is a no-op. Had the failure left "model-a" shown, this
    // would PATCH.
    expect(fetchSpy).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("flips a checkbox back when the server rejects its write", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = true;
    fetchSpy.mockImplementation(() => Promise.resolve(new Response("nope", { status: 500 })));

    kept.push(
      patchSettings(
        { notifications_enabled: true },
        { el: box, key: "notifications_enabled", on: true },
      ),
    );
    await vi.advanceTimersByTimeAsync(350);

    // Nothing was adopted, so the switch goes back to what it showed before the click.
    expect(box.checked).toBe(false);
    await Promise.all(kept);
  });

  it("puts a switch back to whether its key holds its on value", async () => {
    const kept2: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ chat_retention_days: 60 }));
    const forever = document.createElement("input");
    forever.type = "checkbox";
    forever.checked = false;
    fetchSpy.mockImplementation(() => Promise.resolve(new Response("nope", { status: 500 })));

    kept2.push(
      patchSettings(
        { chat_retention_days: 30 },
        { el: forever, key: "chat_retention_days", on: -1 },
      ),
    );
    forever.checked = true;
    kept2.push(
      patchSettings(
        { chat_retention_days: -1 },
        { el: forever, key: "chat_retention_days", on: -1 },
      ),
    );
    await vi.advanceTimersByTimeAsync(350);

    await vi.waitFor(() => {
      expect(forever.checked, "60 days kept is not forever").toBe(false);
    });
    await Promise.all(kept2);
  });

  it("leaves the checkbox alone when the write succeeds", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = true;

    kept.push(
      patchSettings(
        { notifications_enabled: true },
        { el: box, key: "notifications_enabled", on: true },
      ),
    );
    await vi.advanceTimersByTimeAsync(350);

    expect(box.checked).toBe(true);
    await Promise.all(kept);
  });
});

describe("patchSettings saving indicator", () => {
  let fetchSpy: Mock<(url: unknown, init?: RequestInit) => Promise<Response>>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    fetchSpy = vi.fn(committed);
    vi.stubGlobal("fetch", fetchSpy);
    __testResetTracking();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("announces each call's own keys, so a later change still raises its slot", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const { showSaving } = await import("./save-indicator.js");
    kept.push(patchSettings({ last_merge_method: "model-a" }));
    kept.push(patchSettings({ debug_logs: true }));
    await vi.advanceTimersByTimeAsync(350);
    // Per call rather than per batch: the two keys have separate slots, and the second one is
    // flipped inside the first's debounce window.
    expect(showSaving).toHaveBeenCalledTimes(2);
    expect(showSaving).toHaveBeenNthCalledWith(1, ["last_merge_method"]);
    expect(showSaving).toHaveBeenNthCalledWith(2, ["debug_logs"]);
    await Promise.all(kept);
  });

  it("announces only the keys that survived the no-op filter", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    adoptSettings(settingsPayload({ debug_logs: true }));
    const { showSaving } = await import("./save-indicator.js");
    kept.push(patchSettings({ debug_logs: true, last_merge_method: "model-a" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(showSaving).toHaveBeenCalledExactlyOnceWith(["last_merge_method"]);
    await Promise.all(kept);
  });

  it("reports the outcome against the keys the write carried", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const { showSaved } = await import("./save-indicator.js");
    kept.push(patchSettings({ last_merge_method: "model-a", debug_logs: true }));
    await vi.advanceTimersByTimeAsync(350);
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalled();
    });
    expect(showSaved).toHaveBeenCalledWith(["last_merge_method", "debug_logs"]);
    await Promise.all(kept);
  });
});

describe("loadSettings", () => {
  let fetchSpy: Mock<(url: unknown, init?: RequestInit) => Promise<Response>>;

  beforeEach(() => {
    vi.clearAllMocks();
    fetchSpy = vi.fn(() =>
      Promise.resolve(
        // The COMPLETE payload: loadSettings decodes through the generated decoder, and every field
        // of EffectiveSettings is required, so a sparse body is a response the server cannot
        // produce and the decoder refuses.
        new Response(
          JSON.stringify(
            settingsPayload({ last_merge_method: "model-b", chat_retention_days: 30 }),
          ),
          {
            status: 200,
            headers: { "content-type": "application/json" },
          },
        ),
      ),
    );
    vi.stubGlobal("fetch", fetchSpy);
    __testResetTracking();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("returns the settings the server sent", async () => {
    await expect(loadSettings()).resolves.toEqual(
      settingsPayload({ last_merge_method: "model-b", chat_retention_days: 30 }),
    );
  });
});

/** A settings version, epoch first. */
const v = (revision: number, epoch = 1): { settings_epoch: number; settings_revision: number } => ({
  settings_epoch: epoch,
  settings_revision: revision,
});

/** A complete settings payload at a version. */
const vs = (revision: number, epoch = 1): EffectiveSettings => settingsPayload(v(revision, epoch));

describe("settings reads in flight", () => {
  let answers: ((s: ReturnType<typeof settingsPayload>) => void)[];

  beforeEach(() => {
    answers = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            answers.push((s) => {
              resolve(
                new Response(JSON.stringify(s), {
                  status: 200,
                  headers: { "content-type": "application/json" },
                }),
              );
            });
          }),
      ),
    );
    __testResetTracking();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  async function settle(): Promise<void> {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }

  const at = (revision: number, epoch = 1): ReturnType<typeof settingsPayload> =>
    settingsPayload(v(revision, epoch));

  it("shares a read in flight with a plain load", async () => {
    const first = loadSettings();
    const second = loadSettings();
    await settle();
    expect(answers).toHaveLength(1);
    answers[0]?.(at(3));
    expect((await first)?.settings_revision).toBe(3);
    expect((await second)?.settings_revision).toBe(3);
  });

  it("answers a refresh from a read sent after the newest event, one for every refresh made meanwhile", async () => {
    const first = loadSettings();
    noteSettingsEvent(v(3));
    const refreshes = [refreshSettings(), refreshSettings()];
    await settle();
    expect(answers, "no read starts while one is in flight").toHaveLength(1);

    answers[0]?.(at(3));
    await vi.waitFor(() => {
      expect(answers, "one more read once the first settled").toHaveLength(2);
    });
    await settle();
    expect(answers, "the refreshes share that one read").toHaveLength(2);
    answers[1]?.(at(4));
    expect((await first)?.settings_revision).toBe(3);
    for (const r of refreshes) {
      expect((await r)?.settings_revision).toBe(4);
    }
  });

  it("shares one read among the refreshes after one event", async () => {
    noteSettingsEvent(v(1));
    const refreshes = [refreshSettings(), refreshSettings()];
    await settle();
    expect(answers).toHaveLength(1);
    answers[0]?.(at(1));
    expect((await refreshes[0])?.settings_revision).toBe(1);
    await settle();
    expect(answers, "no second read for the same event").toHaveLength(1);
    expect((await refreshes[1])?.settings_revision).toBe(1);
  });

  it("answers a load a newer event made stale from the read sent after that event", async () => {
    const load = loadSettings();
    noteSettingsEvent(v(2));
    const refresh = refreshSettings();
    await settle();
    answers[0]?.(at(1));
    await vi.waitFor(() => {
      expect(answers).toHaveLength(2);
    });
    answers[1]?.(at(2));
    expect((await load)?.settings_revision).toBe(2);
    expect((await refresh)?.settings_revision).toBe(2);
  });

  it("answers null for a read below the held version when no event came since it was sent", async () => {
    expect(adoptSettings(vs(5))).toBe(true);
    const load = loadSettings();
    await settle();
    answers[0]?.(at(4));
    await expect(load).resolves.toBeNull();
    await settle();
    expect(answers, "no read follows a refusal no event explains").toHaveLength(1);
  });

  it("takes a reset config.json's later epoch, and then refuses the old epoch's settings", async () => {
    noteSettingsEvent(v(5));
    const before = refreshSettings();
    await settle();
    answers[0]?.(at(5));
    expect((await before)?.settings_revision).toBe(5);

    const load = loadSettings();
    // config.json was replaced, so its next write started a later epoch at 1.
    noteSettingsEvent(v(1, 2));
    const refresh = refreshSettings();
    await settle();
    answers[1]?.(at(5));
    await vi.waitFor(() => {
      expect(answers).toHaveLength(3);
    });
    answers[2]?.(at(1, 2));
    expect(await load).toEqual(at(1, 2));
    expect(await refresh).toEqual(at(1, 2));
    expect(adoptSettings(vs(9)), "the old epoch, at any count").toBe(false);
  });

  it("answers newestSettings from the newest read until an event announces a later version", async () => {
    noteSettingsEvent(v(2));
    const read = refreshSettings();
    await settle();
    answers[0]?.(at(2));
    await read;
    await expect(newestSettings()).resolves.toEqual(at(2));
    expect(answers, "no read for settings already held").toHaveLength(1);

    noteSettingsEvent(v(3));
    const newest = newestSettings();
    await settle();
    expect(answers).toHaveLength(2);
    answers[1]?.(at(3));
    await expect(newest).resolves.toEqual(at(3));
  });
});

describe("adoptSettings", () => {
  beforeEach(() => {
    __testResetTracking();
  });

  it("accepts a version at or above the one held, and refuses one below it", () => {
    expect(adoptSettings(vs(2))).toBe(true);
    expect(adoptSettings(vs(2))).toBe(true);
    expect(adoptSettings(vs(1))).toBe(false);
    expect(adoptSettings(vs(3))).toBe(true);
    expect(adoptSettings(vs(2))).toBe(false);
  });

  it("raises the held version on an event and never lowers it on an older one", () => {
    expect(adoptSettings(vs(5))).toBe(true);
    noteSettingsEvent(v(7));
    expect(adoptSettings(vs(6))).toBe(false);
    expect(adoptSettings(vs(7))).toBe(true);
    noteSettingsEvent(v(1));
    expect(adoptSettings(vs(1)), "after an older event").toBe(false);
    expect(adoptSettings(vs(7))).toBe(true);
  });

  it("orders every count of a later epoch above every count of an earlier one", () => {
    expect(adoptSettings(vs(9, 1))).toBe(true);
    expect(adoptSettings(vs(1, 2))).toBe(true);
    expect(adoptSettings(vs(10, 1))).toBe(false);
  });

  it("accepts a payload above the newest event, whenever it was requested", () => {
    noteSettingsEvent(v(2));
    expect(adoptSettings(vs(3))).toBe(true);
  });

  it("orders the server's largest epoch, decoded from the wire, above the one before it", () => {
    // jsonx.MaxSafeInteger bounds internal/settings' stamps: the server never stores or serves a larger field.
    const max = 9007199254740991;
    const wire = (epoch: number): EffectiveSettings =>
      decodeEffectiveSettings(
        JSON.parse(
          JSON.stringify(settingsPayload()).replace(
            '"settings_epoch":0',
            `"settings_epoch":${String(epoch)}`,
          ),
        ),
      );
    expect(adoptSettings({ ...wire(max - 1), settings_revision: 9 })).toBe(true);
    expect(adoptSettings({ ...wire(max), settings_revision: 1 })).toBe(true);
    expect(adoptSettings({ ...wire(max - 1), settings_revision: 9 })).toBe(false);
  });
});

describe("patchSettings answer", () => {
  let answer: EffectiveSettings;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    answer = settingsPayload();
    vi.stubGlobal(
      "fetch",
      vi.fn(() => Promise.resolve(Response.json(answer))),
    );
    __testResetTracking();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  async function patched(): Promise<unknown> {
    const p = patchSettings({ theme: "dark" });
    await vi.advanceTimersByTimeAsync(350);
    return p;
  }

  it("resolves with the committed settings, and holds their version", async () => {
    answer = settingsPayload({ ...v(4), theme: "dark" });
    await expect(patched()).resolves.toEqual({ outcome: "committed", settings: answer });
    expect(adoptSettings(vs(3))).toBe(false);
  });

  it("resolves unchanged, sending nothing, when the settings already hold the patch", async () => {
    adoptSettings(settingsPayload({ ...v(4), theme: "dark" }));
    await expect(patched()).resolves.toEqual({ outcome: "unchanged" });
    expect(fetch).not.toHaveBeenCalled();
  });

  it("resolves superseded, still reporting Saved, when the page holds newer settings", async () => {
    const { showSaved } = await import("./save-indicator.js");
    noteSettingsEvent(v(5));
    answer = settingsPayload({ ...v(4), theme: "dark" });
    await expect(patched()).resolves.toEqual({ outcome: "superseded" });
    expect(showSaved).toHaveBeenCalledWith(["theme"]);
    expect(adoptSettings(vs(5)), "the held version is unchanged").toBe(true);
  });

  it("fails a write whose answer is not the committed settings", async () => {
    const { showError } = await import("./save-indicator.js");
    vi.stubGlobal(
      "fetch",
      vi.fn(() => Promise.resolve(Response.json({ theme: "dark" }))),
    );
    await expect(patched()).resolves.toEqual({ outcome: "failed" });
    expect(showError).toHaveBeenCalledWith(["theme"]);
  });
});

// The indicator belongs to the NEWEST write of each key.

describe("patchSettings generation guard", () => {
  let fetchSpy: Mock<(url: unknown, init?: RequestInit) => Promise<Response>>;
  let pending: ((r: Response) => void)[];

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    pending = [];
    fetchSpy = vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          pending.push(resolve);
        }),
    );
    vi.stubGlobal("fetch", fetchSpy);
    __testResetTracking();
  });

  afterEach(async () => {
    // Drain: an unresolved response holds the action's scope chain, and the chain is module state
    // that would stall the next test in this file. A queued dispatch reaches the network as its
    // predecessor answers, so this walks the list as it grows.
    for (const resolve of pending) {
      resolve(Response.json(settingsPayload()));
      await vi.advanceTimersByTimeAsync(0);
    }
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  /** Send two writes: the first is on the wire, the second is queued behind it and has already
   *  claimed the newer generation. */
  async function firstOnTheWireSecondQueued(): Promise<unknown[]> {
    const writes: unknown[] = [];
    writes.push(patchSettings({ last_merge_method: "first" }));
    await vi.advanceTimersByTimeAsync(350);
    writes.push(patchSettings({ last_merge_method: "second" }));
    await vi.advanceTimersByTimeAsync(350);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    return writes;
  }

  it("does not report Saved for a response a newer write has overtaken", async () => {
    const { showSaved } = await import("./save-indicator.js");
    const writes = await firstOnTheWireSecondQueued();

    // The queued write reaches the network only as its predecessor answers, and a real browser
    // settles a response body over a stream rather than in a microtask, so both halves wait for the
    // observable event instead of a fixed tick count.
    pending[0]?.(Response.json(settingsPayload()));
    await vi.waitFor(() => {
      expect(pending).toHaveLength(2);
    });
    expect(showSaved).not.toHaveBeenCalled();

    // The newest write owns the indicator, and it still gets to say so.
    pending[1]?.(Response.json(settingsPayload()));
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalledTimes(1);
    });
    await Promise.all(writes);
  });

  it("does not report a failure a newer write has overtaken", async () => {
    const { showError } = await import("./save-indicator.js");
    const writes = await firstOnTheWireSecondQueued();

    // Same two-phase wait as the Saved case above.
    pending[0]?.(new Response("nope", { status: 500 }));
    await vi.waitFor(() => {
      expect(pending).toHaveLength(2);
    });
    expect(showError).not.toHaveBeenCalled();

    pending[1]?.(new Response("nope", { status: 500 }));
    await vi.waitFor(() => {
      expect(showError).toHaveBeenCalledTimes(1);
    });
    await Promise.all(writes);
  });

  it("puts a switch toggled twice behind a write that landed back to what that write set", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = true;
    kept.push(patchSettings({ debug_logs: true }, { el: box, key: "debug_logs", on: true }));
    await vi.advanceTimersByTimeAsync(350);
    box.checked = false;
    kept.push(patchSettings({ debug_logs: false }, { el: box, key: "debug_logs", on: true }));
    box.checked = true;
    kept.push(patchSettings({ debug_logs: true }, { el: box, key: "debug_logs", on: true }));
    await vi.advanceTimersByTimeAsync(350);

    pending[0]?.(Response.json(settingsPayload({ debug_logs: true })));
    await vi.waitFor(() => {
      expect(pending).toHaveLength(2);
    });
    const { showError } = await import("./save-indicator.js");
    pending[1]?.(new Response("nope", { status: 500 }));
    await vi.waitFor(() => {
      expect(showError).toHaveBeenCalled();
    });
    expect(box.checked, "the first write's value is what the server holds").toBe(true);
    await Promise.all(kept);
  });

  it("puts a switch back to the server's value when it and an older write both fail", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = true;
    kept.push(patchSettings({ debug_logs: true }, { el: box, key: "debug_logs", on: true }));
    await vi.advanceTimersByTimeAsync(350);
    box.checked = false;
    kept.push(patchSettings({ debug_logs: false }, { el: box, key: "debug_logs", on: true }));
    box.checked = true;
    kept.push(patchSettings({ debug_logs: true }, { el: box, key: "debug_logs", on: true }));
    await vi.advanceTimersByTimeAsync(350);

    pending[0]?.(new Response("nope", { status: 500 }));
    await vi.waitFor(() => {
      expect(pending).toHaveLength(2);
    });
    expect(box.checked, "the later write still owns the switch").toBe(true);
    pending[1]?.(new Response("nope", { status: 500 }));
    await vi.waitFor(() => {
      expect(box.checked).toBe(false);
    });
    await Promise.all(kept);
  });

  it("still reports the keys the newer write did not carry", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const { showSaved } = await import("./save-indicator.js");
    // The first write carries two settings; the second re-writes only one of them, so the other has
    // nothing left to answer it and must report now.
    kept.push(patchSettings({ last_merge_method: "first", debug_logs: true }));
    await vi.advanceTimersByTimeAsync(350);
    kept.push(patchSettings({ last_merge_method: "second" }));
    await vi.advanceTimersByTimeAsync(350);

    pending[0]?.(Response.json(settingsPayload()));
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalled();
    });
    expect(showSaved).toHaveBeenCalledExactlyOnceWith(["debug_logs"]);
    await vi.advanceTimersByTimeAsync(350);
    for (const answer of pending.slice(1)) {
      answer(Response.json(settingsPayload()));
    }
    await Promise.all(kept);
  });
});

describe("shownSettingsSignal", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("fetch", vi.fn(committed));
    __testResetTracking();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("carries the settings as shown through an adopt and an unsent click", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    expect(shownSettingsSignal.value).toBeNull();
    adoptSettings(settingsPayload({ model_fallback_enabled: true }));
    expect(shownSettingsSignal.value?.model_fallback_enabled).toBe(true);
    kept.push(patchSettings({ model_fallback_enabled: false }));
    expect(shownSettingsSignal.value?.model_fallback_enabled).toBe(false);
    expect(shownSettingsSignal.value).toEqual(settingsAsShown());
    await vi.advanceTimersByTimeAsync(350);
    await Promise.all(kept);
  });
});

describe("showFallbackAnswer", () => {
  let answers: ((s: ReturnType<typeof settingsPayload>) => void)[];

  beforeEach(() => {
    answers = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            answers.push((s) => {
              resolve(Response.json(s));
            });
          }),
      ),
    );
    __testResetTracking();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  const row = (
    configured: string,
    model = "model-a",
  ): EffectiveSettings["model_fallbacks"][number] => ({
    model,
    configured,
    vendor_default: "",
    read_only_reason: "",
  });
  const at = (revision: number, ...rows: EffectiveSettings["model_fallbacks"]): EffectiveSettings =>
    settingsPayload({ ...v(revision), model_fallbacks: rows });
  const shownTarget = (model = "model-a"): string | undefined =>
    shownSettingsSignal.value?.model_fallbacks.find((f) => f.model === model)?.configured;

  it("shows the answer through the announce until a read sent after it is adopted", async () => {
    adoptSettings(at(1, row("model-b"), row("model-c", "model-z")));
    const before = loadSettings();
    showFallbackAnswer(row("model-c"));
    expect(shownTarget()).toBe("model-c");
    expect(shownTarget("model-z"), "other models keep their rows").toBe("model-c");
    expect(shownSettingsSignal.value).toEqual(settingsAsShown());

    noteSettingsEvent(v(2));
    expect(shownTarget(), "the announce step shows the answer").toBe("model-c");

    await vi.waitFor(() => {
      expect(answers).toHaveLength(1);
    });
    answers[0]?.(at(2, row("model-b")));
    await before;
    expect(shownTarget(), "a read sent before the answer does not end it").toBe("model-c");

    const after = refreshSettings();
    await vi.waitFor(() => {
      expect(answers).toHaveLength(2);
    });
    // Another device wrote model-b back before this read: the server's row is shown.
    answers[1]?.(at(2, row("model-b")));
    await after;
    expect(shownTarget()).toBe("model-b");
  });

  it("sends a read after the answer when the announce read went out before it", async () => {
    adoptSettings(at(1, row("model-b")));
    noteSettingsEvent(v(2));
    const announce = refreshSettings();
    await vi.waitFor(() => {
      expect(answers).toHaveLength(1);
    });
    showFallbackAnswer(row("model-c"));
    // Another device wrote model-d between this write and the announce read's serve.
    answers[0]?.(at(2, row("model-d")));
    await announce;
    expect(shownTarget(), "a read sent before the answer does not end it").toBe("model-c");
    await vi.waitFor(() => {
      expect(answers, "a read sent after the answer").toHaveLength(2);
    });
    answers[1]?.(at(2, row("model-d")));
    await vi.waitFor(() => {
      expect(shownTarget()).toBe("model-d");
    });
  });

  it("keeps the answer when the read sent after it is older than a later event", async () => {
    adoptSettings(at(1, row("model-b")));
    showFallbackAnswer(row("model-c"));
    const read = refreshSettings();
    await vi.waitFor(() => {
      expect(answers).toHaveLength(1);
    });
    noteSettingsEvent(v(3));
    answers[0]?.(at(2, row("model-b")));
    await vi.waitFor(() => {
      expect(answers, "the read sent after the event").toHaveLength(2);
    });
    expect(shownTarget(), "a refused read does not end it").toBe("model-c");
    answers[1]?.(at(3, row("model-c")));
    await read;
    expect(shownTarget()).toBe("model-c");
  });

  it("adds the answer for a model the adopted settings state no row for", async () => {
    adoptSettings(at(1));
    showFallbackAnswer(row("model-c"));
    const read = loadSettings();
    expect(shownTarget()).toBe("model-c");
    await vi.waitFor(() => {
      expect(answers).toHaveLength(1);
    });
    answers[0]?.(at(1));
    await read;
  });
});
