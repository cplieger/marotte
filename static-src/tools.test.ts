// Settings -> Tools over the v2 engine: rows from the composite GET, the action wiring, the
// search-first add modal and the SSE job output panel.
import { describe, it, expect, beforeEach, beforeAll, afterAll, onTestFinished, vi } from "vitest";

import indexHtml from "../static/index.html?raw";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { useSteppableClock } from "./__test-helpers__/fake-clock.js";
import type { ToolInfo, Job, Inventory } from "./types.js";

const mocks = vi.hoisted(() => ({
  loadDispatch: vi.fn(),
  loadCancel: vi.fn(),
  createDispatch: vi.fn(),
  installDispatch: vi.fn(),
  updateDispatch: vi.fn(),
  patchDispatch: vi.fn(),
  deleteDispatch: vi.fn(),
  searchDispatch: vi.fn(),
  jobsDispatch: vi.fn(),
  catalogInfoDispatch: vi.fn(),
  refreshCatalogDispatch: vi.fn(),
  cancelJobDispatch: vi.fn(),
  ensureDispatch: vi.fn(),
  openModal: vi.fn(),
  closeModal: vi.fn(),
  confirm: vi.fn(),
  rollingAppend: vi.fn(),
  rollingClear: vi.fn(),
  toastError: vi.fn(),
  toastWithAction: vi.fn(),
  openGitView: vi.fn(() => Promise.resolve()),
  openConfigFile: vi.fn(() => Promise.resolve()),
  sseHandlers: new Map<string, (chatID: string, payload: unknown) => void>(),
}));

vi.mock("./modals.js", () => ({
  openModal: mocks.openModal,
  closeModal: mocks.closeModal,
  RollingOutput: class {
    clear(): void {
      mocks.rollingClear();
    }
    append(s: string): void {
      mocks.rollingAppend(s);
    }
  },
}));
vi.mock("./confirm.js", () => ({ confirm: mocks.confirm }));
vi.mock("./toast.js", () => ({
  error: mocks.toastError,
  errorWithAction: mocks.toastWithAction,
  info: vi.fn(),
  success: vi.fn(),
  showToast: vi.fn(),
}));
vi.mock("./actions/index.js", () => ({
  registerCleanup: vi.fn(),
  bindLoadingState: vi.fn(() => vi.fn()),
}));
vi.mock("./actions/tools.js", () => ({
  loadTools: { dispatch: mocks.loadDispatch, cancel: mocks.loadCancel },
  createTool: { dispatch: mocks.createDispatch },
  installTool: { dispatch: mocks.installDispatch },
  updateTools: { dispatch: mocks.updateDispatch },
  patchTool: { dispatch: mocks.patchDispatch },
  deleteTool: { dispatch: mocks.deleteDispatch },
  searchTools: { dispatch: mocks.searchDispatch },
  getToolsJobs: { dispatch: mocks.jobsDispatch },
  getCatalogInfo: { dispatch: mocks.catalogInfoDispatch },
  refreshCatalog: { dispatch: mocks.refreshCatalogDispatch },
  cancelToolJob: { dispatch: mocks.cancelJobDispatch },
  ensureTool: { dispatch: mocks.ensureDispatch },
  TOOLS_UNAVAILABLE: "tools_unavailable",
}));
// Mocking the opener keeps the editor graph out of the link: a partial mock deeper in it (toast.js)
// fails collection.
vi.mock("./editor-openers.js", () => ({ openConfigFile: mocks.openConfigFile }));
// The rate-limit notice's door into Settings -> Integrations.
vi.mock("./tabs.js", async () => ({
  ...(await import("./__test-helpers__/tabs-mock.js")).tabsMock(),
  openGitView: mocks.openGitView,
}));
vi.mock("./bus.js", () => ({
  onSSE: (type: string, fn: (chatID: string, payload: unknown) => void) => {
    mocks.sseHandlers.set(type, fn);
    return () => mocks.sseHandlers.delete(type);
  },
}));

import {
  initTools,
  installToolAndWait,
  loadToolsList,
  onToolInventory,
  refreshToolInventory,
  showLanguageServers,
} from "./tools.js";
import { openSettingsView } from "./tabs.js";
import { byId } from "./dom.js";
import { KEY_ATTR } from "./reconcile.js";
import { join, split } from "@cplieger/keyenc";
import { formatClock } from "./locale-time.js";
import { confirmText } from "./__test-helpers__/confirm-text.js";

// --- DOM fixture -------------------------------------------------------------

function mountToolsDOM(): void {
  document.body.replaceChildren();
  const add = (tag: string, id: string): HTMLElement => {
    const e = document.createElement(tag);
    e.id = id;
    document.body.appendChild(e);
    return e;
  };
  add("button", "tool-add-btn");
  // JobPill CAPTURES the authored face to restore on settle, so the fixture mirrors static/index.html.
  addPill("tool-update-btn", "Update all", "Update all tools");
  add("button", "tool-cancel-btn");
  addPill("tool-catalog-refresh-btn", "Refresh catalog", "Refresh the tool catalog");
  add("button", "tool-open-manifest");
  add("p", "tool-catalog-meta").classList.add("hidden");
  add("div", "tools-lsp-filter").classList.add("hidden");
  add("button", "tools-lsp-filter-clear");
  add("div", "tool-update-output");
  // Both list hosts carry the classes index.html gives them, because the
  // geometry guards below measure real layout against the shipped stylesheet and
  // the cap that produced the overlap is `.tool-search-results`'s.
  add("div", "tools-list").className = "list-container";
  add("div", "tool-modal");
  add("input", "tool-search").className = "tool-form-input";
  add("button", "tool-search-btn").className = "action-pill";
  // The caveat is seeded with a stale claim so the repaint assertions prove an overwrite.
  const note = add("p", "tool-shell-note");
  note.textContent =
    "Not listed? Install it in the shell. The engine only manages what it installed.";
  const apt = document.createElement("span");
  apt.id = "tool-shell-note-apt";
  apt.className = "hidden";
  apt.textContent =
    " Debian packages are not searchable here: apt needs root and this container has none.";
  note.appendChild(apt);
  // The picker carries its options: an unrecognised `value` falls back to relevance.
  const sort = add("select", "tool-sort") as HTMLSelectElement;
  for (const value of ["relevance", "name-asc", "name-desc"]) {
    const opt = document.createElement("option");
    opt.value = value;
    sort.appendChild(opt);
  }
  add("output", "tool-results-count");
  add("div", "tool-search-results").className = "list-container tool-search-results";
}

function addPill(id: string, label: string, aria: string): void {
  const btn = document.createElement("button");
  btn.id = id;
  btn.type = "button";
  btn.className = "action-pill";
  btn.setAttribute("aria-label", aria);
  btn.appendChild(document.createElementNS("http://www.w3.org/2000/svg", "svg"));
  const span = document.createElement("span");
  span.textContent = label;
  btn.appendChild(span);
  document.body.appendChild(btn);
}

function tool(overrides: Partial<ToolInfo> & { name: string }): ToolInfo {
  return {
    source: "aqua:o/r",
    version: "1.0.0",
    installed: true,
    installing: false,
    ...overrides,
  };
}

function listWith(tools: ToolInfo[], job?: Job): Inventory {
  return { tools, system: [{ name: "git", installed: true }], ...(job ? { job } : {}) };
}

function seedLoad(data: Inventory): void {
  mocks.loadDispatch.mockImplementation(
    (_args: undefined, opts?: { onSuccess?: (d: Inventory) => void }) => {
      opts?.onSuccess?.(data);
      return Promise.resolve(data);
    },
  );
}

function initWith(data: Inventory): void {
  seedLoad(data);
  initTools();
  loadToolsList();
}

function failLoad(err: { message: string; status?: number; code?: string }): void {
  mocks.loadDispatch.mockImplementation(
    (_args: undefined, opts?: { onError?: (e: typeof err) => void }) => {
      opts?.onError?.(err);
      return Promise.resolve(null);
    },
  );
}

function rowFor(name: string): HTMLElement | null {
  for (const row of document.querySelectorAll<HTMLElement>("#tools-list .list-row")) {
    if (row.querySelector(".list-row-name")?.textContent === name) {
      return row;
    }
  }
  return null;
}

const flush = async (): Promise<void> => {
  await Promise.resolve();
  await Promise.resolve();
};

beforeEach(() => {
  vi.clearAllMocks();
  mocks.sseHandlers.clear();
  mountToolsDOM();
});

// ---------------------------------------------------------------------------

