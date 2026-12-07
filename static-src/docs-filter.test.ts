// The /docs metadata filter: in memory, no request; reaches every string a row renders, never a document body. Its own
// file because `initDocsView` is guarded by a module `inited` flag, so each file needs a fresh module graph.
import { describe, it, expect, vi, beforeAll, afterEach } from "vitest";
import type { PageFind } from "./find-registry.js";
import type { DocsTab } from "./route-path.js";

vi.mock("./toast.js", () => import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock()));
vi.mock("./api-client.js", () => ({
  apiGet: vi.fn(),
  apiGetTyped: vi.fn(),
  apiGetTypedOrError: vi.fn(),
  // Reached through the agent row's Run control; linked, never called.
  apiGetOrError: vi.fn(),
  // mcp-state.js builds one at import, for the Skills tab's MCP rows.
  CancellableSlot: class {
    start(): AbortSignal {
      return new AbortController().signal;
    }
    abort(): void {
      // Nothing is in flight to abort.
    }
  },
}));
// Browser Mode links for real, so a name no case calls must still be present.
vi.mock("./editor-openers.js", () => ({
  openFile: vi.fn(),
  openFileDiff: undefined,
  openFileGitDiff: undefined,
}));
/** The docs row's route as the strip holds it, open on its default. */
const docsRoute = await vi.hoisted(async () => {
  const { signal } = await import("@cplieger/reactive");
  return signal<DocsTab | null>("steering");
});
vi.mock("./tabs.js", () => ({
  subTabOf: (kind: string) => (kind === "docs" ? docsRoute.value : null),
  // navigate.js's `openSpec` imports these five; a missing name fails this file's import.
  activateTab: undefined,
  openTab: undefined,
  parentChatRef: undefined,
  setTabParent: undefined,
  tabIdFor: undefined,
  openGitView: undefined,
  setDocsTab: vi.fn((tab: DocsTab) => {
    docsRoute.value = tab;
  }),
  // The tab factory reaches `showDocsTab` lazily; the toggle only has to resolve.
  toggleDocsView: vi.fn(() => Promise.resolve()),
}));
// `onBus` too: the Workflows panel (recipes.ts) subscribes to the model catalog bus.
vi.mock("./bus.js", () => ({
  onSSE: vi.fn(() => () => undefined),
  onBus: vi.fn(() => () => undefined),
  BUS_RUNS_CHANGED: "runs:changed",
  BUS_RECONCILE: "transport:reconcile",
}));
vi.mock("./git-status-store.js", () => ({
  initGitStatusStore: vi.fn(),
  onGitStatusChange: vi.fn(() => () => undefined),
  statusForPath: vi.fn(() => ""),
}));
vi.mock("./actions/hooks.js", () => ({ setHookEnabled: { dispatch: vi.fn() } }));
vi.mock("./recipes.js", () => ({
  // The Workflows panel owns its rows: both halves of the handoff are stubbed so assertions can watch it.
  renderRecipesPanel: vi.fn((c: HTMLElement, filter?: string) => {
    c.replaceChildren();
    recipeFilter = filter ?? "";
  }),
  setRecipeCountsListener: vi.fn((fn: (c: { total: number; shown: number }) => void) => {
    reportCounts = fn;
  }),
}));

let recipeFilter = "";
let reportCounts: ((c: { total: number; shown: number }) => void) | null = null;

type DocRecord = Record<string, unknown>;
type HookRecord = Record<string, unknown>;

let filterInput: HTMLInputElement;
let setDocs: (d: DocRecord[]) => void;
let setHooks: (h: HookRecord[]) => void;
let render: () => void;
let refresh: () => void;
/** Point the docs row at `t`, as a pill click or a door does. */
function forceTab(t: string): void {
  docsRoute.value = t as DocsTab;
}
let find: PageFind;

/** The page's four GETs off one mock: the inventory and the standing through the caller's decoder, hooks and
 *  steering issues empty. */
