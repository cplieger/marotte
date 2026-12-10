import { vi, describe, it, expect, beforeEach, afterEach } from "vitest";
import type * as ApiClient from "./api-client.js";
import type * as Confirm from "./confirm.js";
import type * as MemoryActions from "./actions/memory.js";

interface ListReply {
  ok: boolean;
  status: number;
  data: unknown;
  error: string;
  body?: unknown;
}

let listReply: ListReply;
let oneReply: ListReply;
let syncReply: ListReply;
let promptReply: ListReply;
const syncWrites: { on: boolean }[] = [];
let confirmAnswer = true;
const deleted: string[] = [];
const refusedDeletes = new Set<string>();
const updated: { id: string; edit: unknown }[] = [];
/** Holds the list read until released, with the reply it was asked under. */
let holdList: Promise<void> | null = null;
const PROMPT = "List every fact you remember about me, one JSON object per line.";

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTypedOrError: vi.fn(async (path: string, decode: (v: unknown) => unknown) => {
    const r =
      path === "/api/memory"
        ? listReply
        : path === "/api/memory/sync"
          ? syncReply
          : path === "/api/memory/import-prompt"
            ? promptReply
            : oneReply;
    if (path === "/api/memory" && holdList !== null) {
      await holdList;
    }
    return r.ok ? { ...r, data: decode(r.data) } : r;
  }),
}));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: vi.fn(async () => confirmAnswer),
}));
vi.mock("./actions/memory.js", async (importOriginal) => ({
  ...(await importOriginal<typeof MemoryActions>()),
  deleteMemory: {
    dispatch: vi.fn(async (args: { id: string }) => {
      deleted.push(args.id);
      return refusedDeletes.has(args.id) ? null : undefined;
    }),
  },
  setMemorySync: {
    dispatch: vi.fn(async (args: { on: boolean }) => {
      syncWrites.push(args);
      return {};
    }),
  },
  updateMemory: {
    dispatch: vi.fn(async (args: { id: string; edit: unknown }) => {
      updated.push(args);
      return {};
    }),
  },
}));

// Called through, so the toast and the announcement an import raises are observable.
vi.mock("./toast.js", { spy: true });
vi.mock("./legacy-ui/announce.js", { spy: true });

import { renderMemoriesPanel, setMemoryCountsListener, _resetMemoriesForTest } from "./memories.js";
import * as toast from "./toast.js";
import { announce } from "./legacy-ui/announce.js";
import { confirm } from "./confirm.js";
import { apiGetTypedOrError } from "./api-client.js";
import { BUS_ENGINE_READY, dispatch, emitBus } from "./bus.js";
import { confirmText } from "./__test-helpers__/confirm-text.js";
import { _resetForTest as _resetModalForTest } from "./legacy-ui/modal.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { unsavedOwners } from "./unsaved.js";

function record(id: string, scope: string | null, title: string, updated = 1_700_000_000) {
  return {
    id,
    memory_type: "fact",
    title,
    summary: `${title} summary`,
    created_at: updated,
    updated_at: updated,
    scopes: scope === null ? [] : [scope],
  };
}

function ok(data: unknown): ListReply {
  return { ok: true, status: 200, data, error: "" };
}

async function settle(): Promise<void> {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve();
    await new Promise((r) => setTimeout(r, 0));
  }
}

let panel: HTMLElement;

async function mount(filter = ""): Promise<void> {
  renderMemoriesPanel(panel, filter);
  await settle();
}

function sectionLabels(): string[] {
  return [...panel.querySelectorAll(".docs-section > .entry-section-label")].map(
    (n) => n.textContent ?? "",
  );
}

function titlesIn(scope: string): string[] {
  const sec = [...panel.querySelectorAll(".docs-section")].find(
    (s) => s.querySelector(".entry-section-label")?.textContent === scope,
  );
  return [...(sec?.querySelectorAll(".entry .entry-title") ?? [])].map((n) => n.textContent ?? "");
}

function button(text: string): HTMLButtonElement {
  const b = [...panel.querySelectorAll("button")].find((x) => x.textContent?.startsWith(text));
  if (b === undefined) {
    throw new Error(`no button ${text}`);
  }
  return b;
}

beforeEach(() => {
  holdList = null;
  _resetMemoriesForTest();
  document.body.replaceChildren();
  panel = document.createElement("div");
  document.body.appendChild(panel);
  deleted.length = 0;
  refusedDeletes.clear();
  updated.length = 0;
  confirmAnswer = true;
  vi.mocked(confirm).mockClear();
  listReply = ok({
    memories: [
      record("a", "repo:org/one", "Older", 1_700_000_000),
      record("b", "repo:org/one", "Newer", 1_700_000_500),
      record("c", null, "Loose"),
      record("d", "global", "Global"),
      record("e", "workspace", "Local"),
    ],
    cap: 1000,
  });
  oneReply = ok({ memory: { ...record("b", "repo:org/one", "Newer"), content: "full text" } });
  syncReply = ok({
    status: { state: "off" },
    choice: { enabled: false, account: false },
  });
  syncWrites.length = 0;
  promptReply = ok({ prompt: PROMPT });
});