describe("tools list rendering", () => {
  it("renders state dots, versions, and the system group", () => {
    initWith(
      listWith([
        tool({ name: "gh", installed_version: "2.96.0" }),
        tool({ name: "broken", installed: false, last_error: "download failed" }),
        tool({ name: "cold", installed: false }),
        tool({ name: "busy", installed: false, installing: true }),
      ]),
    );

    expect(rowFor("gh")?.querySelector(".tool-state-ok")).not.toBeNull();
    expect(rowFor("gh")?.textContent).toContain("2.96.0");
    expect(rowFor("broken")?.querySelector(".tool-state-error")).not.toBeNull();
    expect(rowFor("broken")?.textContent).toContain("download failed");
    expect(rowFor("cold")?.querySelector(".tool-state-missing")).not.toBeNull();
    expect(rowFor("busy")?.querySelector(".tool-state-busy")).not.toBeNull();
    expect(rowFor("busy")?.textContent).toContain("installing…");
    // System group renders read-only rows.
    expect(rowFor("git")?.classList.contains("list-row-system")).toBe(true);
    expect(rowFor("git")?.querySelector("button")).toBeNull();
  });

  it("shows Install for missing tools and Retry after a failure", () => {
    initWith(
      listWith([
        tool({ name: "cold", installed: false }),
        tool({ name: "broken", installed: false, last_error: "x" }),
      ]),
    );
    expect(rowFor("cold")?.querySelector("button.list-row-enable")?.textContent).toBe("Install");
    expect(rowFor("broken")?.querySelector("button.list-row-enable")?.textContent).toBe("Retry");
  });

  it("offers Update when a newer version is known", () => {
    initWith(listWith([tool({ name: "gh", latest: "2.97.0" })]));
    const row = rowFor("gh");
    expect(row?.textContent).toContain("1.0.0 → 2.97.0");
    row?.querySelector<HTMLButtonElement>('button[aria-label="Update gh to 2.97.0"]')?.click();
    expect(mocks.updateDispatch).toHaveBeenCalledWith({ names: ["gh"] });
  });

  it("renders the catalog empty state when no tools are installed", () => {
    initWith(listWith([]));
    expect(byId("tools-list").textContent).toContain("No tools installed yet");
  });

  it("says why when the tools engine is down", () => {
    failLoad({
      message: "tools.json is invalid: manifest version 1, want 2",
      status: 503,
      code: "tools_unavailable",
    });
    initTools();
    loadToolsList();
    expect(byId("tools-list").textContent).toBe(
      "Tools are off: tools.json is invalid: manifest version 1, want 2",
    );
  });

  it("keeps the generic failure for any other load error", () => {
    failLoad({ message: "upstream exploded", status: 500 });
    initTools();
    loadToolsList();
    expect(byId("tools-list").textContent).toBe("Failed to load tools");
  });
});