function serveDocsPage(
  inventory: unknown = { docs: [], truncated: false },
  standing: unknown = { standing: [], load_errors: {} },
): (path: string, decode: (v: unknown) => unknown) => Promise<unknown> {
  return (path, decode) =>
    Promise.resolve(
      path === "/api/workspace/kiro-docs"
        ? decode(inventory)
        : path === "/api/config/standing"
          ? decode(standing)
          : path === "/api/steering/issues"
            ? { issues: {} }
            : { hooks: [] },
    );
}

beforeAll(async () => {
  document.body.innerHTML = `
    <div id="docs-view">
      <nav id="docs-tab-bar">
        <button type="button" data-docs-tab="steering"></button>
        <button type="button" data-docs-tab="skills"></button>
        <button type="button" data-docs-tab="agents"></button>
        <button type="button" data-docs-tab="specs"></button>
        <button type="button" data-docs-tab="hooks"></button>
        <button type="button" data-docs-tab="workflows"></button>
      </nav>
      <header id="docs-header" class="page-header"></header>
      <div data-docs-panel="steering" class="docs-panel"></div>
      <div data-docs-panel="skills" class="docs-panel hidden"></div>
      <div data-docs-panel="agents" class="docs-panel hidden"></div>
      <div data-docs-panel="specs" class="docs-panel hidden"></div>
      <div data-docs-panel="hooks" class="docs-panel hidden"></div>
      <div data-docs-panel="workflows" class="docs-panel hidden"></div>
    </div>`;
  const { apiGetTyped } = await import("./api-client.js");
  vi.mocked(apiGetTyped).mockImplementation(serveDocsPage() as typeof apiGetTyped);

  const mod = await import("./docs.js");
  // The page's own doors: `toggleDocsView` toggles the tab and registers no find.
  mod.showDocsTab();
  mod.refreshDocsView();
  setDocs = mod._setDocsForTest as unknown as (d: DocRecord[]) => void;
  setHooks = mod._setHooksForTest as unknown as (h: HookRecord[]) => void;
  render = mod._renderActiveForTest;
  refresh = mod.refreshDocsView;
  // Reached through the leaf registry, the door Ctrl-F and the magnifier use.
  const { pageFind } = await import("./find-registry.js");
  const registered = pageFind("docs");
  if (registered === undefined) {
    throw new Error("the docs page registered no find");
  }
  find = registered;
  // A popup: nothing is built until it opens.
  find.open();
  filterInput = document.getElementById("docs-filter-input") as HTMLInputElement;
});

// A failed case leaves its query armed and its tab selected; reset so one failure names one case.
afterEach(() => {
  type("");
  forceTab("steering");
  render();
});

function panel(name: string): HTMLElement {
  return document.querySelector(`[data-docs-panel="${name}"]`) as HTMLElement;
}

function names(name = "steering"): string[] {
  return [...panel(name).querySelectorAll(".entry-title")].map((e) => e.textContent ?? "");
}

/** Enter rather than the debounce: the query is synchronous. */
function type(value: string): void {
  filterInput.value = value;
  filterInput.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", cancelable: true }));
}

const steering = (over: DocRecord = {}): DocRecord => ({
  category: "steering",
  name: "alpha",
  path: "workspace/.kiro/steering/alpha.md",
  ...over,
});

describe("the box itself", () => {
  it("is a role=search landmark, and the same popup the transcript uses", () => {
    const region = document.getElementById("docs-filter");
    expect(region?.getAttribute("role")).toBe("search");
    expect(region?.getAttribute("aria-label")).toBe("Filter documents");
    expect(region?.className).toContain("page-find");
    expect(region?.className).toContain("search-pop");
    expect(region?.className).toContain("uip-popup");
  });

  it("carries the shared field attributes rather than its own spelling of them", () => {
    expect(filterInput.getAttribute("autocomplete")).toBe("off");
    expect(filterInput.getAttribute("autocapitalize")).toBe("off");
    expect(filterInput.getAttribute("spellcheck")).toBe("false");
    expect(filterInput.getAttribute("enterkeyhint")).toBe("search");
    // Not type=search: the platform's clear affordance would sit beside this box's own ×.
    expect(filterInput.type).toBe("text");
  });

  it("has NO match-case toggle, because every filter in the app folds both sides", () => {
    // The haystack is already folded, so a match-case toggle would be wired to nothing.
    expect(document.querySelector('#docs-filter [aria-label="Match case"]')).toBeNull();
  });

  it("has a × now, because there is something to close, and it says FILTER", () => {
    expect(document.querySelector('#docs-filter [aria-label="Close filter"]')).not.toBeNull();
  });

  it("carries the FUNNEL, because it only narrows rows already here", () => {
    // The magnifier is for a box that reaches past the page; this one cannot see bodies.
    expect(document.querySelector("#docs-filter .page-find-icon polygon")).not.toBeNull();
    expect(document.querySelector("#docs-filter .page-find-icon circle")).toBeNull();
  });
});