// A read the server refused while no engine was ready is asked again when the engine is back.
describe("the engine's return", () => {
  function reads(path: string): number {
    return vi.mocked(apiGetTypedOrError).mock.calls.filter((c) => c[0] === path).length;
  }

  it("re-asks a refused list and sync state while the tab is on screen", async () => {
    const answered = listReply;
    const answeredSync = syncReply;
    listReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    syncReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    await mount();
    expect(panel.textContent).toContain("Couldn't load memories.");
    listReply = answered;
    syncReply = answeredSync;
    vi.mocked(apiGetTypedOrError).mockClear();

    emitBus(BUS_ENGINE_READY);
    await settle();

    expect(reads("/api/memory")).toBe(1);
    expect(reads("/api/memory/sync")).toBe(1);
    expect(reads("/api/memory/import-prompt"), "the Import dialog's read, not the tab's").toBe(0);
    expect(titlesIn("repo:org/one")).toEqual(["Newer", "Older"]);
    vi.mocked(apiGetTypedOrError).mockClear();
    emitBus(BUS_ENGINE_READY);
    await settle();
    expect(vi.mocked(apiGetTypedOrError), "reads that answered").not.toHaveBeenCalled();
  });

  it("reads the list once more after the engine came back during a refused read", async () => {
    const answered = listReply;
    listReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    let release = (): void => undefined;
    holdList = new Promise((r) => {
      release = r;
    });
    await mount();
    emitBus(BUS_ENGINE_READY);
    emitBus(BUS_ENGINE_READY);
    await settle();
    expect(reads("/api/memory"), "no second read beside the one out").toBe(1);
    holdList = null;
    listReply = answered;
    release();
    await settle();
    expect(reads("/api/memory"), "one more read after it").toBe(2);
    expect(titlesIn("repo:org/one")).toEqual(["Newer", "Older"]);
  });

  it("asks nothing while the tab is off screen", async () => {
    listReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    await mount();
    panel.classList.add("hidden");
    vi.mocked(apiGetTypedOrError).mockClear();

    emitBus(BUS_ENGINE_READY);
    await settle();

    expect(vi.mocked(apiGetTypedOrError)).not.toHaveBeenCalled();
  });
});

describe("the list", () => {
  it("groups by scope, alphabetically with Unscoped last, newest first", async () => {
    await mount();
    expect(sectionLabels()).toEqual(["global", "repo:org/one", "workspace", "Unscoped"]);
    expect(titlesIn("repo:org/one")).toEqual(["Newer", "Older"]);
  });

  it("a memory with no summary draws no subtitle", async () => {
    listReply = ok({ memories: [{ ...record("a", null, "Bare"), summary: "" }], cap: 1000 });
    await mount();
    const row = panel.querySelector('[data-memory-id="a"]');
    expect(row?.querySelector(".entry-title")?.textContent).toBe("Bare");
    expect(row?.querySelector(".entry-sub")).toBeNull();
  });

  it("shows the count against the cap", async () => {
    await mount();
    expect(panel.querySelector(".memories-count")?.textContent).toBe("5 of 1,000");
  });

  // The model's memory tool can grow the store past the cap a person's adds stop at.
  it("shows a count past the cap against the cap", async () => {
    listReply = ok({
      memories: Array.from({ length: 1150 }, (_, i) => record(`m${i}`, null, `Memory ${i}`)),
      cap: 1000,
    });
    await mount();
    expect(panel.querySelector(".memories-count")?.textContent).toBe("1,150 of 1,000");
  });

  it("reports counts for the page note and filters without refetching", async () => {
    const seen: { total: number; shown: number }[] = [];
    setMemoryCountsListener((c) => seen.push(c));
    await mount();
    await mount("newer");
    expect(seen.at(-1)).toEqual({ total: 5, shown: 1 });
    expect(titlesIn("repo:org/one")).toEqual(["Newer"]);
  });

  it("offers a retry on a 409 list refusal", async () => {
    listReply = { ok: false, status: 409, data: null, error: "Memory is not enabled." };
    await mount();
    expect(panel.textContent).toContain("Couldn't load memories");
    expect(button("Retry")).toBeTruthy();
    expect(panel.querySelectorAll(".entry")).toHaveLength(0);
  });

  it("offers a retry on any other failure", async () => {
    listReply = { ok: false, status: 502, data: null, error: "memory request failed" };
    await mount();
    expect(panel.textContent).toContain("Couldn't load memories");
    listReply = ok({ memories: [record("a", null, "Back")], cap: 1000 });
    button("Retry").click();
    await settle();
    expect(titlesIn("Unscoped")).toEqual(["Back"]);
  });
});

