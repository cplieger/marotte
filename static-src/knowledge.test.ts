// api-client, persist, the knowledge actions, confirm, toast and bus are mocked to control payloads and assert the DOM.

import { vi, describe, it, expect, beforeEach, afterEach } from "vitest";

vi.mock("./toast.js", () => ({ showToast: vi.fn() }));
vi.mock("./confirm.js", () => ({ confirm: vi.fn() }));
vi.mock("./icons.js", () => ({
  ICON_CLOSE_UI: "<svg data-close></svg>",
  ICON_PLUS_UI: "<svg data-plus></svg>",
  ICON_TRASH_UI: "<svg data-trash></svg>",
  ICON_REFRESH: "<svg data-refresh></svg>",
}));
vi.mock("./bus.js", () => ({
  onSSE: vi.fn(() => () => undefined),
  onBus: vi.fn(() => () => undefined),
  BUS_ENGINE_READY: "engine:ready",
}));
vi.mock("./actions/index.js", () => ({
  bindLoadingState: vi.fn(() => () => undefined),
  registerCleanup: vi.fn(),
}));
vi.mock("./actions/knowledge.js", () => ({
  addKnowledge: { dispatch: vi.fn() },
  removeKnowledge: { dispatch: vi.fn() },
  reindexKnowledge: { dispatch: vi.fn() },
  cancelKnowledgeIndexing: { dispatch: vi.fn() },
  clearKnowledge: { dispatch: vi.fn() },
}));
vi.mock("./api-client.js", () => ({
  apiGetTyped: vi.fn(),
  CancellableSlot: class {
    start(): AbortSignal {
      return new AbortController().signal;
    }
    abort(): void {
      /* noop */
    }
  },
  // Present-but-inert for real-ESM linking; no case calls them.
  apiGet: vi.fn(),
}));
vi.mock("./dom.js", () => ({
  byId: (id: string) => document.getElementById(id),
  maybeEl: (id: string) => document.getElementById(id),
}));
const settingsAnswer = vi.hoisted(() => ({ value: null as unknown }));
vi.mock("./persist.js", () => ({ loadSettings: () => Promise.resolve(settingsAnswer.value) }));

import { apiGetTyped } from "./api-client.js";
import { onBus, onSSE } from "./bus.js";
import { confirm as confirmDialog } from "./confirm.js";
import { showToast } from "./toast.js";
import {
  addKnowledge,
  cancelKnowledgeIndexing,
  clearKnowledge,
  reindexKnowledge,
  removeKnowledge,
} from "./actions/knowledge.js";
import { initKnowledge, loadKnowledge } from "./knowledge.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { fill } from "./__test-helpers__/add-forms.js";

const mockGet = vi.mocked(apiGetTyped);
const mockConfirm = vi.mocked(confirmDialog);
const mockAdd = vi.mocked(addKnowledge.dispatch);
const mockRemove = vi.mocked(removeKnowledge.dispatch);
const mockReindex = vi.mocked(reindexKnowledge.dispatch);
const mockCancel = vi.mocked(cancelKnowledgeIndexing.dispatch);
const mockClear = vi.mocked(clearKnowledge.dispatch);
/** The engine-ready listener, registered once at import, before any case clears the mocks. */
const engineReady = vi.mocked(onBus).mock.calls.find((c) => c[0] === "engine:ready")?.[1] as
  (() => void) | undefined;

/** Flushes the fetch().then(render) and refreshHint chains without advancing the 1500ms poll timer. */
async function flush(): Promise<void> {
  await vi.advanceTimersByTimeAsync(0);
}

function seedDom(): void {
  document.body.innerHTML = `
    <div id="knowledge-section">
      <button id="knowledge-add-btn"></button>
      <button id="knowledge-clear-btn" class="hidden"></button>
      <p id="knowledge-hint" hidden></p>
      <div id="knowledge-list"><div class="list-empty">No knowledge bases yet.</div></div>
    </div>`;
}