describe("row actions", () => {
  it("Install dispatches tools.install", async () => {
    initWith(listWith([tool({ name: "cold", installed: false })]));
    mocks.installDispatch.mockResolvedValue({ job: { id: "tj-1" } });
    rowFor("cold")?.querySelector<HTMLButtonElement>("button.list-row-enable")?.click();
    await flush();
    expect(mocks.installDispatch).toHaveBeenCalledWith({ name: "cold" });
  });

  it("pin toggle PATCHes the inverse pin state", async () => {
    initWith(listWith([tool({ name: "gh", pin: false })]));
    mocks.patchDispatch.mockResolvedValue({ ok: true });
    rowFor("gh")?.querySelector<HTMLButtonElement>(".list-row-pin")?.click();
    await flush();
    expect(mocks.patchDispatch).toHaveBeenCalledWith({ name: "gh", pin: true });
  });

  it("delete confirms, then cascades through the 409 dependents flow", async () => {
    initWith(listWith([tool({ name: "java" })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.deleteDispatch
      .mockResolvedValueOnce({ code: "tool_has_dependents", dependents: ["jdtls"] })
      .mockResolvedValueOnce({ job: { id: "tj-2" } });

    rowFor("java")?.querySelector<HTMLButtonElement>('button[aria-label="Remove java"]')?.click();
    await flush();
    await flush();

    expect(mocks.confirm).toHaveBeenCalledTimes(2);
    expect(confirmText(mocks.confirm.mock.calls[1]?.[0])).toContain("jdtls");
    expect(mocks.deleteDispatch).toHaveBeenNthCalledWith(1, { name: "java" });
    expect(mocks.deleteDispatch).toHaveBeenNthCalledWith(2, { name: "java", force: ["jdtls"] });
  });

  it("delete stops when the user declines", async () => {
    initWith(listWith([tool({ name: "gh" })]));
    mocks.confirm.mockResolvedValue(false);
    rowFor("gh")?.querySelector<HTMLButtonElement>('button[aria-label="Remove gh"]')?.click();
    await flush();
    expect(mocks.deleteDispatch).not.toHaveBeenCalled();
  });

  // The pre-flight and the 409 ask about the SAME thing, so they ask it in the
  // same words: two spellings of one question are two owners of one sentence.
  it("asks the cascade question in one wording, whoever derived the set", async () => {
    initWith(listWith([tool({ name: "java" })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.deleteDispatch
      .mockResolvedValueOnce({ code: "tool_has_dependents", dependents: ["jdtls"] })
      .mockResolvedValueOnce({ job: { id: "tj-10" } });
    rowFor("java")?.querySelector<HTMLButtonElement>('button[aria-label="Remove java"]')?.click();
    await flush();
    await flush();
    const derived = confirmText(mocks.confirm.mock.calls[1]?.[0]);

    // Same tool, same set, this time named by the row rather than by the engine.
    vi.clearAllMocks();
    mountToolsDOM();
    initWith(listWith([tool({ name: "java", dependents: ["jdtls"] })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.deleteDispatch.mockResolvedValue({ job: { id: "tj-11" } });
    rowFor("java")?.querySelector<HTMLButtonElement>('button[aria-label="Remove java"]')?.click();
    await flush();
    await flush();

    expect(confirmText(mocks.confirm.mock.calls[0]?.[0])).toBe(derived);
  });

  // The bin is withheld on a row the inventory reports essential, so a refused
  // removal is the backstop for a row rendered before the flag arrived. Silence
  // there is a confirmed destructive dialog that did nothing and said nothing.
  it("reports a refused essential removal and refetches the row", async () => {
    initWith(listWith([tool({ name: "gh" })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.deleteDispatch.mockResolvedValue({
      code: "tool_essential",
      error: "tool is essential to this application: gh",
      tool: "gh",
    });
    const loadsBefore = mocks.loadDispatch.mock.calls.length;

    rowFor("gh")?.querySelector<HTMLButtonElement>('button[aria-label="Remove gh"]')?.click();
    await flush();
    await flush();

    expect(mocks.toastError).toHaveBeenCalledTimes(1);
    const said = String(mocks.toastError.mock.calls[0]?.[0]);
    expect(said).toContain("gh");
    expect(said).toContain("essential");
    // The switch is the escape hatch, and the refusal is where a reader learns it.
    expect(said).toContain("Switch it off");
    // The refetch is what takes the bin away: the inventory that answers
    // `essential` changes the row's reconcile key, so the row is REPLACED — which
    // is why the refusal is reported off the row rather than written onto it.
    expect(mocks.loadDispatch.mock.calls.length).toBe(loadsBefore + 1);
    // Not a cascade: no second, forced request goes out.
    expect(mocks.deleteDispatch).toHaveBeenCalledTimes(1);
    expect(mocks.confirm).toHaveBeenCalledTimes(1);
  });

  it("names the essential dependent a cascade removal would have taken", async () => {
    initWith(listWith([tool({ name: "node", dependents: ["npm"] })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.deleteDispatch.mockResolvedValue({
      code: "tool_essential",
      error: "tool is essential to this application: npm, which needs node",
      tool: "node",
      dependent: "npm",
    });

    rowFor("node")?.querySelector<HTMLButtonElement>('button[aria-label="Remove node"]')?.click();
    await flush();
    await flush();

    expect(mocks.toastError).toHaveBeenCalledTimes(1);
    expect(String(mocks.toastError.mock.calls[0]?.[0])).toBe(
      "node cannot be removed: npm needs it and is essential to marotte.",
    );
  });

  // The negative control for the case above: the OTHER coded refusal is an
  // ordinary flow with a dialog of its own, so it must raise nothing. Both
  // confirms are answered so the request is genuinely made and refused.
  it("says nothing extra when a removal is refused for dependents", async () => {
    initWith(listWith([tool({ name: "java" })]));
    mocks.confirm.mockResolvedValueOnce(true).mockResolvedValueOnce(false);
    mocks.deleteDispatch.mockResolvedValue({
      code: "tool_has_dependents",
      dependents: ["jdtls"],
    });
    rowFor("java")?.querySelector<HTMLButtonElement>('button[aria-label="Remove java"]')?.click();
    await flush();
    await flush();

    expect(mocks.deleteDispatch).toHaveBeenCalledTimes(1);
    expect(mocks.confirm).toHaveBeenCalledTimes(2);
    expect(mocks.toastError).not.toHaveBeenCalled();
  });

  it("delete asks once and forces when the row already names its dependents", async () => {
    initWith(listWith([tool({ name: "java", dependents: ["jdtls"] })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.deleteDispatch.mockResolvedValue({ job: { id: "tj-4" } });

    rowFor("java")?.querySelector<HTMLButtonElement>('button[aria-label="Remove java"]')?.click();
    await flush();
    await flush();

    // No unforced probe: the row already names the refusal, so no 409 round trip.
    expect(mocks.confirm).toHaveBeenCalledTimes(1);
    expect(confirmText(mocks.confirm.mock.calls[0]?.[0])).toContain("jdtls");
    expect(mocks.deleteDispatch).toHaveBeenCalledTimes(1);
    expect(mocks.deleteDispatch).toHaveBeenCalledWith({ name: "java", force: ["jdtls"] });
  });

  it("disable asks once and forces when the row already names its dependents", async () => {
    initWith(listWith([tool({ name: "typescript", dependents: ["typescript-language-server"] })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.patchDispatch.mockResolvedValue({ job: { id: "tj-5" } });

    rowFor("typescript")?.querySelector<HTMLInputElement>('input[type="checkbox"]')?.click();
    await flush();
    await flush();

    expect(mocks.confirm).toHaveBeenCalledTimes(1);
    expect(confirmText(mocks.confirm.mock.calls[0]?.[0])).toContain("typescript-language-server");
    expect(mocks.patchDispatch).toHaveBeenCalledTimes(1);
    expect(mocks.patchDispatch).toHaveBeenCalledWith({
      name: "typescript",
      disabled: true,
      force: ["typescript-language-server"],
    });
  });

  it.each([
    ["an enable", false],
    ["a disable", true],
  ])("restores the switch when %s request fails", async (_, enabled) => {
    initWith(listWith([tool({ name: "gh", disabled: !enabled })]));
    mocks.patchDispatch.mockResolvedValue(null);
    const loadsBefore = mocks.loadDispatch.mock.calls.length;
    const box = rowFor("gh")?.querySelector<HTMLInputElement>('input[type="checkbox"]');
    box?.click();
    await flush();
    await flush();

    expect(mocks.patchDispatch).toHaveBeenCalledTimes(1);
    expect(box?.checked).toBe(enabled);
    expect(box?.disabled).toBe(false);
    expect(mocks.loadDispatch.mock.calls.length).toBe(loadsBefore);
  });

  it("restores the switch when the disable pre-flight is declined", async () => {
    initWith(listWith([tool({ name: "java", dependents: ["jdtls"] })]));
    mocks.confirm.mockResolvedValue(false);
    const box = rowFor("java")?.querySelector<HTMLInputElement>('input[type="checkbox"]');
    box?.click();
    await flush();
    await flush();

    // Nothing moved server-side, so every keyed component is unchanged and
    // reconcile reuses the node — the switch has to be put back by hand.
    expect(mocks.patchDispatch).not.toHaveBeenCalled();
    expect(box?.checked).toBe(true);
    expect(box?.disabled).toBe(false);
  });

  it("still cascades through the 409 when the row named no dependents", async () => {
    // The field is advisory: the engine re-derives the set under the manifest
    // lock, so a row rendered before a dependent was enabled is still refused.
    initWith(listWith([tool({ name: "java" })]));
    mocks.confirm.mockResolvedValue(true);
    mocks.patchDispatch
      .mockResolvedValueOnce({ code: "tool_has_dependents", dependents: ["jdtls"] })
      .mockResolvedValueOnce({ job: { id: "tj-6" } });

    rowFor("java")?.querySelector<HTMLInputElement>('input[type="checkbox"]')?.click();
    await flush();
    await flush();

    expect(mocks.patchDispatch).toHaveBeenNthCalledWith(1, { name: "java", disabled: true });
    expect(mocks.patchDispatch).toHaveBeenNthCalledWith(2, {
      name: "java",
      disabled: true,
      force: ["jdtls"],
    });
  });

  it("asks again when the server names a tool the reader has not said yes to", async () => {
    initWith(listWith([tool({ name: "java", dependents: ["jdtls"] })]));
    mocks.confirm.mockResolvedValueOnce(true).mockResolvedValueOnce(false);
    mocks.patchDispatch.mockResolvedValueOnce({
      code: "tool_has_dependents",
      dependents: ["jdtls", "maven"],
    });

    rowFor("java")?.querySelector<HTMLInputElement>('input[type="checkbox"]')?.click();
    await flush();
    await flush();

    expect(confirmText(mocks.confirm.mock.calls[1]?.[0])).toContain("jdtls, maven");
    expect(mocks.patchDispatch).toHaveBeenCalledTimes(1);
  });
});

describe("add modal", () => {
  it("opens with the featured set and installs a hit via tools.create", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "ripgrep", source: "aqua:BurntSushi/ripgrep", description: "grep, fast" }],
    });
    mocks.createDispatch.mockResolvedValue({ job: { id: "tj-3" } });

    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    expect(mocks.openModal).toHaveBeenCalledTimes(1);
    expect(mocks.searchDispatch).toHaveBeenCalledWith({ q: "" });
    const hit = byId("tool-search-results").querySelector<HTMLButtonElement>(
      'button[aria-label="Install ripgrep"]',
    );
    expect(hit).not.toBeNull();
    expect(byId("tool-search-results").textContent).toContain("grep, fast");

    hit?.click();
    await flush();
    expect(mocks.createDispatch).toHaveBeenCalledWith({ name: "ripgrep" }, expect.anything());
    expect(mocks.closeModal).toHaveBeenCalledTimes(1);
  });

  // ONE list ranked by score, each row carrying its own version.
  it("renders catalog and apt hits in one list, each row carrying its version", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [
        { name: "jq", source: "aqua:jqlang/jq", version: "1.8.1", description: "json" },
        { name: "jq", source: "apt:jq", version: "1.7.1-3", apt: true, description: "distro json" },
      ],
      apt_available: true,
      truncated: false,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    const box = byId("tool-search-results");
    expect(box.querySelectorAll(".tool-hit")).toHaveLength(2);
    // No block heads: the two corpora are one list now.
    expect(box.querySelectorAll(".tool-block-head")).toHaveLength(0);
    const text = box.textContent ?? "";
    // Both versions present: that is why both rows are kept rather than deduped.
    expect(text).toContain("1.8.1");
    expect(text).toContain("1.7.1-3");
    expect(byId("tool-results-count").textContent).toBe("2 shown");
  });

  // Chips on their own line under the name. The name is a DIRECT child of `.tool-hit-text`: through
  // an inline wrapper `.list-row-name`'s ellipsis could never fire.
  it("puts every row's chips in a row of their own, under the name", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "pyright", source: "npm:pyright", version: "1.1.0", lsp: true }],
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    const text = byId("tool-search-results").querySelector(".tool-hit-text");
    const kids = [...(text?.children ?? [])].map((e) => e.className);
    expect(kids).toEqual(["list-row-name", "tool-hit-chips", "tool-hit-desc"]);
    // Every chip is in the chip row, none left beside the name.
    expect(text?.querySelectorAll(".list-row-name .tool-source-chip")).toHaveLength(0);
    expect(
      [...(text?.querySelectorAll(".tool-hit-chips .tool-source-chip") ?? [])].map(
        (e) => e.textContent,
      ),
    ).toEqual(["npm", "1.1.0", "LSP"]);
  });

  // Re-sorts what is in hand; relevance is the server's own order (one scale, aliases server-side).
  it("reorders without a second search, and relevance is the server's own order", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [
        { name: "python3", source: "apt:python3", apt: true },
        { name: "black", source: "aqua:psf/black", description: "Python formatter" },
      ],
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    const names = (): string[] =>
      [...byId("tool-search-results").querySelectorAll(".list-row-name")].map(
        (e) => e.textContent ?? "",
      );
    expect(names()).toEqual(["python3", "black"]);
    const searches = mocks.searchDispatch.mock.calls.length;

    const sort = byId<HTMLSelectElement>("tool-sort");
    sort.value = "name-asc";
    sort.dispatchEvent(new Event("change"));
    expect(names()).toEqual(["black", "python3"]);

    sort.value = "name-desc";
    sort.dispatchEvent(new Event("change"));
    expect(names()).toEqual(["python3", "black"]);

    sort.value = "relevance";
    sort.dispatchEvent(new Event("change"));
    expect(names()).toEqual(["python3", "black"]);
    expect(mocks.searchDispatch.mock.calls.length).toBe(searches);
  });

  // An apt row is not a catalog entry, so the engine has no source to hydrate
  // from and the request must carry it. A catalog row omits it, which is what
  // lets the engine resolve the source it published.
  it("sends the source for an apt hit and omits it for a catalog hit", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "sl", source: "apt:sl", version: "5.02-1", apt: true }],
      apt_available: true,
      truncated: false,
    });
    mocks.createDispatch.mockResolvedValue({ job: { id: "tj-9" } });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    byId("tool-search-results").querySelector<HTMLButtonElement>("button")?.click();
    await flush();
    expect(mocks.createDispatch).toHaveBeenCalledWith(
      { name: "sl", source: "apt:sl" },
      expect.anything(),
    );
  });

  // With apt unavailable no Debian hits come back, so the footer must say why. Read off the FOOTER,
  // outside the capped scroller.
  it("names no cause when the engine states no apt state", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({ results: [], apt_available: false, truncated: false });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    const note = byId("tool-shell-note");
    expect(byId("tool-shell-note-apt").classList.contains("hidden")).toBe(false);
    expect(byId("tool-shell-note-apt").textContent).toBe(
      " Debian packages are not searchable right now.",
    );
    expect(note.textContent ?? "").not.toContain("root");
    // The shell is always the fallback, and it is out of the list entirely.
    expect(note.textContent ?? "").toContain("Install it in the shell");
    expect(byId("tool-search-results").textContent ?? "").not.toContain("Install it in the shell");
  });

  // `indexing` is a PENDING condition: the host has apt and the index is still
  // being read, so the same query answers differently a moment later. A note
  // calling apt unavailable there asserts a permanent state over a transient one.
  it("renders a building index as pending rather than as absent apt", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [],
      apt_available: false,
      apt_state: "indexing",
      truncated: false,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    const apt = byId("tool-shell-note-apt");
    expect(apt.classList.contains("hidden")).toBe(false);
    expect(apt.textContent).toContain("the package index is still loading");
    expect(apt.textContent).toContain("Search again in a moment");
  });

  it("gives the engine's reason when it reports apt unusable", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [],
      apt_available: false,
      apt_state: "unavailable",
      apt_reason: "apt packages need a writable root filesystem",
      truncated: false,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    const apt = byId("tool-shell-note-apt");
    expect(apt.classList.contains("hidden")).toBe(false);
    expect(apt.textContent).toBe(
      " Debian packages are not searchable here: apt packages need a writable root filesystem.",
    );
  });

  it("names the host when the engine reports apt unusable with no reason", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [],
      apt_available: false,
      apt_state: "unavailable",
      truncated: false,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();

    const apt = byId("tool-shell-note-apt");
    expect(apt.classList.contains("hidden")).toBe(false);
    expect(apt.textContent).toBe(
      " Debian packages are not searchable here: this host has no usable apt.",
    );
  });

  // The caveat is a fact about the RESULT SET, so an available-apt search has to
  // take it back down: a footer is permanent, so a one-way write would leave the
  // claim standing over a search that contradicts it.
  it("drops the apt caveat again once apt is available", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({ results: [], apt_available: false, truncated: false });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    expect(byId("tool-shell-note-apt").classList.contains("hidden")).toBe(false);

    mocks.searchDispatch.mockResolvedValue({
      results: [],
      apt_available: true,
      apt_state: "available",
      truncated: false,
    });
    const input = byId<HTMLInputElement>("tool-search");
    input.value = "sl";
    byId<HTMLButtonElement>("tool-search-btn").click();
    await flush();
    const apt = byId("tool-shell-note-apt");
    expect(apt.classList.contains("hidden")).toBe(true);
    // The claim is retracted rather than merely hidden, so a stylesheet that
    // stopped honouring `.hidden` could not leave a false sentence on screen.
    expect(apt.textContent).toBe("");
  });

  // An engine that states no matched count can say a block was cut and nothing
  // about how many rows were cut from it, so the readout keeps the bare count
  // plus the cut. An uncut reply keeps the bare count alone.
  it("keeps the bare count when no block was cut", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "go", source: "aqua:golang/go", version: "1.27.1" }],
      apt_available: true,
      truncated: false,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    expect(byId("tool-results-count").textContent).toBe("1 shown");
  });

  it("states the cut in the readout when a block was cut to its cap", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "go", source: "aqua:golang/go", version: "1.27.1" }],
      apt_available: true,
      truncated: true,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    expect(byId("tool-results-count").textContent).toBe(
      "1 shown. More matched than shown, so narrow the query to see the rest",
    );
  });

  // With the count stated the cut gets a denominator, which is the fact that
  // tells a reader whether narrowing is worth the effort: "more matched than
  // shown" reads the same for 2 and for 6,627.
  it("prints the denominator when the engine reports how many matched", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "python3", source: "apt:python3", apt: true }],
      apt_available: true,
      apt_state: "available",
      matched: 6627,
      truncated: true,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    expect(byId("tool-results-count").textContent).toBe(
      "1 of 6627 shown, narrow the query to see the rest",
    );
  });

  // The count is judged over the blocks the reply HOLDS, so equal counts mean
  // nothing was cut and the readout must not claim a cut it can see is absent.
  it("keeps the bare count when the stated count equals what is shown", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "jq", source: "aqua:jqlang/jq" }],
      apt_available: true,
      apt_state: "available",
      matched: 1,
      truncated: false,
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    expect(byId("tool-results-count").textContent).toBe("1 shown");
  });

  // A failed fetch is a different answer from an empty one: "no matches" tells
  // the reader the tool does not exist, when the engine was never asked.
  it("reports a failed search as a failure rather than as no matches", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue(null);
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    expect(byId("tool-search-results").querySelector(".list-empty")?.textContent).toBe(
      "Could not search",
    );
    expect(byId("tool-results-count").textContent).toBe("");
  });

  it("reports no matches as a complete answer when every source was read", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({ results: [], apt_available: true, truncated: false });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    byId<HTMLInputElement>("tool-search").value = "zzqq";
    byId<HTMLButtonElement>("tool-search-btn").click();
    await flush();
    expect(byId("tool-search-results").querySelector(".list-empty")?.textContent).toBe(
      "No matches",
    );
  });

  // With apt unavailable the engine never consulted the host's package index,
  // so an empty answer covers one corpus of two and must say so.
  it("says the search was incomplete when the package index could not be read", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({ results: [], apt_available: false, truncated: false });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    byId<HTMLInputElement>("tool-search").value = "zzqq";
    byId<HTMLButtonElement>("tool-search-btn").click();
    await flush();
    expect(byId("tool-search-results").querySelector(".list-empty")?.textContent).toBe(
      "No matches, but not everything was searched",
    );
  });

  // An empty query is a browse of the featured set, not a search, so its
  // no-rows sentence is not a search answer and keeps its own words.
  it("keeps the browse sentence for an empty query with nothing left to feature", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({ results: [], apt_available: true, truncated: false });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    expect(byId("tool-search-results").querySelector(".list-empty")?.textContent).toBe(
      "Everything featured is already installed. Search by name.",
    );
  });

  // Button and Enter CANCEL the pending debounce rather than racing a second identical query.
  it("searches on the button and on Enter, once per gesture", async () => {
    useSteppableClock();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({ results: [] });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    const opening = mocks.searchDispatch.mock.calls.length;

    const input = byId<HTMLInputElement>("tool-search");
    input.value = "ripgrep";
    input.dispatchEvent(new Event("input"));
    byId<HTMLButtonElement>("tool-search-btn").click();
    await flush();
    expect(mocks.searchDispatch).toHaveBeenLastCalledWith({ q: "ripgrep" });
    expect(mocks.searchDispatch.mock.calls.length).toBe(opening + 1);

    input.value = "terraform";
    input.dispatchEvent(new Event("input"));
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", cancelable: true }));
    await flush();
    expect(mocks.searchDispatch).toHaveBeenLastCalledWith({ q: "terraform" });
    expect(mocks.searchDispatch.mock.calls.length).toBe(opening + 2);

    // The debounce is still armed for the plain typing path; neither gesture
    // left a trailing timer behind that would fire a third query.
    await vi.runAllTimersAsync();
    expect(mocks.searchDispatch.mock.calls.length).toBe(opening + 2);
  });
});