describe("what it matches", () => {
  it("narrows by name, case-insensitively", () => {
    setDocs([steering({ name: "Alpha" }), steering({ name: "beta", path: "b.md" })]);
    render();
    expect(names()).toEqual(["Alpha", "beta"]);
    type("ALP");
    expect(names()).toEqual(["Alpha"]);
    type("");
  });

  it("reaches a description, a path and an inclusion mode, not only the name", () => {
    setDocs([
      steering({ name: "one", description: "about redis caching", path: "one.md" }),
      steering({ name: "two", path: "workspace/.kiro/steering/deploy-notes.md" }),
      steering({ name: "three", inclusion: "fileMatch", path: "three.md" }),
    ]);
    render();
    type("redis");
    expect(names()).toEqual(["one"]);
    type("deploy-notes");
    expect(names()).toEqual(["two"]);
    type("filematch");
    expect(names()).toEqual(["three"]);
    type("");
  });

  it("reaches an agent's model and its tool names", () => {
    forceTab("agents");
    setDocs([
      {
        category: "agent",
        name: "reviewer",
        path: "r.md",
        model: "model-b-4",
        tools: ["grepSearch", "readFile"],
      },
      {
        category: "agent",
        name: "planner",
        path: "p.md",
        model: "model-c",
        tools: ["listDirectory"],
      },
    ]);
    render();
    expect(names("agents")).toEqual(["reviewer", "planner"]);
    type("model-b");
    expect(names("agents")).toEqual(["reviewer"]);
    type("listdirectory");
    expect(names("agents")).toEqual(["planner"]);
    type("");
    forceTab("steering");
    render();
  });

  it("reaches an agent's standing and its load error", async () => {
    forceTab("agents");
    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockImplementation(
      serveDocsPage(
        {
          docs: [
            { category: "agent", name: "reviewer", path: "w/.kiro/agents/r.json" },
            { category: "agent", name: "planner", path: "w/.kiro/agents/p.json" },
          ],
          truncated: false,
        },
        {
          standing: [
            {
              type: "agent",
              key: "w/.kiro/agents/r.json",
              kind: "displaced",
              decided_by: "user-local",
              decided_by_name: "Local Settings (~/.kiro)",
              compose: "override",
            },
          ],
          load_errors: {
            "w/.kiro/agents/p.json": {
              at: "2026-10-16T00:00:00Z",
              reason_code: "invalid_config",
              error: "unexpected token at line 3",
            },
          },
        },
      ) as typeof apiGetTyped,
    );
    refresh();
    await vi.waitFor(() => {
      expect(panel("agents").querySelector(".docs-badge-standing")).not.toBeNull();
    });
    type("replaced by local");
    expect(names("agents")).toEqual(["reviewer"]);
    type("unexpected token");
    expect(names("agents")).toEqual(["planner"]);
    type("");
    // The standing is the module's; later cases start from none.
    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage() as typeof apiGetTyped);
    refresh();
    await vi.waitFor(() => {
      expect(names("agents")).toEqual([]);
    });
    forceTab("steering");
    render();
  });

  it("reaches a skill kiro-cli did not load and its reason", async () => {
    forceTab("skills");
    const { apiGetTyped } = await import("./api-client.js");
    const old = "2026-11-19T00:00:00Z";
    vi.mocked(apiGetTyped).mockImplementation(
      serveDocsPage(
        {
          docs: [
            {
              category: "skill",
              name: "My Skill",
              path: "w/.kiro/skills/my-skill/SKILL.md",
              modified_at: old,
              kas_refusal: "skill_name_invalid",
            },
            {
              category: "skill",
              name: "review",
              path: "w/.kiro/skills/review/SKILL.md",
              modified_at: old,
            },
          ],
          truncated: false,
        },
        {
          standing: [],
          load_errors: {},
          loaded: {
            scope: "w/.kiro",
            keys: ["w/.kiro/skills/review/SKILL.md"],
            read_at: "2026-11-20T00:00:00Z",
          },
        },
      ) as typeof apiGetTyped,
    );
    refresh();
    await vi.waitFor(() => {
      expect(panel("skills").querySelector(".docs-badge-warn")).not.toBeNull();
    });
    type("not loaded");
    expect(names("skills")).toEqual(["My Skill"]);
    type("lowercase letters");
    expect(names("skills")).toEqual(["My Skill"]);
    type("");
    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage() as typeof apiGetTyped);
    refresh();
    await vi.waitFor(() => {
      expect(names("skills")).toEqual([]);
    });
  });

  it("cannot reach a document's BODY, which is the bound worth stating", () => {
    // Bodies are the file browser's grep; a filter appearing to search them would silently miss.
    setDocs([steering({ name: "alpha", description: "short summary" })]);
    render();
    type("some sentence deep inside the file");
    expect(names()).toEqual([]);
    type("");
  });
});