const list = (): HTMLElement => document.getElementById("knowledge-list") as HTMLElement;

const hint = (): HTMLElement => document.getElementById("knowledge-hint") as HTMLElement;

/** The list GET and the shared settings read; `settings` null models a failed or superseded read. */
function routeGets(listAnswer: unknown, settings: unknown): void {
  mockGet.mockResolvedValue(listAnswer);
  settingsAnswer.value = settings;
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  seedDom();
  // Knowledge enabled by default; tests override the list payload.
  routeGets({ contexts: [] }, settingsPayload());
});

afterEach(() => {
  // Discards any pending poll timer.
  vi.useRealTimers();
});

describe("initKnowledge", () => {
  it("sets the add icon and builds the inline form", () => {
    initKnowledge();
    expect(document.getElementById("knowledge-add-btn")?.innerHTML).toContain("data-plus");
    expect(document.getElementById("knowledge-add-form")).not.toBeNull();
  });

  // knowledge_indexing names a per-agent store this list cannot read.
  it("subscribes to knowledge_changed alone", () => {
    initKnowledge();
    expect(vi.mocked(onSSE).mock.calls.map((c) => c[0])).toEqual(["knowledge_changed"]);
  });

  // knowledge_changed follows a change kiro-cli applied, late or from another device.
  it("refetches the list on knowledge_changed", async () => {
    initKnowledge();
    mockGet.mockResolvedValue({ contexts: [{ name: "landed", id: "a", item_count: 2 }] });
    const handler = vi.mocked(onSSE).mock.calls.find((c) => c[0] === "knowledge_changed")?.[1];
    (handler as ((chatID: string) => void) | undefined)?.("");
    await flush();
    expect(list().textContent).toContain("landed");
  });

  // A read the server refused while no engine was ready is asked again when the engine is back.
  it("re-asks a list whose read failed when the engine is back, and not one that answered", async () => {
    expect(engineReady, "the section's read listens for the engine's return").toBeDefined();
    initKnowledge();
    mockGet.mockResolvedValue(null);
    loadKnowledge();
    await flush();
    expect(list().textContent).toContain("Could not load knowledge bases");
    mockGet.mockClear();
    mockGet.mockResolvedValue({ contexts: [{ name: "back", id: "a", item_count: 1 }] });

    engineReady?.();
    await flush();
    expect(list().textContent).toContain("back");

    mockGet.mockClear();
    engineReady?.();
    await flush();
    expect(mockGet, "a list that answered").not.toHaveBeenCalled();
  });

  it("re-asks a refused list only once the section is on screen", async () => {
    initKnowledge();
    mockGet.mockResolvedValue(null);
    loadKnowledge();
    await flush();
    const section = document.getElementById("knowledge-section") as HTMLElement;
    section.style.display = "none";
    mockGet.mockClear();
    mockGet.mockResolvedValue({ contexts: [{ name: "back", id: "a", item_count: 1 }] });

    engineReady?.();
    await flush();
    expect(mockGet, "a section off screen reads on its next open").not.toHaveBeenCalled();

    section.style.display = "";
    engineReady?.();
    await flush();
    expect(mockGet, "the same section on screen").toHaveBeenCalledTimes(1);
  });

  it.each([
    { order: "a refused read", first: null, readies: 1 },
    { order: "an answering read", first: { contexts: [] }, readies: 1 },
    { order: "a refused read, twice", first: null, readies: 2 },
  ])("reads once more after $order the engine came back during", async ({ first, readies }) => {
    initKnowledge();
    let release = (): void => undefined;
    mockGet.mockImplementationOnce(
      () =>
        new Promise((r) => {
          release = () => {
            r(first);
          };
        }),
    );
    loadKnowledge();
    for (let i = 0; i < readies; i++) {
      engineReady?.();
    }
    await flush();
    expect(mockGet, "no second read beside the one out").toHaveBeenCalledTimes(1);
    mockGet.mockResolvedValue({ contexts: [{ name: "back", id: "a", item_count: 1 }] });
    release();
    await flush();
    expect(mockGet, "one more read after it").toHaveBeenCalledTimes(2);
    expect(list().textContent).toContain("back");
  });

  it("toggles the add form open on + click", () => {
    initKnowledge();
    const form = document.getElementById("knowledge-add-form") as HTMLFormElement;
    expect(form.hidden).toBe(true);
    (document.getElementById("knowledge-add-btn") as HTMLButtonElement).click();
    expect(form.hidden).toBe(false);
  });
});