describe("job following over SSE", () => {
  it("streams output lines for the followed job and refreshes on state changes", () => {
    initWith(listWith([tool({ name: "gh" })]));
    const changed = mocks.sseHandlers.get("tool_job_changed");
    const output = mocks.sseHandlers.get("tool_job_output");
    expect(changed).toBeDefined();
    expect(output).toBeDefined();

    const loadsBefore = mocks.loadDispatch.mock.calls.length;
    changed?.("", { job: { id: "tj-9", kind: "install", names: ["gh"], state: "running" } });
    expect(mocks.rollingClear).toHaveBeenCalled();
    expect(mocks.rollingAppend).toHaveBeenCalledWith("running: install gh");
    expect(mocks.loadDispatch.mock.calls.length).toBe(loadsBefore + 1);

    output?.("", { job_id: "tj-9", lines: ["a", "b"] });
    expect(mocks.rollingAppend).toHaveBeenCalledWith("a");
    expect(mocks.rollingAppend).toHaveBeenCalledWith("b");

    // Lines for another job are ignored.
    mocks.rollingAppend.mockClear();
    output?.("", { job_id: "tj-other", lines: ["nope"] });
    expect(mocks.rollingAppend).not.toHaveBeenCalled();

    changed?.("", { job: { id: "tj-9", kind: "install", names: ["gh"], state: "done" } });
    expect(mocks.rollingAppend).toHaveBeenCalledWith("✓ install gh finished");
  });

  it("resumes a running job's output tail on load", async () => {
    const job: Job = { id: "tj-boot", kind: "sync", state: "running", created_at: 1 };
    mocks.jobsDispatch.mockResolvedValue({
      active: { ...job, output_tail: ["line1", "line2"] },
    });
    initWith(listWith([tool({ name: "gh" })], job));
    await flush();
    expect(mocks.jobsDispatch).toHaveBeenCalled();
    expect(mocks.rollingAppend).toHaveBeenCalledWith("line1");
    expect(mocks.rollingAppend).toHaveBeenCalledWith("line2");
  });
});