describe("what it says", () => {
  it("reports how much of the tab it is showing, and stays silent with no filter", () => {
    setDocs([steering({ name: "a", path: "a.md" }), steering({ name: "b", path: "b.md" })]);
    render();
    const note = document.getElementById("docs-filter-note");
    type("");
    expect(note?.textContent, "a count restating the whole list is noise").toBe("");
    type("a");
    expect(note?.textContent).toBe("1 document; 2 documents scanned");
    type("");
  });

  it("says NO MATCHES rather than the category's empty text", () => {
    // The empty text would be a lie under a filter. git-changes-tab.ts draws the same distinction.
    setDocs([steering({ name: "alpha" })]);
    render();
    type("zzzz");
    expect(panel("steering").textContent).toContain("No documents match the filter");
    expect(panel("steering").textContent).not.toContain(".kiro/steering/");
    expect(document.getElementById("docs-filter-note")?.textContent).toBe("No matches");
    type("");
    expect(names()).toEqual(["alpha"]);
  });

  it("says where a match went when this tab has none", () => {
    // The box spans every tab, so "no matches" must name the tab that has them.
    setDocs([
      steering({ name: "alpha" }),
      { category: "agent", name: "zebra", path: "workspace/.kiro/agents/zebra.md" },
    ]);
    render();
    type("zebra");
    expect(names()).toEqual([]);
    expect(document.getElementById("docs-filter-note")?.textContent).toBe("0 here, 1 on Agents");
    type("");
  });

  it("names every tab holding a match, with the whole count", () => {
    setDocs([
      steering({ name: "alpha" }),
      { category: "agent", name: "zebra", path: "workspace/.kiro/agents/zebra.md" },
      { category: "agent", name: "zebra-two", path: "workspace/.kiro/agents/zebra-two.md" },
      { category: "spec", name: "Zebra plan", path: "workspace/.kiro/specs/zebra/design.md" },
    ]);
    render();
    type("zebra");
    expect(document.getElementById("docs-filter-note")?.textContent).toBe(
      "0 here, 3 on Agents and Specs",
    );
    type("");
  });

  it("counts a synthesized global hook among the matches elsewhere", () => {
    // The Hooks tab's rows are not a pure projection, so the scan reads the tab's own row set.
    setHooks([
      {
        id: "g1",
        name: "quokka",
        entry: "e0",
        enabled: true,
        scope: "global",
        file_path: "~/.kiro/hooks/quokka.json",
        trigger: "SessionStart",
      },
    ]);
    setDocs([steering({ name: "alpha" })]);
    render();
    type("quokka");
    expect(document.getElementById("docs-filter-note")?.textContent).toBe("0 here, 1 on Hooks");
    type("");
    setHooks([]);
  });

  it("keeps the category's own empty text when nothing is filtered", () => {
    setDocs([]);
    render();
    type("");
    expect(panel("steering").textContent).toContain("No steering docs in .kiro/steering/.");
  });
});