describe("loadKnowledge render", () => {
  it("renders a context row with item count + path", async () => {
    mockGet.mockResolvedValue({
      contexts: [{ name: "docs", id: "abc12345", item_count: 7, path: "internal/api" }],
    });
    loadKnowledge();
    await flush();
    expect(list().textContent).toContain("docs");
    expect(list().textContent).toContain("7 items");
    expect(list().textContent).toContain("internal/api");
  });

  it("renders an indexing row with a progress bar + percentage", async () => {
    mockGet.mockResolvedValue({
      contexts: [{ name: "big", id: "op1", item_count: 0, items_display: "42%", indexing: true }],
    });
    loadKnowledge();
    await flush();
    expect(list().textContent).toContain("Indexing… 42%");
    // A native <progress>; `position` because value with `max` decides what is drawn.
    const bar = list().querySelector<HTMLProgressElement>("progress.knowledge-bar");
    expect(bar).not.toBeNull();
    expect(bar?.max).toBe(100);
    expect(bar?.value).toBe(42);
    expect(bar?.position).toBeCloseTo(0.42, 5);
    // Native <progress> reports its value, so a name is all it needs.
    expect(bar?.getAttribute("aria-label")).toBe("Indexing");
  });

  // A valueless <progress> renders an animated indeterminate bar, which beside "Cancelled" claims stopped work; no bar.
  for (const display of ["Cancelled", "Failed", undefined]) {
    it(`renders no bar at all while indexing reports ${display ?? "nothing"}`, async () => {
      mockGet.mockResolvedValue({
        contexts: [
          { name: "big", id: "op1", item_count: 0, items_display: display, indexing: true },
        ],
      });
      loadKnowledge();
      await flush();
      expect(list().querySelector("progress")).toBeNull();
      // The text still says what happened.
      expect(list().textContent).toContain(display === undefined ? "Indexing…" : display);
    });
  }

  it("merges duplicate names during an add, preferring the indexing entry", async () => {
    mockGet.mockResolvedValue({
      contexts: [
        { name: "docs", id: "ctx", item_count: 0, description: "…(indexing...)" },
        { name: "docs", id: "op", item_count: 0, items_display: "12%", indexing: true },
      ],
    });
    loadKnowledge();
    await flush();
    expect(list().querySelectorAll(".knowledge-row").length).toBe(1);
    expect(list().textContent).toContain("Indexing… 12%");
  });

  it("shows the empty state for no bases", async () => {
    mockGet.mockResolvedValue({ contexts: [] });
    loadKnowledge();
    await flush();
    expect(list().textContent).toContain("No knowledge bases yet.");
  });

  it("keeps the rows with their time when a read fails, and Try again reads anew", async () => {
    mockGet.mockResolvedValue({ contexts: [{ name: "kept", id: "a", item_count: 1 }] });
    loadKnowledge();
    await flush();
    mockGet.mockResolvedValue(null);
    loadKnowledge();
    loadKnowledge();
    await flush();
    expect(list().textContent).toContain("kept");
    expect(list().querySelectorAll(".read-failed")).toHaveLength(1);
    expect(list().textContent).toMatch(/As of .+\. Could not load knowledge bases again\./);

    mockGet.mockResolvedValue({ contexts: [{ name: "newer", id: "b", item_count: 1 }] });
    list().querySelector<HTMLButtonElement>(".read-failed button")?.click();
    await flush();
    expect(list().textContent).toContain("newer");
    expect(list().textContent).not.toContain("kept");
    expect(list().querySelector(".read-failed")).toBeNull();
  });

  it("shows the enable hint when knowledge_enabled is off", async () => {
    routeGets({ contexts: [] }, settingsPayload({ knowledge_enabled: false }));
    loadKnowledge();
    await flush();
    expect(hint().hidden).toBe(false);
  });

  it("keeps the enable hint hidden when knowledge_enabled is on", async () => {
    routeGets({ contexts: [] }, settingsPayload({ knowledge_enabled: true }));
    hint().hidden = false;
    loadKnowledge();
    await flush();
    expect(hint().hidden).toBe(true);
  });

  // A null answer is a failure, not "knowledge is off", so the hint keeps its state.
  it("leaves a visible hint visible when the settings read answers null", async () => {
    routeGets({ contexts: [] }, null);
    hint().hidden = false;
    loadKnowledge();
    await flush();
    expect(hint().hidden).toBe(false);
  });

  it("leaves a hidden hint hidden when the settings read answers null", async () => {
    routeGets({ contexts: [] }, null);
    hint().hidden = true;
    loadKnowledge();
    await flush();
    expect(hint().hidden).toBe(true);
  });
});