describe("a feature banner's install", () => {
  const started = (id: string): { outcome: Promise<unknown> } => ({
    outcome: Promise.resolve({ status: "success", value: { job: { id } } }),
  });

  it("settles a job the server no longer knows after a reconnect", async () => {
    mocks.ensureDispatch.mockReturnValue(started("tj-old"));
    mocks.jobsDispatch.mockResolvedValue({ recent: [] });
    const result = installToolAndWait("node", () => undefined);
    await flush();

    mocks.sseHandlers.get("connected")?.("", {});
    const r = await result;

    expect(r.ok).toBe(false);
    expect(r.error).toContain("installs it again by itself");
  });

  it("settles from the jobs list when a reconnect lost the terminal event", async () => {
    mocks.ensureDispatch.mockReturnValue(started("tj-7"));
    mocks.jobsDispatch.mockResolvedValue({
      recent: [{ id: "tj-7", kind: "install", state: "done", created_at: 1 }],
    });
    const result = installToolAndWait("node", () => undefined);
    await flush();

    mocks.sseHandlers.get("connected")?.("", {});

    expect(await result).toEqual({ ok: true });
  });

  it("keeps waiting after a reconnect while the job is still active", async () => {
    mocks.ensureDispatch.mockReturnValue(started("tj-8"));
    mocks.jobsDispatch.mockResolvedValue({
      active: { id: "tj-8", kind: "install", state: "running", created_at: 1 },
      recent: [],
    });
    const result = installToolAndWait("node", () => undefined);
    await flush();
    mocks.sseHandlers.get("connected")?.("", {});
    await flush();

    mocks.sseHandlers.get("tool_job_changed")?.("", {
      job: { id: "tj-8", kind: "install", state: "failed", error: "exit 1" },
    });

    expect(await result).toEqual({ ok: false, error: "exit 1" });
  });

  it("keeps waiting after a reconnect while its job is queued behind another", async () => {
    mocks.ensureDispatch.mockReturnValue(started("tj-9"));
    mocks.jobsDispatch.mockResolvedValue({
      active: { id: "tj-other", kind: "update", state: "running", created_at: 1 },
      recent: [],
    });
    const result = installToolAndWait("node", () => undefined);
    await flush();
    mocks.sseHandlers.get("connected")?.("", {});
    await flush();

    mocks.sseHandlers.get("tool_job_changed")?.("", {
      job: { id: "tj-9", kind: "install", state: "done" },
    });

    expect(await result).toEqual({ ok: true });
  });

  it("settles a job missing once the jobs ahead of it finish", async () => {
    mocks.ensureDispatch.mockReturnValue(started("tj-lost"));
    mocks.jobsDispatch.mockResolvedValue({
      active: { id: "tj-boot", kind: "reconcile", state: "running", created_at: 1 },
      recent: [],
    });
    const result = installToolAndWait("node", () => undefined);
    await flush();
    mocks.sseHandlers.get("connected")?.("", {});
    await flush();

    mocks.jobsDispatch.mockResolvedValue({
      recent: [{ id: "tj-boot", kind: "reconcile", state: "done", created_at: 1 }],
    });
    mocks.sseHandlers.get("tool_job_changed")?.("", {
      job: { id: "tj-boot", kind: "reconcile", state: "done" },
    });
    const r = await result;

    expect(r.ok).toBe(false);
    expect(r.error).toContain("installs it again by itself");
  });

  it("checks the jobs list when a reconnect came before the job id", async () => {
    let accept: (v: unknown) => void = () => undefined;
    mocks.ensureDispatch.mockReturnValue({
      outcome: new Promise((resolve) => {
        accept = resolve;
      }),
    });
    mocks.jobsDispatch.mockResolvedValue({
      recent: [{ id: "tj-10", kind: "install", state: "done", created_at: 1 }],
    });
    const result = installToolAndWait("node", () => undefined);
    await flush();
    mocks.sseHandlers.get("connected")?.("", {});
    accept({ status: "success", value: { job: { id: "tj-10" } } });

    const r = await Promise.race([
      result,
      new Promise((resolve) => setTimeout(() => resolve("pending"), 50)),
    ]);

    expect(r).toEqual({ ok: true });
  });

  it("says GitHub's rate limit stopped the request", async () => {
    mocks.ensureDispatch.mockReturnValue({
      outcome: Promise.resolve({
        status: "error",
        error: {
          message: "GitHub API rate limit exceeded",
          code: "forge_rate_limited",
          cause: {
            code: "forge_rate_limited",
            rate_limit: { family: "github", authenticated: false },
          },
        },
      }),
    });

    const r = await installToolAndWait("node", () => undefined);

    expect(r).toEqual({
      ok: false,
      error:
        "GitHub's limit for requests without an account was reached. Connecting a GitHub account raises it.",
    });
  });
});

describe("GitHub's rate limit", () => {
  const RESET = Date.UTC(2026, 9, 5, 21, 30);
  // A fresh id per case: the panel is a module singleton that reports each job once.
  const limited = (authenticated: boolean, id: string): { job: Job } => ({
    job: {
      id,
      kind: "update",
      state: "failed",
      created_at: 1,
      error: "GitHub API rate limit reached for unauthenticated requests",
      error_code: "forge_rate_limited",
      rate_limit: { family: "github", authenticated, reset_at: RESET },
    },
  });

  it("tells a job without an account to connect one, with a door to Settings -> Integrations", async () => {
    initWith(listWith([tool({ name: "gh" })]));
    mocks.sseHandlers.get("tool_job_changed")?.("", limited(false, "tj-rl-anon"));

    const text =
      "GitHub's limit for requests without an account was reached. Connecting a GitHub account raises it.";
    expect(mocks.rollingAppend).toHaveBeenCalledWith(`✗ update failed: ${text}`);
    expect(mocks.toastWithAction).toHaveBeenCalledTimes(1);
    const [message, action] = mocks.toastWithAction.mock.calls[0] as [
      string,
      { label: string; onClick: () => void },
    ];
    expect(message).toBe(text);
    expect(action.label).toBe("Connect GitHub");
    expect(vi.mocked(openSettingsView)).not.toHaveBeenCalled();
    action.onClick();
    await vi.waitFor(() => {
      expect(vi.mocked(openSettingsView)).toHaveBeenCalledExactlyOnceWith("integrations");
    });
    expect(mocks.openGitView).not.toHaveBeenCalled();
  });

  it("tells a job with an account when the limit resets, on the local clock", () => {
    initWith(listWith([tool({ name: "gh" })]));
    mocks.sseHandlers.get("tool_job_changed")?.("", limited(true, "tj-rl-auth"));

    const clock = formatClock(RESET);
    expect(mocks.toastError).toHaveBeenCalledWith(
      `GitHub's rate limit was reached. It resets at ${clock}.`,
    );
    expect(mocks.toastWithAction).not.toHaveBeenCalled();
  });

  it("reports one job once however many frames repeat it", () => {
    initWith(listWith([tool({ name: "gh" })]));
    const changed = mocks.sseHandlers.get("tool_job_changed");
    changed?.("", limited(false, "tj-rl-repeat"));
    changed?.("", limited(false, "tj-rl-repeat"));
    expect(mocks.toastWithAction).toHaveBeenCalledTimes(1);
  });

  it("raises no notice for any other failure", () => {
    initWith(listWith([tool({ name: "gh" })]));
    mocks.sseHandlers.get("tool_job_changed")?.("", {
      job: {
        id: "tj-x",
        kind: "install",
        names: ["gh"],
        state: "failed",
        created_at: 1,
        error: "boom",
      },
    });
    expect(mocks.rollingAppend).toHaveBeenCalledWith("✗ install gh failed: boom");
    expect(mocks.toastWithAction).not.toHaveBeenCalled();
    expect(mocks.toastError).not.toHaveBeenCalled();
  });

  it("reports an Add the limit refused before any job, and keeps other Add failures' wording", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "ripgrep", source: "aqua:BurntSushi/ripgrep" }],
    });
    mocks.createDispatch.mockResolvedValue(null);
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    byId("tool-search-results")
      .querySelector<HTMLButtonElement>('button[aria-label="Install ripgrep"]')
      ?.click();
    await flush();

    const opts = mocks.createDispatch.mock.calls[0]?.[1] as { onError: (e: unknown) => void };
    opts.onError({
      message: "GitHub API rate limit reached",
      status: 503,
      code: "forge_rate_limited",
      cause: {
        error: "x",
        code: "forge_rate_limited",
        rate_limit: { family: "github", authenticated: false, reset_at: RESET },
      },
    });
    expect(mocks.toastWithAction).toHaveBeenCalledWith(
      "GitHub's limit for requests without an account was reached. Connecting a GitHub account raises it.",
      expect.objectContaining({ label: "Connect GitHub" }),
    );

    opts.onError({ message: "no such tool", status: 404, code: "not_found" });
    expect(mocks.toastError).toHaveBeenCalledWith("Could not add tool: no such tool");
  });

  // An account does not raise GitHub's secondary limit, so no notice offers one.
  it("tells a job a secondary limit refused when to retry, with no door to Integrations", () => {
    initWith(listWith([tool({ name: "gh" })]));
    const { job } = limited(false, "tj-rl-secondary");
    mocks.sseHandlers.get("tool_job_changed")?.("", {
      job: {
        ...job,
        rate_limit: { family: "github", authenticated: false, secondary: true, reset_at: RESET },
      },
    });

    const clock = formatClock(RESET);
    const text = `GitHub's secondary rate limit was reached. Try again after ${clock}.`;
    expect(mocks.rollingAppend).toHaveBeenCalledWith(`✗ update failed: ${text}`);
    expect(mocks.toastError).toHaveBeenCalledWith(text);
    expect(mocks.toastWithAction).not.toHaveBeenCalled();
  });

  it("tells an Add a secondary limit refused when to retry, with no door to Integrations", async () => {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: [{ name: "ripgrep", source: "aqua:BurntSushi/ripgrep" }],
    });
    mocks.createDispatch.mockResolvedValue(null);
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    byId("tool-search-results")
      .querySelector<HTMLButtonElement>('button[aria-label="Install ripgrep"]')
      ?.click();
    await flush();

    const opts = mocks.createDispatch.mock.calls[0]?.[1] as { onError: (e: unknown) => void };
    opts.onError({
      message: "GitHub API secondary rate limit reached",
      status: 503,
      code: "forge_rate_limited",
      cause: {
        error: "x",
        code: "forge_rate_limited",
        rate_limit: { family: "github", authenticated: false, secondary: true },
      },
    });
    expect(mocks.toastError).toHaveBeenCalledWith(
      "GitHub's secondary rate limit was reached. Try again in a minute.",
    );
    expect(mocks.toastWithAction).not.toHaveBeenCalled();
  });
});