describe("one record", () => {
  it("opens its full content below the row", async () => {
    await mount();
    panel.querySelector<HTMLButtonElement>('[data-memory-id="b"] .entry-open')?.click();
    await settle();
    expect(panel.querySelector(".memories-content")?.textContent).toBe("full text");
    expect(
      panel.querySelector('[data-memory-id="b"] .entry-open')?.getAttribute("aria-expanded"),
    ).toBe("true");
  });

  it.each(["", ".", ".."])("shows a record id of %j as a failure, unsent", async (id) => {
    listReply = ok({ memories: [record(id, "global", "Odd")], cap: 1000 });
    await mount();
    panel.querySelector<HTMLButtonElement>(`[data-memory-id="${id}"] .entry-open`)?.click();
    await settle();
    expect(panel.textContent).toContain("Couldn't load this memory.");
    const reads = vi.mocked(apiGetTypedOrError).mock.calls.map((c) => c[0]);
    const panelReads = new Set(["/api/memory", "/api/memory/sync"]);
    expect(reads.filter((p) => !panelReads.has(p))).toEqual([]);
  });

  it("shows a failed fetch as a failure with Retry, never as an editable blank body", async () => {
    oneReply = { ok: false, status: 502, data: null, error: "memory request failed" };
    await mount();
    panel
      .querySelector<HTMLButtonElement>('[data-memory-id="b"] [aria-label="Edit Newer"]')
      ?.click();
    await settle();
    expect(panel.querySelector(".memories-form")).toBeNull();
    expect(panel.querySelector(".memories-content")).toBeNull();
    expect(panel.textContent).toContain("Couldn't load this memory.");
    oneReply = ok({ memory: { ...record("b", "repo:org/one", "Newer"), content: "full text" } });
    button("Retry").click();
    await settle();
    expect(panel.querySelector<HTMLTextAreaElement>(".memories-form textarea")?.value).toBe(
      "full text",
    );
  });

  it("saves only the fields that changed", async () => {
    await mount();
    panel
      .querySelector<HTMLButtonElement>('[data-memory-id="b"] [aria-label="Edit Newer"]')
      ?.click();
    await settle();
    const inputs = panel.querySelectorAll<HTMLInputElement>(".memories-form input");
    const title = inputs[0];
    if (title === undefined) {
      throw new Error("no title field");
    }
    title.value = "Renamed";
    panel.querySelector<HTMLFormElement>(".memories-form")?.requestSubmit();
    await settle();
    expect(updated).toEqual([{ id: "b", edit: { title: "Renamed" } }]);
  });

  it("deletes one after confirming, and not when the confirm is refused", async () => {
    await mount();
    confirmAnswer = false;
    panel.querySelector<HTMLButtonElement>('[aria-label="Delete Older"]')?.click();
    await settle();
    expect(deleted).toEqual([]);
    confirmAnswer = true;
    panel.querySelector<HTMLButtonElement>('[aria-label="Delete Older"]')?.click();
    await settle();
    expect(deleted).toEqual(["a"]);
  });
});

describe("bulk delete", () => {
  it("deletes the selected records by id", async () => {
    await mount();
    expect(button("Delete selected").disabled).toBe(true);
    for (const id of ["a", "c"]) {
      const box = panel.querySelector<HTMLInputElement>(
        `[data-memory-id="${id}"] .memories-select`,
      );
      box?.click();
    }
    expect(button("Delete selected").textContent).toBe("Delete selected (2)");
    button("Delete selected").click();
    await settle();
    expect(deleted).toEqual(["a", "c"]);
  });

  it("Delete all confirms and removes every record", async () => {
    await mount();
    button("Delete all").click();
    await settle();
    expect(confirmText(vi.mocked(confirm).mock.calls[0]?.[0])).toContain("Delete all 5 memories");
    expect(deleted.sort()).toEqual(["a", "b", "c", "d", "e"]);
  });

  it("stops at a refused record and shows what is left, still selected", async () => {
    await mount();
    for (const id of ["a", "c", "e"]) {
      panel.querySelector<HTMLInputElement>(`[data-memory-id="${id}"] .memories-select`)?.click();
    }
    refusedDeletes.add("c");
    listReply = ok({
      memories: [record("c", null, "Loose"), record("e", "workspace", "Local")],
      cap: 1000,
    });
    button("Delete selected").click();
    await settle();
    expect(deleted).toEqual(["a", "c"]);
    expect(titlesIn("Unscoped")).toEqual(["Loose"]);
    expect(titlesIn("workspace")).toEqual(["Local"]);
    expect(button("Delete selected").textContent).toBe("Delete selected (2)");
  });
});