describe("Workflows, the tab that used to be excluded", () => {
  // The filter reaches the Workflows panel rather than hiding from it: a recipe has a name, description, source and inputs.
  it("hands its filter through to the panel that owns those rows", () => {
    forceTab("workflows");
    type("goal");
    expect(recipeFilter).toBe("goal");
    type("");
    expect(recipeFilter).toBe("");
    forceTab("steering");
    render();
  });

  it("accepts Ctrl-F there, and the box is the same one", () => {
    forceTab("workflows");
    render();
    expect(find.open()).toBe(true);
    expect(document.activeElement).toBe(filterInput);
    forceTab("steering");
    render();
  });

  it("writes the Workflows panel's own counts into the note", () => {
    forceTab("workflows");
    type("goal");
    reportCounts?.({ total: 9, shown: 2 });
    expect(document.getElementById("docs-filter-note")?.textContent).toBe(
      "2 documents; 9 documents scanned",
    );
    type("");
    forceTab("steering");
    render();
  });

  it("lets a count that lands after the reader left the tab stamp nothing", () => {
    // The panel's refetch can land after the reader moved to another tab.
    setDocs([steering({ name: "alpha" }), steering({ name: "beta", path: "b.md" })]);
    forceTab("workflows");
    type("a");
    forceTab("steering");
    render();
    expect(document.getElementById("docs-filter-note")?.textContent).toBe(
      "2 documents; 2 documents scanned",
    );
    reportCounts?.({ total: 9, shown: 2 });
    expect(document.getElementById("docs-filter-note")?.textContent).toBe(
      "2 documents; 2 documents scanned",
    );
    type("");
  });

  it("says where a match went when the Workflows tab has none", () => {
    // The elsewhere scan is the page's, so the RPC-sourced tab gets the same sentence.
    setDocs([{ category: "agent", name: "zebra", path: "workspace/.kiro/agents/zebra.md" }]);
    forceTab("workflows");
    type("zebra");
    reportCounts?.({ total: 9, shown: 0 });
    expect(document.getElementById("docs-filter-note")?.textContent).toBe("0 here, 1 on Agents");
    type("");
    forceTab("steering");
    render();
  });
});

describe("dismissal", () => {
  it("closes on Escape, and the CLOSE is what lifts the filter", async () => {
    // A closed popup clears its query, or the page would show a filtered list with nothing saying why.
    setDocs([steering({ name: "alpha" }), steering({ name: "beta", path: "b.md" })]);
    render();
    find.open();
    type("alp");
    expect(names()).toEqual(["alpha"]);
    filterInput.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }),
    );
    // The popup hides on transitionend (or its 400ms fallback), and focus leaves the field only then.
    await vi.waitFor(() => {
      expect(find.focused()).toBe(false);
    });
    expect(filterInput.value).toBe("");
    expect(names()).toEqual(["alpha", "beta"]);
  });

  it("lifts the filter on the toolbar button's second click too", () => {
    setDocs([steering({ name: "alpha" }), steering({ name: "beta", path: "b.md" })]);
    render();
    find.open();
    type("alp");
    expect(names()).toEqual(["alpha"]);
    find.toggle();
    expect(names()).toEqual(["alpha", "beta"]);
  });
});