describe("add flow", () => {
  /** Only `.outcome` is read: `error: false` keeps the failure off the toasts and the outcome carries the message. */
  function addAnswers(outcome: {
    status: string;
    value?: unknown;
    error?: { message: string; code?: string };
  }) {
    mockAdd.mockReturnValue(
      Object.assign(
        Promise.resolve(outcome.status === "success" ? (outcome.value ?? null) : null),
        {
          abort: () => undefined,
          outcome: Promise.resolve(outcome),
        },
      ) as never,
    );
  }

  function submit(path: string): void {
    fill(document.getElementById("knowledge-add-path") as HTMLInputElement, path);
    (document.getElementById("knowledge-add-form") as HTMLFormElement).dispatchEvent(
      new Event("submit", { cancelable: true }),
    );
  }

  function errorText(): string {
    return document.getElementById("knowledge-add-error")?.textContent ?? "";
  }

  it("dispatches knowledge.add with the entered path and refetches", async () => {
    initKnowledge();
    addAnswers({ status: "success", value: { message: "Indexing 'docs' in background" } });
    mockGet.mockResolvedValue({ contexts: [] });

    submit("docs");
    await flush();

    expect(mockAdd).toHaveBeenCalledWith({ path: "docs", name: "" });
    expect(vi.mocked(showToast)).toHaveBeenCalled();
    expect((document.getElementById("knowledge-add-form") as HTMLFormElement).hidden).toBe(true);
  });

  // `error: false`, so nothing else reports this failure.
  it("writes the server's own message beside the field when the add fails", async () => {
    initKnowledge();
    addAnswers({ status: "error", error: { message: "path does not exist: bad/path" } });
    (document.getElementById("knowledge-add-form") as HTMLFormElement).hidden = false;

    submit("bad/path");
    await flush();

    expect(errorText()).toBe("path does not exist: bad/path");
    expect(vi.mocked(showToast)).not.toHaveBeenCalled();
    expect((document.getElementById("knowledge-add-form") as HTMLFormElement).hidden).toBe(false);
  });

  // The server's 504 still_applying, and the browser's own timeout: the add may still land.
  it.each(["still_applying", "timeout"])(
    "says the add is still running when it answers %s",
    async (code) => {
      initKnowledge();
      addAnswers({ status: "error", error: { message: "kiro-cli has not answered yet", code } });
      (document.getElementById("knowledge-add-form") as HTMLFormElement).hidden = false;

      submit("docs");
      await flush();

      expect(errorText()).toBe('Still adding "docs"; the list updates when it lands');
      expect((document.getElementById("knowledge-add-form") as HTMLFormElement).hidden).toBe(false);
    },
  );

  it("clears a previous failure when the next attempt succeeds", async () => {
    initKnowledge();
    addAnswers({ status: "error", error: { message: "path does not exist: bad/path" } });
    (document.getElementById("knowledge-add-form") as HTMLFormElement).hidden = false;
    submit("bad/path");
    await flush();
    expect(errorText()).not.toBe("");

    addAnswers({ status: "success", value: {} });
    mockGet.mockResolvedValue({ contexts: [] });
    submit("docs");
    await flush();

    expect(errorText()).toBe("");
  });
});