describe("a job-owning pill becomes its own cancel control", () => {
  const live = (id: string, kind: string): unknown => ({
    job: { id, kind, state: "running", created_at: 1 },
  });
  const settled = (id: string, kind: string): unknown => ({
    job: { id, kind, state: "done", created_at: 1 },
  });

  function faceOf(id: string): { label: string; aria: string; tip: string; busy: boolean } {
    const btn = byId<HTMLButtonElement>(id);
    return {
      label: btn.querySelector("span:not(.spinner)")?.textContent ?? "",
      aria: btn.getAttribute("aria-label") ?? "",
      tip: btn.getAttribute("data-tooltip") ?? "",
      busy: btn.classList.contains("is-busy"),
    };
  }

  it("Refresh catalog launches, turns into a spinning Cancel, cancels, and comes back", () => {
    mountToolsDOM();
    initTools();
    const btn = byId<HTMLButtonElement>("tool-catalog-refresh-btn");
    btn.click();
    expect(mocks.refreshCatalogDispatch).toHaveBeenCalledTimes(1);

    const sse = mocks.sseHandlers.get("tool_job_changed");
    expect(sse).toBeDefined();
    sse?.("", live("tj-1", "catalog-refresh"));

    expect(faceOf("tool-catalog-refresh-btn")).toEqual({
      label: "Cancel",
      aria: "Cancel the running catalog refresh",
      // The visible word stays short so the pill does not resize its row; the
      // full meaning reaches a pointer and a screen reader instead.
      tip: "Cancel the running catalog refresh",
      busy: true,
    });
    // Clickable, not disabled: the busy face IS the cancel affordance.
    expect(btn.disabled).toBe(false);
    expect(btn.querySelector(":scope > .spinner")).not.toBeNull();
    // No second Cancel pill beside it, which is the whole point.
    expect(byId("tool-cancel-btn").classList.contains("hidden")).toBe(true);

    btn.click();
    expect(mocks.cancelJobDispatch).toHaveBeenCalledWith({ id: "tj-1" });
    expect(faceOf("tool-catalog-refresh-btn").label).toBe("Cancelling…");
    // A second click does not re-send a cancel already on the wire.
    btn.click();
    expect(mocks.cancelJobDispatch).toHaveBeenCalledTimes(1);
    expect(mocks.refreshCatalogDispatch).toHaveBeenCalledTimes(1);

    sse?.("", settled("tj-1", "catalog-refresh"));
    expect(faceOf("tool-catalog-refresh-btn")).toEqual({
      label: "Refresh catalog",
      aria: "Refresh the tool catalog",
      // Dropped, not left pointing at work that has finished.
      tip: "",
      busy: false,
    });
    btn.click();
    expect(mocks.refreshCatalogDispatch).toHaveBeenCalledTimes(2);
  });

  it("Update all carries the cancel for an update job, per-tool updates included", () => {
    mountToolsDOM();
    initTools();
    const sse = mocks.sseHandlers.get("tool_job_changed");

    sse?.("", { job: { id: "tj-2", kind: "update", names: ["gh"], state: "running" } });
    expect(faceOf("tool-update-btn")).toEqual({
      label: "Cancel",
      aria: "Cancel the running update",
      tip: "Cancel the running update",
      busy: true,
    });
    // The sibling pill is untouched: one kind, one owner.
    expect(faceOf("tool-catalog-refresh-btn").busy).toBe(false);
    expect(byId("tool-cancel-btn").classList.contains("hidden")).toBe(true);

    byId<HTMLButtonElement>("tool-update-btn").click();
    expect(mocks.cancelJobDispatch).toHaveBeenCalledWith({ id: "tj-2" });
    expect(mocks.updateDispatch).not.toHaveBeenCalled();

    sse?.("", { job: { id: "tj-2", kind: "update", names: ["gh"], state: "cancelled" } });
    expect(faceOf("tool-update-btn").label).toBe("Update all");
  });

  it("opens tools.json from the config directory", () => {
    mountToolsDOM();
    initTools();
    byId<HTMLButtonElement>("tool-open-manifest").click();
    expect(mocks.openConfigFile.mock.calls).toEqual([["tools.json"]]);
  });

  it("leaves a reconcile job to the shared Cancel pill, a tools.json save's included", () => {
    mountToolsDOM();
    initTools();
    const sse = mocks.sseHandlers.get("tool_job_changed");

    sse?.("", live("tj-r", "reconcile"));
    expect(byId("tool-cancel-btn").classList.contains("hidden")).toBe(false);
    expect(faceOf("tool-update-btn").busy).toBe(false);
    expect(faceOf("tool-catalog-refresh-btn").busy).toBe(false);

    byId<HTMLButtonElement>("tool-cancel-btn").click();
    expect(mocks.cancelJobDispatch).toHaveBeenCalledWith({ id: "tj-r" });
  });

  it("falls back to the shared Cancel pill for a job no pill owns", () => {
    mountToolsDOM();
    initTools();
    const sse = mocks.sseHandlers.get("tool_job_changed");

    sse?.("", live("tj-3", "install"));
    expect(byId("tool-cancel-btn").classList.contains("hidden")).toBe(false);
    expect(faceOf("tool-update-btn").busy).toBe(false);
    expect(faceOf("tool-catalog-refresh-btn").busy).toBe(false);

    byId<HTMLButtonElement>("tool-cancel-btn").click();
    expect(mocks.cancelJobDispatch).toHaveBeenCalledWith({ id: "tj-3" });

    sse?.("", settled("tj-3", "install"));
    expect(byId("tool-cancel-btn").classList.contains("hidden")).toBe(true);
    // A settled job is not cancellable: the follow target outlives it, the
    // live-job reference does not.
    byId<HTMLButtonElement>("tool-cancel-btn").click();
    expect(mocks.cancelJobDispatch).toHaveBeenCalledTimes(1);
  });

  it("seeds the busy face from a job already running when the panel opens", () => {
    mocks.jobsDispatch.mockResolvedValue(null);
    initWith(
      listWith([tool({ name: "gh" })], {
        id: "tj-boot",
        kind: "update",
        state: "running",
        created_at: 1,
      }),
    );
    expect(faceOf("tool-update-btn").busy).toBe(true);
  });

  it("lets the stream outrank a snapshot that names a job it already finished", () => {
    // Inventory.job is a snapshot and loadToolsList runs once per job event, so a
    // GET issued while a job was queued can resolve after the event that finished
    // it. Adopting it would strand the pill on Cancel forever.
    mountToolsDOM();
    initTools();
    mocks.sseHandlers.get("tool_job_changed")?.("", settled("tj-4", "update"));
    seedLoad(
      listWith([tool({ name: "gh" })], {
        id: "tj-4",
        kind: "update",
        state: "running",
        created_at: 1,
      }),
    );
    loadToolsList();
    expect(faceOf("tool-update-btn").busy).toBe(false);
  });
});

describe("the shipped page declares the ids the Tools panel looks up", () => {
  it("carries the Advanced-configuration controls", () => {
    // mountToolsDOM is a fixture, so a rename in the page alone leaves the
    // suite green while byId throws on the reader's first visit.
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    expect(doc.getElementById("tool-open-manifest")).not.toBeNull();
  });

  it("carries the language-server filter and its clear control", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    expect(doc.getElementById("tools-lsp-filter")?.classList.contains("hidden")).toBe(true);
    expect(doc.getElementById("tools-lsp-filter-clear")?.tagName).toBe("BUTTON");
  });
});

describe("the language-server view", () => {
  const names = (): string[] =>
    [...document.querySelectorAll("#tools-list .list-row-name")].map((n) => n.textContent ?? "");

  it("opens Settings > Tools listing only language servers until Show all tools", async () => {
    initWith(
      listWith([
        tool({ name: "gh" }),
        tool({ name: "gopls", lsp: true }),
        tool({ name: "pyright", lsp: true, installed: false, disabled: true }),
      ]),
    );
    onTestFinished(() => {
      byId("tools-lsp-filter-clear").click();
    });
    await showLanguageServers();
    expect(vi.mocked(openSettingsView)).toHaveBeenCalledWith("tools");
    expect(names()).toEqual(["gopls", "pyright"]);
    expect(byId("tools-lsp-filter").classList.contains("hidden")).toBe(false);
    expect(byId("tools-list").textContent).not.toContain("built into the image");

    byId("tools-lsp-filter-clear").click();
    expect(names()).toEqual(["gh", "gopls", "pyright", "git"]);
    expect(byId("tools-lsp-filter").classList.contains("hidden")).toBe(true);
  });

  it("keeps the narrowed view across a job-driven refetch", async () => {
    initWith(listWith([tool({ name: "gh" }), tool({ name: "gopls", lsp: true })]));
    onTestFinished(() => {
      byId("tools-lsp-filter-clear").click();
    });
    await showLanguageServers();
    mocks.sseHandlers.get("tool_job_changed")?.("", { job: { id: "tj-1", state: "done" } });
    expect(names()).toEqual(["gopls"]);
  });

  it("says how to find one when the list holds no language server", async () => {
    initWith(listWith([tool({ name: "gh" })]));
    onTestFinished(() => {
      byId("tools-lsp-filter-clear").click();
    });
    await showLanguageServers();
    expect(byId("tools-list").textContent).toBe(
      "No language servers in your list. Add tool finds one: search for the language, such as Go or Python.",
    );
  });
});

describe("inventory listeners", () => {
  it("hear every read, and null for a failed one", () => {
    const heard: (Inventory | null)[] = [];
    const data = listWith([tool({ name: "gopls", lsp: true })]);
    seedLoad(data);
    initTools();
    const off = onToolInventory((inv) => heard.push(inv));
    onTestFinished(off);
    refreshToolInventory();
    failLoad({ message: "upstream exploded", status: 500 });
    loadToolsList();
    expect(heard).toEqual([data, null]);
    expect(mocks.catalogInfoDispatch).toHaveBeenCalledTimes(1);
  });
});