// memories_changed follows a write kiro-cli applied, late or from another device.
describe("a memory change kiro-cli reports", () => {
  it("refetches the list while the panel shows", async () => {
    await mount();
    listReply = ok({ memories: [record("f", "global", "Fresh")], cap: 1000 });
    dispatch({ type: "memories_changed", chat_id: "" });
    await settle();
    expect(titlesIn("global")).toEqual(["Fresh"]);
  });

  it("re-reads the open memory's body", async () => {
    await mount();
    panel.querySelector<HTMLButtonElement>('[data-memory-id="b"] .entry-open')?.click();
    await settle();
    oneReply = ok({ memory: { ...record("b", "repo:org/one", "Newer"), content: "landed late" } });
    dispatch({ type: "memories_changed", chat_id: "" });
    await settle();
    expect(panel.querySelector(".memories-content")?.textContent).toBe("landed late");
  });

  it("keeps what is being typed in an open editor", async () => {
    await mount();
    panel
      .querySelector<HTMLButtonElement>('[data-memory-id="b"] [aria-label="Edit Newer"]')
      ?.click();
    await settle();
    const body = panel.querySelector<HTMLTextAreaElement>(".memories-form textarea");
    if (body === null) {
      throw new Error("no body field");
    }
    body.value = "half typed";
    // Even a body read that would fail leaves the editor alone.
    oneReply = { ok: false, status: 502, data: null, error: "memory request failed" };
    dispatch({ type: "memories_changed", chat_id: "" });
    await settle();
    expect(panel.querySelector(".memories-form textarea")).toBe(body);
    expect(body.value).toBe("half typed");
  });

  it("shows the landed body when an editor open across the change is cancelled", async () => {
    await mount();
    panel
      .querySelector<HTMLButtonElement>('[data-memory-id="b"] [aria-label="Edit Newer"]')
      ?.click();
    await settle();
    oneReply = ok({ memory: { ...record("b", "repo:org/one", "Newer"), content: "landed late" } });
    dispatch({ type: "memories_changed", chat_id: "" });
    await settle();
    const cancel = [...panel.querySelectorAll<HTMLButtonElement>(".memories-form button")].find(
      (b) => b.textContent === "Cancel",
    );
    cancel?.click();
    await settle();
    expect(panel.querySelector(".memories-content")?.textContent).toBe("landed late");
  });

  it("fetches nothing while the panel is hidden", async () => {
    await mount();
    panel.classList.add("hidden");
    const before = vi.mocked(apiGetTypedOrError).mock.calls.length;
    dispatch({ type: "memories_changed", chat_id: "" });
    await settle();
    expect(vi.mocked(apiGetTypedOrError).mock.calls.length).toBe(before);
  });
});

describe("the Cloud sync section", () => {
  function status(): string {
    return panel.querySelector(".memories-cloud-status")?.textContent ?? "";
  }
  function cloudBoxes(): HTMLInputElement[] {
    return [...panel.querySelectorAll<HTMLInputElement>(".memories-cloud-switch")];
  }
  function cloudBox(): HTMLInputElement {
    const [b, ...rest] = cloudBoxes();
    if (b === undefined || rest.length > 0) {
      throw new Error(`want one sync switch, found ${String(cloudBoxes().length)}`);
    }
    return b;
  }

  it("states the sync and offers the account's switch alone", async () => {
    await mount();
    expect(status()).toBe("Cloud sync: off");
    expect(cloudBoxes()).toHaveLength(1);
    expect(cloudBox().checked).toBe(false);
    expect(cloudBox().disabled).toBe(false);
    expect(panel.querySelector(".memories-cloud-hint")).toBeNull();
  });

  it("counts what is waiting to upload, and shows the account's choice", async () => {
    syncReply = ok({
      status: { state: "synced", last_sync_at: "2026-11-06T10:00:00.000Z", pending: 3 },
      choice: { enabled: true, account: true },
    });
    await mount();
    expect(status()).toBe("Cloud sync: synced, 3 not uploaded yet");
    expect(cloudBox().checked).toBe(true);
  });

  it("names the layer that locks the choice and holds the switch", async () => {
    syncReply = ok({
      status: { state: "off" },
      choice: {
        enabled: false,
        account: false,
        lock: { layer: "organization", name: "Your organization" },
      },
    });
    await mount();
    expect(panel.querySelector(".memories-cloud-hint")?.textContent).toBe(
      "Locked by Your organization",
    );
    expect(cloudBox().disabled).toBe(true);
  });

  it("writes the account's choice when its switch moves", async () => {
    await mount();
    const box = cloudBox();
    box.checked = true;
    box.dispatchEvent(new Event("change"));
    await settle();
    expect(syncWrites).toEqual([{ on: true }]);
  });

  it("refetches when KAS reports the sync moved", async () => {
    await mount();
    syncReply = ok({
      status: { state: "unavailable", reason: "notSignedIn" },
      choice: { enabled: false, account: false },
    });
    dispatch({ type: "memory_sync_changed", chat_id: "" });
    await settle();
    expect(status()).toBe("Cloud sync: sign in to Kiro to sync");
  });

  it("marks a record the cloud has not taken yet", async () => {
    listReply = ok({
      memories: [
        { ...record("a", "global", "Waiting"), cloud_state: "pending" },
        record("b", "global", "Taken"),
      ],
      cap: 1000,
    });
    await mount();
    const marks = [...panel.querySelectorAll(".entry")].map(
      (r) => r.querySelector(".memories-pending")?.textContent ?? "",
    );
    expect(marks).toEqual(["Not synced", ""]);
  });
});