describe("remove flow", () => {
  async function renderOneRow(): Promise<void> {
    mockGet.mockResolvedValue({ contexts: [{ name: "docs", id: "a", item_count: 3 }] });
    loadKnowledge();
    await flush();
  }

  it("dispatches knowledge.remove after a confirmed destructive prompt", async () => {
    await renderOneRow();
    mockConfirm.mockResolvedValue(true);
    (list().querySelector(".knowledge-remove") as HTMLButtonElement).click();
    await flush();
    expect(mockConfirm).toHaveBeenCalledWith(
      expect.objectContaining({ confirmLabel: "Remove", variant: "destructive" }),
    );
    expect(mockRemove).toHaveBeenCalledWith({ name: "docs" }, expect.any(Object));
  });

  it("does not remove when the confirm is cancelled", async () => {
    await renderOneRow();
    mockConfirm.mockResolvedValue(false);
    (list().querySelector(".knowledge-remove") as HTMLButtonElement).click();
    await flush();
    expect(mockRemove).not.toHaveBeenCalled();
  });
});

describe("reindex flow", () => {
  async function renderSettledRow(): Promise<void> {
    mockGet.mockResolvedValue({
      contexts: [{ name: "docs", id: "a", item_count: 3, path: "internal/api" }],
    });
    loadKnowledge();
    await flush();
  }

  const control = (): HTMLButtonElement =>
    list().querySelector(".knowledge-reindex") as HTMLButtonElement;

  it("dispatches knowledge.reindex for the row's own name, and confirms nothing", async () => {
    await renderSettledRow();
    control().click();
    await flush();
    // Not destructive: only the index is rebuilt.
    expect(mockConfirm).not.toHaveBeenCalled();
    expect(mockReindex).toHaveBeenCalledWith({ name: "docs" }, expect.any(Object));
  });

  // The row's signature does not move when a re-index starts, so the refetch turns it into an indexing row.
  it("says so and refetches on success", async () => {
    await renderSettledRow();
    const before = mockGet.mock.calls.length;
    control().click();
    await flush();

    const opts = mockReindex.mock.calls[0]?.[1] as { onSuccess: () => void } | undefined;
    opts?.onSuccess();
    await flush();

    expect(vi.mocked(showToast)).toHaveBeenCalledWith(
      expect.stringContaining('Re-indexing "docs"'),
      "success",
    );
    expect(mockGet.mock.calls.length).toBeGreaterThan(before);
  });

  // A base already indexing shows progress, and the server refuses a name no settled base holds.
  it("offers Cancel and hides Re-index while the base is still indexing", async () => {
    mockGet.mockResolvedValue({
      contexts: [
        {
          name: "docs",
          id: "a",
          path: "/w/docs",
          item_count: 0,
          items_display: "12%",
          indexing: true,
        },
      ],
    });
    loadKnowledge();
    await flush();
    expect(list().querySelector(".knowledge-reindex")).toBeNull();
    expect(list().querySelector(".knowledge-cancel")).not.toBeNull();
  });

  it("offers no Re-index on a text entry, which has no source path", async () => {
    mockGet.mockResolvedValue({ contexts: [{ name: "note", id: "t", item_count: 1 }] });
    loadKnowledge();
    await flush();
    expect(list().querySelector(".knowledge-reindex")).toBeNull();
    expect(list().querySelector(".knowledge-remove")).not.toBeNull();
  });

  it("offers Re-index when a folder shares its name with a text entry listed first", async () => {
    mockGet.mockResolvedValue({
      contexts: [
        { name: "docs", id: "t", item_count: 1 },
        { name: "docs", id: "a", item_count: 3, path: "/w/docs" },
      ],
    });
    loadKnowledge();
    await flush();
    expect(list().querySelector(".knowledge-meta")?.textContent).toBe("3 items · /w/docs");
    expect(list().querySelector(".knowledge-reindex")).not.toBeNull();
  });
});