describe("a cut inventory", () => {
  // The server caps the scan and says so; the note carries that fact beside the rows and in the empty answer.
  function note(): string {
    return document.getElementById("docs-filter-note")?.textContent ?? "";
  }

  /** Re-arm and refetch through the page's own load path. */
  async function serve(docs: DocRecord[], truncated: boolean): Promise<void> {
    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockImplementation(
      serveDocsPage({ docs, truncated }) as typeof apiGetTyped,
    );
    // Emptied first, so the rows waited on are the reply's.
    setDocs([]);
    render();
    find.open();
    refresh();
    const onSteering = docs.filter((d) => d["category"] === "steering").map((d) => d["name"]);
    await vi.waitFor(() => {
      expect(names()).toEqual(onSteering);
    });
  }

  it("states the cut beside the rows, with and without a filter", async () => {
    await serve([steering({ name: "alpha" }), steering({ name: "beta", path: "b.md" })], true);
    type("");
    expect(note()).toBe("2 documents; 2 documents scanned, not everything was read");
    type("alp");
    expect(note()).toBe("1 document; 2 documents scanned, not everything was read");
    type("");
  });

  it("says the search was partial when nothing matched anywhere", async () => {
    // The count is the whole inventory checked, every tab.
    await serve(
      [
        steering({ name: "alpha" }),
        steering({ name: "beta", path: "b.md" }),
        { category: "agent", name: "gamma", path: "workspace/.kiro/agents/gamma.md" },
      ],
      true,
    );
    type("zzzz");
    expect(note()).toBe("No matches in 3 documents, but not everything was searched");
    type("");
  });

  it("still names the tab holding a match, cut or not", async () => {
    // A match somewhere outranks the partial-read note.
    await serve(
      [
        steering({ name: "alpha" }),
        { category: "agent", name: "zebra", path: "workspace/.kiro/agents/zebra.md" },
      ],
      true,
    );
    type("zebra");
    expect(note()).toBe("0 here, 1 on Agents");
    type("");
  });

  it("leaves the Workflows tab's note alone, whose rows the cut never reached", async () => {
    await serve([steering({ name: "alpha" })], true);
    forceTab("workflows");
    type("goal");
    reportCounts?.({ total: 9, shown: 2 });
    expect(note()).toBe("2 documents; 9 documents scanned");
    type("");
    forceTab("steering");
    render();
  });

  it("goes quiet again once a whole inventory lands", async () => {
    await serve([steering({ name: "alpha" })], false);
    type("");
    expect(note()).toBe("");
    type("zzzz");
    expect(note()).toBe("No matches");
    type("");
  });
});

describe("the census: every string a row renders is matchable", () => {
  // One list feeds the render and the haystack; this census types every rendered text node back, so a new badge
  // without a haystack field fails here.
  function renderedStrings(row: HTMLElement): string[] {
    const out: string[] = [];
    const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
      const text = node.textContent?.trim() ?? "";
      if (text !== "") {
        out.push(text);
      }
    }
    return out;
  }

  it("finds every rendered string of every row on every inventory tab", async () => {
    // The letter goes on a row with no other `m`, so the census reaches it through the letter alone. At most two badges
    // per row, since the title line paints two.
    const { statusForPath } = await import("./git-status-store.js");
    vi.mocked(statusForPath).mockImplementation((abs) =>
      abs === "/workspace/.kiro/hooks/guard.json" ? "M" : "",
    );
    setDocs([
      steering({
        name: "alpha",
        description: "about redis caching",
        inclusion: "fileMatch",
        file_match: "actions/**",
      }),
      {
        category: "skill",
        name: "triage",
        path: "workspace/.kiro/skills/triage/SKILL.md",
        inclusion: "manual",
        steering_override: true,
      },
      {
        category: "agent",
        name: "reviewer",
        path: "workspace/.kiro/agents/reviewer.md",
        model: "model-b-4",
        tools: ["grepSearch", "readFile"],
      },
      {
        category: "spec",
        name: "Search design",
        path: "workspace/.kiro/specs/search/design.md",
        group: "search",
      },
      {
        category: "hook",
        name: "guard",
        path: "workspace/.kiro/hooks/guard.json",
        hook_file: ".kiro/hooks/guard.json",
        hook_entry: "e0",
        group: "guard.json",
        trigger: "PreToolUse",
        action: "python3 scripts/scan.py",
      },
      {
        category: "hook",
        name: "alias",
        path: "workspace/.kiro/hooks/alias.json",
        hook_file: ".kiro/hooks/alias.json",
        hook_entry: "e0",
        group: "alias.json",
        trigger: "SessionStart",
        action: "echo hi",
        delete_protected: true,
      },
      {
        category: "hook",
        name: "sleepy",
        path: "workspace/.kiro/hooks/sleepy.json",
        hook_file: ".kiro/hooks/sleepy.json",
        hook_entry: "e0",
        group: "sleepy.json",
        trigger: "SessionStart",
        action: "sleep 1",
      },
    ]);
    setHooks([
      {
        id: "h-guard",
        name: "guard",
        entry: "e0",
        enabled: true,
        scope: "workspace",
        file_path: ".kiro/hooks/guard.json",
        index: 0,
        trigger: "PreToolUse",
        command: "python3 scripts/scan.py",
        matcher: "fsWrite|executeBash",
        matcher_warning: "missing_tool_matcher",
      },
      {
        id: "h-sleepy",
        name: "sleepy",
        entry: "e0",
        enabled: false,
        scope: "workspace",
        file_path: ".kiro/hooks/sleepy.json",
        index: 0,
        trigger: "SessionStart",
        command: "sleep 1",
        disabled_reason: "no such file",
      },
      {
        id: "h-global",
        name: "quokka",
        entry: "e0",
        enabled: true,
        scope: "global",
        file_path: "~/.kiro/hooks/quokka.json",
        trigger: "SessionStart",
        command: "say hi",
      },
    ]);

    const seen = new Set<string>();
    for (const tab of ["steering", "skills", "agents", "specs", "hooks"]) {
      forceTab(tab);
      render();
      for (const row of panel(tab).querySelectorAll<HTMLElement>(".entry")) {
        const name = row.querySelector(".entry-title")?.textContent ?? "";
        for (const text of renderedStrings(row)) {
          seen.add(text);
          type(text);
          expect(names(tab), `typing "${text}" on ${tab} should keep ${name}`).toContain(name);
        }
        type("");
      }
    }
    // Premise: the fixture renders strings only a badge or chip carries.
    for (const literal of ["M", "override", "2 tools", "fsWrite|executeBash", "every tool"]) {
      expect(seen).toContain(literal);
    }
    for (const literal of ["disabled", "link", "global"]) {
      expect(seen).toContain(literal);
    }

    setHooks([]);
    forceTab("steering");
    render();
  });
});