describe("Import and Export", () => {
  const sent: { url: string; init: RequestInit | undefined }[] = [];
  let answer: (url: string) => Response | Promise<Response>;
  // The shipped sheet, so a check of what is shown reads the painted display, which [hidden] cannot override.
  let style: HTMLStyleElement | null = null;

  beforeEach(() => {
    style = mountAppCSS();
    sent.length = 0;
    vi.mocked(toast.error).mockClear();
    vi.mocked(announce).mockClear();
    answer = () => new Response("{}", { status: 200 });
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = input instanceof Request ? input.url : String(input);
        sent.push({ url, init });
        return Promise.resolve(answer(url));
      }),
    );
  });

  afterEach(() => {
    style?.remove();
    style = null;
    for (const d of document.querySelectorAll("dialog")) {
      d.remove();
    }
    _resetModalForTest();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  function maybeButton(root: ParentNode, text: string): HTMLButtonElement | undefined {
    return [...root.querySelectorAll("button")].find((x) => x.textContent === text);
  }

  function dialog(): HTMLDialogElement {
    const d = document.querySelector<HTMLDialogElement>("dialog[open]");
    if (d === null) {
      throw new Error("no open dialog");
    }
    return d;
  }

  function pasteBox(): HTMLTextAreaElement {
    const box = dialog().querySelector<HTMLTextAreaElement>("textarea:not([readonly])");
    if (box === null) {
      throw new Error("no paste box");
    }
    return box;
  }

  async function openImport(): Promise<void> {
    await mount();
    maybeButton(panel, "Import")?.click();
    await settle();
  }

  function promptBox(): HTMLTextAreaElement | null {
    return dialog().querySelector<HTMLTextAreaElement>("textarea[readonly]");
  }

  function copyButton(): HTMLButtonElement | null {
    return dialog().querySelector<HTMLButtonElement>('button[aria-label="Copy"]');
  }

  function json(v: unknown): Response {
    return new Response(JSON.stringify(v), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
  }

  const NO_REPORT = { added: 0, duplicates: 0, skipped: [], failed: [] };

  /** A previewImport answer as the server relays it: every list present. */
  function plan(lists: Record<string, unknown[]>): Record<string, unknown[]> {
    return { added: [], duplicates: [], skipped: [], failed: [], ...lists };
  }

  /** Answers the preview with `plan` and the import with `report`. */
  function answerWith(plan: unknown, report: unknown = NO_REPORT): void {
    answer = (url) => (url.endsWith("/api/memory/import-preview") ? json(plan) : json(report));
  }

  function typePaste(text: string): void {
    pasteBox().value = text;
    pasteBox().dispatchEvent(new Event("input"));
  }

  function painted(e: Element | null): boolean {
    return e !== null && getComputedStyle(e).display !== "none";
  }

  /** The dialog's buttons a person can see, by their text. */
  function shownButtons(): string[] {
    return [...dialog().querySelectorAll("button")].filter(painted).map((b) => b.textContent);
  }

  function reportShown(): boolean {
    return painted(dialog().querySelector(".cp-batch-report"));
  }

  function reportRows(): (string | null)[][] {
    return [...dialog().querySelectorAll(".cp-batch-report li")].map((li) =>
      [...li.children].map((c) => c.textContent),
    );
  }

  /** One add of each kind of line: what KAS's previewImport answers. */
  const PLAN = {
    added: [
      { line: 1, memoryType: "SEMANTIC", scope: "repo:github/o/r", title: "tabs" },
      { line: 5, memoryType: "EPISODIC", scope: "Global", title: "" },
    ],
    duplicates: [{ line: 2, scope: "Global", title: "build" }],
    skipped: [{ line: 3, reason: "secret_blocked", detail: "" }],
    failed: [{ line: 4, reason: "parse_error", detail: "" }],
  };

  async function preview(text: string): Promise<void> {
    typePaste(text);
    maybeButton(dialog(), "Preview")?.click();
    await settle();
  }

  it("draws Import and Export with no prompt read", async () => {
    promptReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    vi.mocked(apiGetTypedOrError).mockClear();
    await mount();
    expect(maybeButton(panel, "Import")).toBeDefined();
    expect(maybeButton(panel, "Export")).toBeDefined();
    expect(
      vi.mocked(apiGetTypedOrError).mock.calls.filter((c) => c[0] === "/api/memory/import-prompt"),
    ).toEqual([]);
  });

  it("draws Import and Export beside a list refusal", async () => {
    listReply = { ok: false, status: 400, data: null, error: "Memory is not enabled." };
    await mount();
    expect(panel.textContent).toContain("Couldn't load memories");
    expect(maybeButton(panel, "Import")).toBeDefined();
    expect(maybeButton(panel, "Export")).toBeDefined();
  });

  it("reads kiro-cli's prompt when the dialog opens and shows it read-only", async () => {
    await mount();
    vi.mocked(apiGetTypedOrError).mockClear();
    maybeButton(panel, "Import")?.click();
    expect(promptBox()?.value).toBe("Loading prompt…");
    expect(copyButton()?.disabled).toBe(true);
    await settle();
    expect(vi.mocked(apiGetTypedOrError).mock.calls.map((c) => c[0])).toEqual([
      "/api/memory/import-prompt",
    ]);
    expect(promptBox()?.value).toBe(PROMPT);
    expect(copyButton()?.disabled).toBe(false);
  });

  it("still imports a paste when the prompt read fails", async () => {
    promptReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    answerWith(
      plan({ added: [{ line: 1, memoryType: "SEMANTIC", scope: "Global", title: "a" }] }),
      { added: 1, duplicates: 0, skipped: [], failed: [] },
    );
    await openImport();
    expect(promptBox()?.value).toBe("Couldn't load the prompt.");
    expect(copyButton()?.disabled).toBe(true);
    await preview('{"a":1}');
    maybeButton(dialog(), "Import 1")?.click();
    await settle();
    expect(sent.find((s) => s.url.endsWith("/api/memory/import"))?.init?.body).toBe('{"a":1}');
  });

  it("reads the prompt again when the dialog is opened again", async () => {
    promptReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    await openImport();
    maybeButton(dialog(), "Close")?.click();
    await vi.waitFor(() => {
      expect(document.querySelector("dialog")).toBeNull();
    });
    promptReply = ok({ prompt: PROMPT });
    maybeButton(panel, "Import")?.click();
    await settle();
    expect(promptBox()?.value).toBe(PROMPT);
  });

  it("opens a prompt longer than its box at the first line", async () => {
    const long = Array.from({ length: 20 }, (_, i) => `Rule ${String(i + 1)} of the prompt.`).join(
      "\n",
    );
    promptReply = ok({ prompt: long });
    await openImport();
    const prompt = promptBox();
    expect(prompt?.scrollHeight).toBeGreaterThan(prompt?.clientHeight ?? Infinity);
    expect(prompt?.scrollTop).toBe(0);
  });

  it("the import dialog offers a file from Export back as input", async () => {
    await openImport();
    const text = dialog().textContent;
    expect(text).toContain(
      "A file from Export imports back too; memories already saved under the same title and scope are left as they are.",
    );
    expect(text).not.toContain("cannot be imported back");
  });

  it("words kiro-cli's scope refusals as its TUI does, without KAS's detail", async () => {
    const skipped = [
      {
        line: 1,
        reason: "unsupported_scope",
        detail: "scope must be Global or repo:<provider>/<owner>/<name>",
      },
      {
        line: 2,
        reason: "needs_repo_path",
        detail: "a SEMANTIC memory needs a repo:<provider>/<owner>/<name> scope",
      },
    ];
    answerWith(
      plan({ added: [{ line: 3, memoryType: "EPISODIC", scope: "Global", title: "c" }], skipped }),
      { added: 1, duplicates: 0, skipped, failed: [] },
    );
    await openImport();
    await preview('{"a":1}\n{"b":2}\n{"c":3}');
    maybeButton(dialog(), "Import 1")?.click();
    await settle();
    const rows = reportRows();
    expect(rows).toEqual([
      ["Line 1", "scope isn't Global or repo:…"],
      ["Line 2", "project memory needs a repo: scope"],
    ]);
  });

  it("words each refusal as kiro-cli's TUI does, keeping KAS's detail only where the TUI shows it", async () => {
    const skipped = [
      { line: 1, reason: "duplicate_in_file", detail: "line 1 repeats line 0" },
      { line: 2, reason: "quota", detail: "cap 1000 reached" },
      { line: 3, reason: "secret_blocked", detail: "AWS access key" },
      { line: 6, reason: "rate_limited", detail: "try again later" },
      { line: 7, reason: "rate_limited", detail: "" },
    ];
    const failed = [
      { line: 4, reason: "validation", detail: "title is empty" },
      { line: 5, reason: "parse_error", detail: "Unexpected token" },
      { line: 9, reason: "validation", detail: "" },
    ];
    answerWith(plan({ added: [{ line: 8, memoryType: "", scope: "Global", title: "x" }] }), {
      added: 1,
      duplicates: 0,
      skipped,
      failed,
    });
    await openImport();
    await preview('{"a":1}');
    maybeButton(dialog(), "Import 1")?.click();
    await settle();
    expect(reportRows()).toEqual([
      ["Line 1", "repeated an earlier line"],
      ["Line 2", "not added, your memory is full"],
      ["Line 3", "looks like it contains a secret"],
      ["Line 4", "couldn't be read: title is empty"],
      ["Line 5", "couldn't be read: not valid JSON"],
      ["Line 6", "try again later"],
      ["Line 7", "rate_limited"],
      ["Line 9", "couldn't be read"],
    ]);
  });

  it("imports the previewed lines and shows the per-line report", async () => {
    answerWith(PLAN, {
      added: 2,
      duplicates: 1,
      skipped: [{ line: 2, reason: "duplicate_in_file" }],
      failed: [{ line: 3, reason: "parse_error", detail: "Unexpected token" }],
    });
    await openImport();
    const lines = '{"a":1}\n{"a":1}\nnot json\n{"b":2}\n{"c":3}';
    await preview(lines);
    maybeButton(dialog(), "Import 2")?.click();
    await settle();

    const post = sent.find((s) => s.url.endsWith("/api/memory/import"));
    expect(post?.init?.method).toBe("POST");
    expect(post?.init?.body).toBe(lines);
    expect(new Headers(post?.init?.headers).get("Content-Type")).toBe("text/plain; charset=utf-8");
    const report = dialog().querySelector(".cp-batch-report");
    expect(report?.querySelector("p")?.textContent).toBe("Added 2, 1 already saved.");
    const rows = [...(report?.querySelectorAll("li") ?? [])].map((li) =>
      [...li.children].map((c) => c.textContent),
    );
    expect(rows).toEqual([
      ["Line 2", "repeated an earlier line"],
      ["Line 3", "couldn't be read: not valid JSON"],
    ]);
  });

  it("previews first: the paste goes to import-preview and nothing is imported", async () => {
    answerWith(PLAN);
    await openImport();
    expect(shownButtons()).not.toContain("Import");
    expect(maybeButton(dialog(), "Preview")?.disabled).toBe(true);
    const lines = '{"a":1}\n{"b":2}';
    await preview(lines);

    const post = sent.find((s) => s.url.endsWith("/api/memory/import-preview"));
    expect(post?.init?.method).toBe("POST");
    expect(post?.init?.body).toBe(lines);
    expect(new Headers(post?.init?.headers).get("Content-Type")).toBe("text/plain; charset=utf-8");
    expect(sent.some((s) => s.url.endsWith("/api/memory/import"))).toBe(false);
  });

  it("lists the plan by line and offers Import with what it adds", async () => {
    answerWith(PLAN);
    await openImport();
    await preview('{"a":1}');
    const report = dialog().querySelector<HTMLElement>(".cp-batch-report");
    expect(reportShown()).toBe(true);
    const summary = "Would add 2, 1 already saved.";
    expect(report?.querySelector("p")?.textContent).toBe(summary);
    expect(reportRows()).toEqual([
      ["Line 1", "tabs (SEMANTIC, repo:github/o/r)", "to add"],
      ["Line 2", "build (Global)", "already saved"],
      ["Line 3", "looks like it contains a secret"],
      ["Line 4", "couldn't be read: not valid JSON"],
      ["Line 5", "(untitled) (EPISODIC, Global)", "to add"],
    ]);
    expect(shownButtons()).toContain("Import 2");
    expect(shownButtons()).not.toContain("Preview");
    expect(vi.mocked(announce)).toHaveBeenCalledWith(`${summary} 2 lines would not be imported.`);
  });

  it("offers no Import when the plan adds nothing", async () => {
    answerWith({ ...PLAN, added: [] });
    await openImport();
    await preview('{"a":1}');
    expect(dialog().querySelector(".cp-batch-report p")?.textContent).toBe(
      "Would add 0, 1 already saved.",
    );
    const shown = shownButtons();
    expect(shown.some((t) => t.startsWith("Import") || t === "Preview")).toBe(false);
    expect(shown).toContain("Close");
  });

  it("draws no report until a preview answers", async () => {
    await openImport();
    expect(reportShown()).toBe(false);
  });

  it("drops the preview when the paste is edited", async () => {
    answerWith(PLAN);
    await openImport();
    await preview('{"a":1}');
    typePaste('{"a":2}');
    expect(reportShown()).toBe(false);
    expect(shownButtons()).toContain("Preview");
    expect(shownButtons()).not.toContain("Import 2");
  });

  it("drops the preview when another file is chosen", async () => {
    answerWith(PLAN);
    await openImport();
    await preview('{"a":1}');
    pickWith(new File(['{"from":"file"}'], "memories.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    await settle();
    expect(pasteBox().value).toBe('{"from":"file"}');
    expect(reportShown()).toBe(false);
    expect(shownButtons()).toContain("Preview");
  });

  it("offers no Import of the old paste while a chosen file is read", async () => {
    answerWith(PLAN);
    await openImport();
    await preview('{"a":1}');
    let release: () => void = () => undefined;
    vi.spyOn(Blob.prototype, "text").mockReturnValue(
      new Promise((r) => {
        release = () => {
          r('{"from":"file"}');
        };
      }),
    );
    pickWith(new File(['{"from":"file"}'], "memories.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    expect(shownButtons()).not.toContain("Import 2");
    expect(reportShown()).toBe(false);
    release();
    await settle();
    expect(pasteBox().value).toBe('{"from":"file"}');
    expect(sent.some((s) => s.url.endsWith("/api/memory/import"))).toBe(false);
  });

  it("keeps the later file when an earlier one finishes reading last", async () => {
    await openImport();
    const releases: ((text: string) => void)[] = [];
    vi.spyOn(Blob.prototype, "text").mockImplementation(
      () =>
        new Promise((r) => {
          releases.push(r);
        }),
    );
    pickWith(new File(["first"], "first.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    vi.mocked(HTMLInputElement.prototype.click).mockRestore();
    pickWith(new File(["second"], "second.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    releases[1]?.("second");
    await settle();
    releases[0]?.("first");
    await settle();
    expect(pasteBox().value).toBe("second");
  });

  it("drops a preview answer that lands after the paste changed", async () => {
    let release: () => void = () => undefined;
    answer = (url) =>
      url.endsWith("/api/memory/import-preview")
        ? new Promise((r) => {
            release = () => {
              r(json(PLAN));
            };
          })
        : json(NO_REPORT);
    await openImport();
    await preview('{"a":1}');
    typePaste('{"a":2}');
    release();
    await settle();
    expect(reportShown()).toBe(false);
    expect(shownButtons()).toContain("Preview");
    expect(maybeButton(dialog(), "Preview")?.disabled).toBe(false);
    expect(vi.mocked(announce)).not.toHaveBeenCalled();
  });

  it("drops a preview answer that lands after the dialog closed", async () => {
    let release: () => void = () => undefined;
    answer = () =>
      new Promise((r) => {
        release = () => {
          r(json(PLAN));
        };
      });
    await openImport();
    await preview('{"a":1}');
    expect(sent.some((s) => s.url.endsWith("/api/memory/import-preview"))).toBe(true);
    maybeButton(dialog(), "Close")?.click();
    release();
    await settle();
    expect(vi.mocked(announce)).not.toHaveBeenCalled();
  });

  it("says when the preview cannot be read and offers no Import", async () => {
    answerWith({});
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    await openImport();
    await preview('{"a":1}');
    const sentence = "The preview could not be read. Nothing was imported.";
    expect(dialog().querySelector(".cp-batch-report")?.textContent).toBe(sentence);
    expect(vi.mocked(announce)).toHaveBeenCalledWith(sentence);
    expect(shownButtons()).toContain("Preview");
    expect(shownButtons().some((t) => t.startsWith("Import "))).toBe(false);
  });

  it("goes back to Preview once the import lands", async () => {
    answerWith(PLAN, { added: 2, duplicates: 1, skipped: [], failed: [] });
    await openImport();
    await preview('{"a":1}');
    maybeButton(dialog(), "Import 2")?.click();
    await settle();
    expect(shownButtons()).toContain("Preview");
    expect(shownButtons()).not.toContain("Import 2");
  });

  it("holds a second batch pasted after an import", async () => {
    answerWith(PLAN, { added: 2, duplicates: 1, skipped: [], failed: [] });
    await openImport();
    await preview('{"a":1}');
    maybeButton(dialog(), "Import 2")?.click();
    await settle();
    expect(unsavedOwners()).not.toContain("memories to import");
    typePaste('{"b":2}');
    expect(unsavedOwners()).toContain("memories to import");
  });

  /** Answers the next file dialog with `file`, and returns the inputs it opened on. */
  function pickWith(file: File): HTMLInputElement[] {
    const opened: HTMLInputElement[] = [];
    vi.spyOn(HTMLInputElement.prototype, "click").mockImplementation(function (
      this: HTMLInputElement,
    ) {
      opened.push(this);
      const dt = new DataTransfer();
      dt.items.add(file);
      this.files = dt.files;
      this.dispatchEvent(new Event("change"));
    });
    return opened;
  }

  it("reads a chosen file into the paste box", async () => {
    await openImport();
    pickWith(new File(['{"from":"file"}'], "memories.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    await settle();
    expect(pasteBox().value).toBe('{"from":"file"}');
  });

  it("offers one file to choose", async () => {
    await openImport();
    const opened = pickWith(new File(["{}"], "memories.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    await settle();
    expect(opened).toHaveLength(1);
    expect(opened[0]?.multiple).toBe(false);
  });

  it("refuses a chosen file over kiro-cli's 10 MiB limit without reading it", async () => {
    await openImport();
    pickWith(new File([new Uint8Array(10 * 1024 * 1024 + 1).fill(0x61)], "big.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    await settle();
    expect(pasteBox().value).toBe("");
    expect(vi.mocked(toast.error)).toHaveBeenCalledWith(
      "The import is over kiro-cli's 10 MiB limit.",
    );
  });

  it("says when the chosen file cannot be read", async () => {
    await openImport();
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    vi.spyOn(Blob.prototype, "text").mockRejectedValue(
      new DOMException("gone", "NotReadableError"),
    );
    pickWith(new File(["{}"], "memories.jsonl"));
    maybeButton(dialog(), "Choose file")?.click();
    await settle();
    expect(pasteBox().value).toBe("");
    expect(vi.mocked(toast.error)).toHaveBeenCalledWith("Couldn't read the chosen file.");
  });

  it("says when the import's report cannot be read, and moves focus to it", async () => {
    answerWith(PLAN, {});
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    await openImport();
    await preview('{"a":1}');
    maybeButton(dialog(), "Import 2")?.click();
    await settle();

    const sentence =
      "The import was sent, but its report could not be read. The list shows what landed.";
    const report = dialog().querySelector<HTMLElement>(".cp-batch-report");
    expect(reportShown()).toBe(true);
    expect(report?.textContent).toBe(sentence);
    expect(document.activeElement).toBe(report);
    expect(vi.mocked(announce)).toHaveBeenCalledWith(sentence);
  });

  it("Export downloads the JSON Lines file", async () => {
    answer = () =>
      new Response('{"id":"a","title":"t"}\n{"id":"b","title":"u"}\n', {
        status: 200,
        headers: { "content-type": "application/jsonl" },
      });
    const names: string[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      names.push(this.download);
    });
    await mount();
    maybeButton(panel, "Export")?.click();
    await settle();
    const get = sent.find((s) => s.url.endsWith("/api/memory/export"));
    expect(get?.init?.method).toBe("GET");
    expect(names).toHaveLength(1);
    expect(names[0]).toMatch(/^kiro-memories-\d{4}-\d{2}-\d{2}\.jsonl$/);
  });
});