describe("catalog refresh UI", () => {
  it("renders the freshness line with catalog age and the failure suffix", async () => {
    mountToolsDOM();
    initTools();
    mocks.catalogInfoDispatch.mockImplementation(
      (_arg: unknown, opts?: { onSuccess?: (info: unknown) => void }) => {
        opts?.onSuccess?.({
          entries: 716,
          refs: { mise: "v2026.7.11", aqua: "v4.541.0" },
          generated: new Date(Date.now() - 3 * 3600 * 1000).toISOString(),
          source: "remote",
          url: "https://example.invalid/tool-catalog.json",
          fetched_at: Date.now() - 60 * 1000,
          last_error: "fetch catalog: boom",
          scheduled: true,
        });
        return Promise.resolve(null);
      },
    );
    loadToolsList();
    await Promise.resolve();
    const meta = byId<HTMLParagraphElement>("tool-catalog-meta");
    expect(meta.classList.contains("hidden")).toBe(false);
    expect(meta.textContent).toContain("716 tools");
    expect(meta.textContent).toContain("aqua v4.541.0 + mise v2026.7.11");
    expect(meta.textContent).toContain("compiled 3 hours ago");
    expect(meta.textContent).toContain("checked 1 minute ago");
    expect(meta.textContent).toContain("auto-refresh on");
    expect(meta.textContent).toContain("last refresh failed");
  });

  it("shows auto-refresh off when the schedule is disabled", async () => {
    mountToolsDOM();
    initTools();
    mocks.catalogInfoDispatch.mockImplementation(
      (_arg: unknown, opts?: { onSuccess?: (info: unknown) => void }) => {
        opts?.onSuccess?.({
          entries: 716,
          source: "baked",
          url: "https://example.invalid/tool-catalog.json",
          scheduled: false,
        });
        return Promise.resolve(null);
      },
    );
    loadToolsList();
    await Promise.resolve();
    const meta = byId<HTMLParagraphElement>("tool-catalog-meta");
    expect(meta.textContent).toContain("auto-refresh off");
  });
});

// ---------------------------------------------------------------------------
// Reconcile list keys (keyenc `join`). Already injective (names are validated colon-free and
// unique); pinned so a loosened component cannot reintroduce ambiguity, which would REMOUNT a row.
// ---------------------------------------------------------------------------

describe("tools list keys", () => {
  function keyFor(name: string): string {
    return rowFor(name)?.getAttribute(KEY_ATTR) ?? "";
  }

  it("emits verbatim components for ordinary tool rows", () => {
    initWith(listWith([tool({ name: "gh", latest: "2.97.0", pin: true })]));
    // Twelve components: marker, name, version, latest, installed, installing,
    // pin, disabled, dependents, checksum, essential, error-state.
    expect(keyFor("gh")).toBe("tool:gh:1.0.0:2.97.0:true:false:true:false:::false:ok");
    expect(split(keyFor("gh"))).toHaveLength(12);
  });

  it("keys the dependents set so a pre-flight cannot read a stale row", () => {
    // The disable/remove pre-flight reads the row's captured ToolInfo, and
    // enabling a dependent elsewhere changes this set without touching any
    // other component. Out of the key, the row would never remount.
    initWith(listWith([tool({ name: "java", dependents: ["jdtls", "kotlin-ls"] })]));
    expect(split(keyFor("java"))[8]).toBe("jdtls,kotlin-ls");
  });

  it("keys the label and system branches in their own namespaces", () => {
    initWith(listWith([tool({ name: "gh" })]));
    expect(keyFor("git")).toBe("sys:git");
    const label = document.querySelector<HTMLElement>("#tools-list .list-group-label");
    expect(label?.getAttribute(KEY_ATTR)).toBe(join("label", "built into the image"));
  });

  it("escapes a component that carries the separator instead of shifting the split", () => {
    // A colon in a version string would add a component under a plain join; escaped,
    // the key still splits into exactly twelve.
    initWith(listWith([tool({ name: "odd", version: "1.0:beta" })]));
    const key = keyFor("odd");
    expect(key).toContain("1.0\\:beta");
    expect(split(key)).toEqual([
      "tool",
      "odd",
      "1.0:beta",
      "",
      "true",
      "false",
      "false",
      "false",
      "",
      "",
      "false",
      "ok",
    ]);
  });

  it("keeps a missing optional field distinct from a name that mimics it", () => {
    // Two rows whose OLD keys ("tool:a:1.0.0:..." shapes) are distinguished
    // only because each component boundary is now unforgeable.
    initWith(listWith([tool({ name: "a", version: "1.0.0:2.0.0" }), tool({ name: "b" })]));
    expect(keyFor("a")).not.toBe(keyFor("b"));
    expect(split(keyFor("a"))[2]).toBe("1.0.0:2.0.0");
  });
});

// ---------------------------------------------------------------------------
// Pre-bundled rows, and the honesty chips.
// ---------------------------------------------------------------------------

describe("pre-bundled tools", () => {
  function labels(): string[] {
    return [...document.querySelectorAll<HTMLElement>("#tools-list .list-group-label")].map(
      (e) => e.textContent ?? "",
    );
  }

  it("groups an essential entry ahead of the ones the user added, labelling both", () => {
    initWith(listWith([tool({ name: "ripgrep" }), tool({ name: "gh", essential: true })]));
    expect(labels()).toEqual([
      "pre-bundled, kept current by the catalog",
      "added by you",
      "built into the image",
    ]);
    const names = [...document.querySelectorAll<HTMLElement>("#tools-list .list-row-name")].map(
      (e) => e.textContent ?? "",
    );
    // gh is second in the inventory and first on screen.
    expect(names.slice(0, 2)).toEqual(["gh", "ripgrep"]);
  });

  it("labels nothing when nothing is essential", () => {
    initWith(listWith([tool({ name: "ripgrep" })]));
    expect(labels()).toEqual(["built into the image"]);
  });

  it("offers no remove control on an essential row, but keeps the switch", () => {
    initWith(listWith([tool({ name: "gh", essential: true })]));
    const row = rowFor("gh");
    expect(row?.querySelector('[aria-label="Remove gh"]')).toBeNull();
    expect(row?.querySelector(".tool-toggle")).not.toBeNull();
    // The box is reserved so the switch column does not step between groups,
    // and the ghost is out of the accessibility tree.
    const ghost = row?.querySelector(".list-row-btn-ghost");
    expect(ghost).not.toBeNull();
    expect(ghost?.getAttribute("aria-hidden")).toBe("true");
    expect(ghost?.tagName).toBe("SPAN");
  });

  it("keeps the remove control on a row the user added", () => {
    initWith(listWith([tool({ name: "ripgrep" })]));
    const row = rowFor("ripgrep");
    expect(row?.querySelector('[aria-label="Remove ripgrep"]')).not.toBeNull();
    expect(row?.querySelector(".list-row-btn-ghost")).toBeNull();
  });
});

// ---------------------------------------------------------------------------
// The apt group: Debian packages the engine does not manage.
// ---------------------------------------------------------------------------

describe("unmanaged apt packages", () => {
  /** The read-only rows, minus the system group's own (`git`, from listWith). */
  function aptRows(): string[] {
    return [...document.querySelectorAll<HTMLElement>("#tools-list .list-row-system")]
      .map((r) => r.querySelector(".list-row-name")?.textContent ?? "")
      .filter((n) => n !== "git");
  }

  function rowFor(name: string): HTMLElement | undefined {
    return [...document.querySelectorAll<HTMLElement>("#tools-list .list-row")].find(
      (r) => r.querySelector(".list-row-name")?.textContent === name,
    );
  }

  it("lists them under their own label, with the version and an apt chip", () => {
    initWith({
      ...listWith([tool({ name: "ripgrep" })]),
      apt_packages: [
        { name: "gcc", version: "4:14.2.0-1" },
        { name: "libc6-dev", version: "2.41-12" },
      ],
    });
    const labels = [...document.querySelectorAll<HTMLElement>("#tools-list .list-group-label")].map(
      (e) => e.textContent ?? "",
    );
    expect(labels).toContain("installed with apt, outside the engine");
    expect(aptRows()).toEqual(["gcc", "libc6-dev"]);

    const gcc = rowFor("gcc");
    expect(gcc?.querySelector(".tool-source-chip")?.textContent).toBe("apt");
    expect(gcc?.textContent).toContain("4:14.2.0-1");
    // Read-only, and asserted rather than assumed: no manifest row stands
    // behind one, so the engine can neither update it nor prove nothing else
    // needs it. A control here would offer an action that cannot be honoured.
    expect(gcc?.querySelector("button")).toBeNull();
    expect(gcc?.querySelector("input")).toBeNull();
  });

  it("renders no group when the engine could not answer, and none when it answered empty", () => {
    // Absent and empty mean different things — apt is not this host's package
    // manager or the enumeration failed, against nothing unmanaged is installed
    // — and this is the one place the distinction does not reach the reader.
    initWith(listWith([tool({ name: "ripgrep" })]));
    expect(aptRows()).toEqual([]);
    initWith({ ...listWith([tool({ name: "ripgrep" })]), apt_packages: [] });
    expect(aptRows()).toEqual([]);
  });
});

describe("row honesty chips", () => {
  function chips(name: string): string[] {
    return [...(rowFor(name)?.querySelectorAll<HTMLElement>(".tool-source-chip") ?? [])].map(
      (e) => e.textContent ?? "",
    );
  }

  it("chips an apt row, and reads the source rather than the checksum", () => {
    initWith(listWith([tool({ name: "gcc", source: "apt:gcc" })]));
    expect(chips("gcc")).toEqual(["apt"]);
  });

  it("chips a hand-installed row, replacing updateOne's silence", () => {
    initWith(listWith([tool({ name: "codeql", source: "manual" })]));
    expect(chips("codeql")).toEqual(["self-managed"]);
  });

  it("chips an unverified download and says nothing about a verified one", () => {
    initWith(
      listWith([
        tool({ name: "node", checksum: "unverified" }),
        tool({ name: "ripgrep", checksum: "verified" }),
      ]),
    );
    expect(chips("node")).toEqual(["no checksum"]);
    expect(chips("ripgrep")).toEqual([]);
  });

  it("says nothing for a package-manager source, which reports no checksum at all", () => {
    initWith(listWith([tool({ name: "prettier", source: "npm:prettier" })]));
    expect(chips("prettier")).toEqual([]);
  });

  it("keeps the LSP badge alongside an honesty chip", () => {
    initWith(listWith([tool({ name: "gopls", lsp: true, checksum: "unverified" })]));
    expect(chips("gopls")).toEqual(["LSP", "no checksum"]);
  });
});