// A row's key is its hook's identity, given before the filter narrows the list, so narrowing never moves a
// surviving row onto another row's key.
describe("a hook row narrowed by the filter", () => {
  const hookDoc = (action: string, index: number): DocRecord => ({
    category: "hook",
    name: "greet",
    path: "workspace/.kiro/hooks/greet.json",
    hook_file: ".kiro/hooks/greet.json",
    hook_entry: "e0",
    hook_index: index,
    group: "greet.json",
    trigger: "Manual",
    action,
  });
  const hook = (id: string, command: string, index: number): HookRecord => ({
    id,
    name: "greet",
    entry: "e0",
    enabled: true,
    scope: "workspace",
    file_path: ".kiro/hooks/greet.json",
    index,
    trigger: "Manual",
    command,
  });

  it("keeps the second hook's row and toggle through narrowing and clearing", () => {
    setDocs([hookDoc("echo one", 0), hookDoc("echo two", 1)]);
    setHooks([hook("id-one", "echo one", 0), hook("id-two", "echo two", 1)]);
    forceTab("hooks");
    render();
    const rows = (): HTMLElement[] => [...panel("hooks").querySelectorAll<HTMLElement>(".entry")];
    const second = rows()[1];
    const toggle = second?.querySelector<HTMLInputElement>(".hook-toggle");
    expect(toggle).not.toBeNull();

    type("echo two");
    expect(rows()).toHaveLength(1);
    expect(rows()[0]).toBe(second);
    expect(rows()[0]?.querySelector(".hook-toggle")).toBe(toggle);

    type("");
    expect(rows()).toHaveLength(2);
    expect(rows()[1]).toBe(second);
    expect(rows()[1]?.querySelector(".hook-toggle")).toBe(toggle);
  });
});