// The poll's stall budget: slow is not wedged.

describe("indexing poll", () => {
  function indexing(items: number) {
    return { contexts: [{ name: "big", id: "1", item_count: items, indexing: true }] };
  }

  it("keeps polling while progress advances past the old 5-minute ceiling", async () => {
    vi.useFakeTimers();
    try {
      let items = 0;
      mockGet.mockImplementation(() => {
        items += 10;
        return Promise.resolve(indexing(items));
      });
      loadKnowledge();
      await flush();

      // 240 ticks, every one advancing, so every one is followed by another: 200 is the old ceiling.
      for (let i = 0; i < 240; i++) {
        await vi.advanceTimersByTimeAsync(1500);
        await flush();
      }
      expect(mockGet.mock.calls.length).toBeGreaterThan(220);
    } finally {
      vi.useRealTimers();
    }
    // 240 real fetch-shaped turns do not fit the 5s default.
  }, 30_000);

  it("gives up once progress stalls", async () => {
    vi.useFakeTimers();
    try {
      // Same item_count every time: running but not moving.
      mockGet.mockImplementation(() => Promise.resolve(indexing(42)));
      loadKnowledge();
      await flush();

      for (let i = 0; i < 80; i++) {
        await vi.advanceTimersByTimeAsync(1500);
        await flush();
      }
      // Bounded below the tick count, so a wedged index stops polling.
      expect(mockGet.mock.calls.length).toBeLessThan(60);
    } finally {
      vi.useRealTimers();
    }
  });

  // Nothing will move the last `Indexing… 42%`, so the row says it gave up and names the recovery (re-activating the tab).
  it("says so on the row when it abandons a stalled index", async () => {
    vi.useFakeTimers();
    try {
      mockGet.mockImplementation(() => Promise.resolve(indexing(42)));
      loadKnowledge();
      await flush();
      for (let i = 0; i < 40; i++) {
        await vi.advanceTimersByTimeAsync(1500);
        await flush();
      }

      const text = list().querySelector(".knowledge-progress-text")?.textContent ?? "";
      expect(text).toContain("stalled");
      expect(text).toContain("Reopen this tab");
      // No bar: a value nothing will advance is worse than none.
      expect(list().querySelector(".knowledge-bar")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  // A base name is free text, so a "|"-joined stall signature can collapse two progress states and abandon a healthy
  // index.
  it("keeps polling across two states the old '|'-joined progress signature collapsed", async () => {
    /** A template-literal "|" join, the collision-prone shape. */
    function oldProgressSig(ctxs: readonly { name: string; item_count: number }[]): string {
      return ctxs
        .map((c) => `${c.name}:${String(c.item_count)}:`)
        .sort((a, b) => a.localeCompare(b))
        .join("|");
    }
    const two = [
      { name: "docs", id: "1", item_count: 1, indexing: true },
      { name: "refs", id: "2", item_count: 2, indexing: true },
    ];
    const one = [{ name: "docs:1:|refs", id: "3", item_count: 2, indexing: true }];
    // Precondition: the "|" join really collapses these.
    expect(oldProgressSig(two)).toBe(oldProgressSig(one));

    vi.useFakeTimers();
    try {
      let tick = 0;
      mockGet.mockImplementation(() => {
        tick += 1;
        return Promise.resolve({ contexts: tick % 2 === 0 ? [...one] : [...two] });
      });
      loadKnowledge();
      await flush();
      for (let i = 0; i < 70; i++) {
        await vi.advanceTimersByTimeAsync(1500);
        await flush();
      }
      // Under the "|" join every tick reads as a stall.
      expect(mockGet.mock.calls.length).toBeGreaterThan(60);
    } finally {
      vi.useRealTimers();
    }
  });

  it("stops polling when nothing is indexing", async () => {
    vi.useFakeTimers();
    try {
      mockGet.mockResolvedValue({ contexts: [{ name: "done", id: "1", item_count: 9 }] });
      loadKnowledge();
      await flush();
      const after = mockGet.mock.calls.length;
      await vi.advanceTimersByTimeAsync(1500 * 5);
      await flush();
      expect(mockGet.mock.calls.length).toBe(after);
    } finally {
      vi.useRealTimers();
    }
  });
});

// The signature gates only a row's rebuild (identity is `kb:${name}`), so a collision leaves a stale row.
// `items_display` and `path` are adjacent free-form fields.

describe("loadKnowledge row signature", () => {
  /** A template-literal "|" join, the collision-prone shape. */
  function oldSig(c: {
    indexing?: boolean;
    item_count: number;
    items_display?: string;
    path?: string;
  }): string {
    return `${c.indexing === true ? "1" : "0"}|${String(c.item_count)}|${c.items_display ?? ""}|${c.path ?? ""}`;
  }

  async function sigFor(items_display: string, path: string): Promise<string> {
    mockGet.mockResolvedValue({
      contexts: [{ name: "kb", id: "i", item_count: 3, items_display, path }],
    });
    loadKnowledge();
    await flush();
    return list().querySelector(".knowledge-row")?.getAttribute("data-sig") ?? "";
  }

  it("distinguishes two states the old '|'-joined signature collapsed", async () => {
    // Free-form and adjacent, so a "|" in items_display could impersonate the boundary.
    const a = { item_count: 3, items_display: "42%|eta", path: "docs" };
    const b = { item_count: 3, items_display: "42%", path: "eta|docs" };
    // Precondition: the "|" join really collapses these.
    expect(oldSig(a)).toBe(oldSig(b));

    // Same row key for both loads, so data-sig changes only with the signature.
    const sigA = await sigFor(a.items_display, a.path);
    const sigB = await sigFor(b.items_display, b.path);
    expect(sigA).not.toBe(sigB);
  });

  it("emits verbatim components for ordinary input", async () => {
    // A settled row renders count and path only, so those are the whole signature.
    expect(await sigFor("42%", "internal/api")).toBe("0:3:internal/api");
  });

  it("escapes a reserved character instead of emitting a bare separator", async () => {
    expect(await sigFor("", "a:b")).toBe("0:3:a\\:b");
  });
});

describe("stop indexing", () => {
  function indexingAt(display: string, items = 0) {
    return {
      contexts: [
        { name: "big", id: "op1", item_count: items, items_display: display, indexing: true },
      ],
    };
  }

  const stop = (): HTMLButtonElement | null =>
    list().querySelector<HTMLButtonElement>(".knowledge-cancel");

  it("offers Stop on an indexing row only", async () => {
    mockGet.mockResolvedValue({
      contexts: [
        { name: "big", id: "op1", item_count: 0, items_display: "5%", indexing: true },
        { name: "docs", id: "a", item_count: 3 },
      ],
    });
    loadKnowledge();
    await flush();
    expect(list().querySelectorAll(".knowledge-cancel").length).toBe(1);
    expect(stop()?.getAttribute("aria-label")).toBe("Stop indexing knowledge base big");
  });

  it("posts the cancel for the row's name, confirms nothing, and refetches", async () => {
    mockGet.mockResolvedValue(indexingAt("5%"));
    mockCancel.mockReturnValue(
      Object.assign(Promise.resolve(null), {
        abort: () => undefined,
        outcome: Promise.resolve({ status: "error", error: { message: "gone" } }),
      }) as never,
    );
    loadKnowledge();
    await flush();
    const before = mockGet.mock.calls.length;
    stop()?.click();
    await flush();
    expect(mockConfirm).not.toHaveBeenCalled();
    expect(mockCancel).toHaveBeenCalledWith({ name: "big" });
    // A refused stop still refetches: the index usually finished first.
    expect(mockGet.mock.calls.length).toBeGreaterThan(before);
  });

  // The poll repaints every 1.5s; rebuilding the row would blur a keyboard reader on Stop.
  it("keeps the same focused Stop button across a progress tick", async () => {
    let display = "5%";
    let items = 1;
    mockGet.mockImplementation(() => Promise.resolve(indexingAt(display, items)));
    loadKnowledge();
    await flush();
    const first = stop();
    first?.focus();
    expect(document.activeElement).toBe(first);

    display = "60%";
    items = 9;
    await vi.advanceTimersByTimeAsync(1500);
    await flush();

    expect(list().textContent).toContain("Indexing… 60%");
    expect(stop()).toBe(first);
    expect(document.activeElement).toBe(first);
  });
});

describe("remove all", () => {
  const clearBtn = (): HTMLButtonElement =>
    document.getElementById("knowledge-clear-btn") as HTMLButtonElement;

  it("hides the control while there is nothing to remove", async () => {
    initKnowledge();
    mockGet.mockResolvedValue({ contexts: [] });
    loadKnowledge();
    await flush();
    expect(clearBtn().classList.contains("hidden")).toBe(true);

    mockGet.mockResolvedValue({ contexts: [{ name: "docs", id: "a", item_count: 3 }] });
    loadKnowledge();
    await flush();
    expect(clearBtn().classList.contains("hidden")).toBe(false);
  });

  it("names the count and the shared list in a destructive confirm before clearing", async () => {
    initKnowledge();
    mockGet.mockResolvedValue({
      contexts: [
        { name: "docs", id: "a", item_count: 3 },
        { name: "refs", id: "b", item_count: 4 },
      ],
    });
    loadKnowledge();
    await flush();
    mockConfirm.mockResolvedValue(true);
    clearBtn().click();
    await flush();
    expect(mockConfirm).toHaveBeenCalledWith({
      title: "Remove all 2 knowledge bases?",
      body: "kiro-cli on this machine uses the same list.",
      confirmLabel: "Remove all",
      variant: "destructive",
    });
    expect(mockClear).toHaveBeenCalledWith(undefined, expect.any(Object));
  });

  it("refetches the list once the clear succeeds", async () => {
    initKnowledge();
    mockGet.mockResolvedValue({ contexts: [{ name: "docs", id: "a", item_count: 3 }] });
    loadKnowledge();
    await flush();
    mockConfirm.mockResolvedValue(true);
    mockClear.mockImplementation((_args, opts) => {
      opts?.onSuccess?.(undefined as never, undefined);
      return Object.assign(Promise.resolve(null), {
        abort: () => undefined,
        outcome: Promise.resolve({ status: "success", data: undefined }),
      }) as never;
    });
    const before = mockGet.mock.calls.length;
    clearBtn().click();
    await flush();
    expect(mockGet.mock.calls.length).toBeGreaterThan(before);
  });

  it("clears nothing when the confirm is cancelled", async () => {
    initKnowledge();
    mockGet.mockResolvedValue({ contexts: [{ name: "docs", id: "a", item_count: 3 }] });
    loadKnowledge();
    await flush();
    mockConfirm.mockResolvedValue(false);
    clearBtn().click();
    await flush();
    expect(mockClear).not.toHaveBeenCalled();
  });
});