// ---------------------------------------------------------------------------
// Real-layout guards against the shipped stylesheet: both defects were geometry.
// ---------------------------------------------------------------------------

describe("a capped result list never shrinks a row below its content", () => {
  let style: HTMLStyleElement;

  beforeAll(() => {
    style = mountAppCSS();
  });

  afterAll(() => {
    style.remove();
  });

  /** Enough hits to overflow `.tool-search-results`' 17rem cap, each with the
   *  three-line body a real hit renders (name, chips, description). Below the cap
   *  there is no shrink pressure and the defect cannot appear. */
  async function overflowingResults(n: number): Promise<HTMLElement[]> {
    initWith(listWith([]));
    mocks.searchDispatch.mockResolvedValue({
      results: Array.from({ length: n }, (_v, i) => ({
        name: `tool-number-${String(i)}`,
        source: "aqua:owner/repo",
        version: "1.2.3",
        lsp: true,
        description: "A representative catalog description for this entry",
      })),
    });
    byId<HTMLButtonElement>("tool-add-btn").click();
    await flush();
    return [...byId("tool-search-results").querySelectorAll<HTMLElement>(".tool-hit")];
  }

  it("gives every row a box at least as tall as what it paints", async () => {
    const rows = await overflowingResults(12);
    expect(rows).toHaveLength(12);

    for (const row of rows) {
      // `.list-row`'s `min-block-size` REPLACES the automatic minimum, so without `flex-shrink: 0` the
      // row collapses to that floor and paints over the rows below.
      expect(
        row.clientHeight,
        `${row.textContent ?? ""} overflows its own box by ${String(row.scrollHeight - row.clientHeight)}px`,
      ).toBeGreaterThanOrEqual(row.scrollHeight);

      // The same fact from the paint side: no child may cross the row's edge.
      const box = row.getBoundingClientRect();
      for (const kid of row.children) {
        const k = kid.getBoundingClientRect();
        expect(k.bottom, `${kid.className} paints below its row`).toBeLessThanOrEqual(
          box.bottom + 0.5,
        );
        expect(k.top, `${kid.className} paints above its row`).toBeGreaterThanOrEqual(
          box.top - 0.5,
        );
      }
    }
  });

  it("still honours the 17rem cap, so the fix is the row and not the scroller", async () => {
    const rows = await overflowingResults(12);
    const box = byId("tool-search-results");

    // 272px is 17rem. The container is what scrolls; the rows keep their height.
    expect(box.clientHeight).toBeLessThanOrEqual(273);
    expect(box.scrollHeight).toBeGreaterThan(box.clientHeight);
    const total = rows.reduce((sum, r) => sum + r.getBoundingClientRect().height, 0);
    expect(total).toBeGreaterThan(box.clientHeight);
  });
});

describe("an installed row measures the same whether or not it carries a badge", () => {
  let style: HTMLStyleElement;

  beforeAll(() => {
    style = mountAppCSS();
  });

  afterAll(() => {
    style.remove();
    document.documentElement.removeAttribute("data-pointer");
  });

  /** One row that earns a chip and one that earns none, rendered by the real
   *  row builder. `apt` is the cheapest chip to provoke; a plain aqua source with
   *  a verified checksum earns nothing. */
  function twoRows(): { badged: HTMLElement; plain: HTMLElement } {
    initWith(
      listWith([
        tool({ name: "gcc", source: "apt:gcc" }),
        tool({ name: "ripgrep", checksum: "verified" }),
      ]),
    );
    const badged = rowFor("gcc");
    const plain = rowFor("ripgrep");
    expect(badged?.querySelector(".tool-source-chip")).not.toBeNull();
    expect(plain?.querySelector(".tool-source-chip")).toBeNull();
    if (badged === null || plain === null) {
      throw new Error("both rows must render");
    }
    return { badged, plain };
  }

  // Under a finger too: the row's 24px actions leave no second line's slack in its 44px floor.
  it.each(["fine", "coarse"] as const)(
    "keeps the chip inline with the name on a %s pointer",
    (tier) => {
      document.documentElement.dataset["pointer"] = tier;
      const { badged, plain } = twoRows();

      // The wrap was an unconditional flex COLUMN, so the chip took its own line
      // and added 20-22px to every badged row — the reported ragged column.
      const name = badged.querySelector<HTMLElement>(".list-row-name");
      const chip = badged.querySelector<HTMLElement>(".tool-source-chip");
      expect(name).not.toBeNull();
      expect(chip).not.toBeNull();
      const nameBox = name?.getBoundingClientRect();
      const chipBox = chip?.getBoundingClientRect();
      // The chip's font is smaller, so the two tops never align and their gap is a
      // font-stack property; a chip on the name's line starts before that line ends.
      expect(chipBox?.top, "the chip shares the name's line").toBeLessThan(nameBox?.bottom ?? 0);
      expect(chipBox?.left, "the chip sits after the name").toBeGreaterThan(nameBox?.right ?? 0);

      expect(badged.getBoundingClientRect().height).toBeCloseTo(
        plain.getBoundingClientRect().height,
        1,
      );
    },
  );

  it("centres a chipless row's text in the floored box", () => {
    document.documentElement.dataset["pointer"] = "coarse";
    const { plain } = twoRows();
    const row = plain.getBoundingClientRect();
    const name = plain.querySelector<HTMLElement>(".list-row-name")?.getBoundingClientRect();
    const above = (name?.top ?? 0) - row.top;
    const below = row.bottom - (name?.bottom ?? 0);
    expect(Math.abs(above - below), "the label is vertically centred").toBeLessThanOrEqual(1);
  });
});

describe("a failed install's error text sits in the name's column", () => {
  let style: HTMLStyleElement;

  beforeAll(() => {
    style = mountAppCSS();
  });

  afterAll(() => {
    style.remove();
    document.documentElement.removeAttribute("data-pointer");
  });

  /** The engine's own shape: one path-shaped token after another, none of them
   *  offering a break, longer than any settings column. */
  const LAST_ERROR =
    "declared file prometheus-3.14.0.linux-amd64/prometheus missing after extract: " +
    "lstat /config/tools/opt/prometheus/3.14.0/prometheus-3.14.0.linux-amd64/prometheus: " +
    "no such file or directory";

  function failedRow(lastError: string): {
    row: HTMLElement;
    name: HTMLElement;
    error: HTMLElement;
  } {
    initWith(listWith([tool({ name: "prometheus", installed: false, last_error: lastError })]));
    const row = rowFor("prometheus");
    const name = row?.querySelector<HTMLElement>(".list-row-name") ?? null;
    const error = row?.querySelector<HTMLElement>(".tool-row-error") ?? null;
    if (row === null || name === null || error === null) {
      throw new Error("the failed row must render its name and its error");
    }
    expect(error.textContent).toBe(lastError);
    return { row, name, error };
  }

  it.each(["fine", "coarse"])("starts the error where the name starts on a %s pointer", (tier) => {
    // The error sits in the name's own column, on the line under it. A SHORT error discriminates: a
    // long one wraps whatever the rule.
    document.documentElement.dataset["pointer"] = tier;
    const { name, error } = failedRow("download failed");
    const n = name.getBoundingClientRect();
    const e = error.getBoundingClientRect();
    expect(
      e.left,
      `${tier}: error at ${String(e.left)} against the name at ${String(n.left)}`,
    ).toBeCloseTo(n.left, 1);
    expect(e.top, `${tier}: the error takes the line under the name`).toBeGreaterThanOrEqual(
      n.bottom,
    );
  });

  it("wraps a path-shaped error inside the row rather than overflowing it", () => {
    document.documentElement.dataset["pointer"] = "fine";
    // Narrow enough that the text cannot fit on one line: without that there is
    // no break to take and the assertion passes for a single long line too.
    byId("tools-list").style.inlineSize = "24rem";
    const { row, error } = failedRow(LAST_ERROR);
    const range = document.createRange();
    range.selectNodeContents(error);
    expect(range.getClientRects().length, "the text broke onto more than one line").toBeGreaterThan(
      1,
    );
    // The INK, not the box: a long path token overflows the error's box while the box stays in the row.
    expect(
      error.scrollWidth,
      `${String(error.scrollWidth)}px of text in a ${String(error.clientWidth)}px box`,
    ).toBeLessThanOrEqual(error.clientWidth + 1);
    expect(error.getBoundingClientRect().right).toBeLessThanOrEqual(
      row.getBoundingClientRect().right + 0.5,
    );
  });
});

describe("the search bar reports that a search is running", () => {
  let style: HTMLStyleElement;

  beforeAll(() => {
    style = mountAppCSS();
  });

  afterAll(() => {
    style.remove();
  });

  const shown = (el: Element | null): boolean =>
    el !== null && getComputedStyle(el).display !== "none";

  it("swaps the magnifier for the app's ring while tools.search is pending", () => {
    initWith(listWith([]));
    const btn = byId<HTMLButtonElement>("tool-search-btn");
    const glyph = btn.querySelector(":scope > svg");
    const spinner = btn.querySelector(":scope > .spinner");

    // Both faces ship in the button, so the swap moves no nodes and cannot resize the row.
    expect(shown(glyph)).toBe(true);
    expect(shown(spinner)).toBe(false);

    // `bindLoadingState` marks the pending button `aria-busy`, which is what shows the ring.
    btn.setAttribute("aria-busy", "true");
    expect(shown(glyph)).toBe(false);
    expect(shown(spinner)).toBe(true);
    expect(getComputedStyle(spinner as Element, "::before").animationName).toBe("vk-spin-rotate");
  });
});