// A hook section is its hook file, so narrowing to one repository's file keeps its section, and two
// repositories' same-named files are two sections.
describe("a hook section narrowed by the filter", () => {
  const doc = (file: string, action: string): DocRecord => ({
    category: "hook",
    name: "greet",
    path: "workspace/" + file,
    hook_file: file,
    hook_entry: "e0",
    hook_index: 0,
    group: file.slice(file.lastIndexOf("/") + 1),
    trigger: "Manual",
    action,
  });
  const hook = (id: string, file: string, command: string): HookRecord => ({
    id,
    name: "greet",
    entry: "e0",
    enabled: true,
    scope: "workspace",
    file_path: file,
    index: 0,
    trigger: "Manual",
    command,
  });

  it("keeps the last file's section and toggle through narrowing and clearing", () => {
    setDocs([
      doc("a/.kiro/hooks/greet.json", "echo a"),
      doc("a/.kiro/hooks/z.json", "echo z"),
      doc("b/.kiro/hooks/greet.json", "echo b"),
    ]);
    setHooks([
      hook("id-a", "a/.kiro/hooks/greet.json", "echo a"),
      hook("id-z", "a/.kiro/hooks/z.json", "echo z"),
      hook("id-b", "b/.kiro/hooks/greet.json", "echo b"),
    ]);
    forceTab("hooks");
    render();
    const sections = (): HTMLElement[] => [
      ...panel("hooks").querySelectorAll<HTMLElement>(":scope > .docs-section"),
    ];
    expect(sections()).toHaveLength(3);
    const last = sections()[2];
    const toggle = last?.querySelector<HTMLInputElement>(".hook-toggle");
    expect(toggle).not.toBeNull();

    type("echo b");
    expect(sections()).toHaveLength(1);
    expect(sections()[0]).toBe(last);
    expect(sections()[0]?.querySelector(".hook-toggle")).toBe(toggle);

    type("");
    expect(sections()).toHaveLength(3);
    expect(sections()[2]).toBe(last);
    expect(sections()[2]?.querySelector(".hook-toggle")).toBe(toggle);
  });

  it("gives two repositories' same-named hook files a section each", () => {
    setDocs([doc("a/.kiro/hooks/greet.json", "echo a"), doc("b/.kiro/hooks/greet.json", "echo b")]);
    setHooks([]);
    forceTab("hooks");
    render();
    expect(panel("hooks").querySelectorAll(":scope > .docs-section")).toHaveLength(2);
  });
});

// Global hooks arrive ordered by scope only, so one file's entries can be split by another's; each
// file is still one section, its key given once.
describe("global hooks of two files interleaved", () => {
  it("gives each file one section holding all its hooks", () => {
    const g = (id: string, file: string, index: number, name: string): HookRecord => ({
      id,
      name,
      entry: id,
      enabled: true,
      scope: "global",
      file_path: file,
      index,
      trigger: "Manual",
      command: name,
    });
    setDocs([]);
    setHooks([
      g("a0", "~/.kiro/hooks/a.json", 0, "alpha"),
      g("b0", "~/.kiro/hooks/b.json", 0, "beta"),
      g("a1", "~/.kiro/hooks/a.json", 1, "gamma"),
    ]);
    forceTab("hooks");
    render();
    const sections = [
      ...panel("hooks").querySelectorAll<HTMLElement>(":scope > .docs-section"),
    ].map((sec) => [...sec.querySelectorAll(".entry-title")].map((t) => t.textContent));
    expect(sections).toEqual([["alpha", "gamma"], ["beta"]]);
  });

  it("keeps a file's later hooks in its section when a filter drops the other file's", () => {
    const g = (id: string, file: string, index: number, name: string): HookRecord => ({
      id,
      name,
      entry: id,
      enabled: true,
      scope: "global",
      file_path: file,
      index,
      trigger: "Manual",
      command: name,
    });
    setDocs([]);
    setHooks([
      g("a0", "~/.kiro/hooks/a.json", 0, "alpha x"),
      g("b0", "~/.kiro/hooks/b.json", 0, "beta x"),
      g("a1", "~/.kiro/hooks/a.json", 1, "alpha x2"),
      g("b1", "~/.kiro/hooks/b.json", 1, "bravo"),
      g("a2", "~/.kiro/hooks/a.json", 2, "alpha x3"),
    ]);
    forceTab("hooks");
    render();
    type("x");
    const titles = [...panel("hooks").querySelectorAll<HTMLElement>(":scope > .docs-section")].map(
      (sec) => [...sec.querySelectorAll(".entry-title")].map((t) => t.textContent),
    );
    expect(titles).toEqual([["alpha x", "alpha x2", "alpha x3"], ["beta x"]]);
  });
});
