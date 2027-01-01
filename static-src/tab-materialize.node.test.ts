// The subject-to-spec factory, DOM-free by design; its two name stores are mocked, so assertions
// are about the factory's own rules.

import { describe, it, expect, vi, beforeEach } from "vitest";
import type { Mock } from "vitest";
import type { TabKind, TabSubject } from "./types.js";
import type { TabRoute } from "./route-path.js";
import type { TabDotStatus, TabViewSpec } from "./tab-view.js";
// The mocked module's own type, for the partial factory below. A top-level
// `import type` rather than an inline `import()` annotation, which the lint forbids.
import type * as StoreModule from "./store.js";
import { TAB_ICONS } from "./tab-view.js";
import { stateLive } from "./__test-helpers__/liveness.js";
import {
  materializeTab,
  registerTabOpeners,
  subjectForRoute,
  _resetTabOpenersForTest,
  type TabOpeners,
} from "./tab-materialize.js";

// PARTIAL, so `subagentStatusFor` is the real mapper; only the store READ is replaced.
vi.mock("./store.js", async (orig) => ({
  ...(await orig<typeof StoreModule>()),
  get: vi.fn(() => undefined),
}));
vi.mock("./run-store.js", () => ({
  // The run's label, resolved by the STORE: which of `runLabel` and `workflowName`
  // wins is a precedence over cached run state, so it lives there and is pinned in
  // run-store.test.ts. What the factory owns is the placeholder for `""`.
  runLabelOf: vi.fn(() => ""),
}));

// The singleton loaders are lazy imports; each mock also exports the module's TOGGLE, so "never
// calls a toggle-style opener" is assertable.
vi.mock("./settings-tabs.js", () => ({
  loadSettingsTabData: vi.fn(),
  refreshSettingsPanel: vi.fn(),
  // Present-but-inert so real-ESM linking succeeds: the tab projection widened
  // this graph and these names are imported somewhere in it. No case here calls
  // them.
  getActive: vi.fn(() => undefined),
  getSessions: vi.fn(() => []),
  tabStatusFor: vi.fn(() => ""),
}));
vi.mock("./lazy-view.js", () => ({
  loadView: vi.fn((_view: string, load: () => Promise<unknown>) => void load()),
}));
vi.mock("./git.js", () => ({ loadGitRepos: vi.fn(), refreshGitView: vi.fn() }));
vi.mock("./files.js", () => ({
  showFilesTab: vi.fn(),
  releaseFilesTab: vi.fn(),
}));
vi.mock("./docs.js", () => ({
  showDocsTab: vi.fn(),
  refreshDocsView: vi.fn(),
}));
vi.mock("./web-view.js", () => ({
  showWebTab: vi.fn(),
  releaseWebTab: vi.fn(),
}));

import { loadView } from "./lazy-view.js";
import { get } from "./store.js";
import { runLabelOf } from "./run-store.js";
import { showDocsTab, refreshDocsView } from "./docs.js";
import { showFilesTab, releaseFilesTab } from "./files.js";
import { loadGitRepos, refreshGitView } from "./git.js";
import { showWebTab } from "./web-view.js";
import { loadSettingsTabData, refreshSettingsPanel } from "./settings-tabs.js";

// --- Fixtures ---

function subject(over: Partial<TabSubject> & { kind: TabKind }): TabSubject {
  return {
    id: "t-1",
    ref: "",
    parent: "",
    pinned: false,
    owns: true,
    ...over,
  };
}

interface Spies {
  chatShow: Mock<TabOpeners["chat"]["show"]>;
  chatPrefetch: Mock<TabOpeners["chat"]["prefetch"]>;
  chatRefresh: Mock<TabOpeners["chat"]["refresh"]>;
  chatClose: Mock<TabOpeners["chat"]["close"]>;
  chatDot: Mock<TabOpeners["chat"]["dot"]>;
  editorShow: Mock<TabOpeners["editor"]["show"]>;
  editorRefresh: Mock<TabOpeners["editor"]["refresh"]>;
  editorClose: Mock<TabOpeners["editor"]["close"]>;
  editorMove: Mock<TabOpeners["editor"]["move"]>;
  runShow: Mock<TabOpeners["run"]["show"]>;
  runRefresh: Mock<TabOpeners["run"]["refresh"]>;
  subagentShow: Mock<TabOpeners["subagent"]["show"]>;
  subagentRefresh: Mock<TabOpeners["subagent"]["refresh"]>;
  specShow: Mock<TabOpeners["spec"]["show"]>;
  specRefresh: Mock<TabOpeners["spec"]["refresh"]>;
  chatSelect: Mock<TabOpeners["chat"]["select"]>;
  chatLoadFailed: Mock<TabOpeners["chat"]["loadFailed"]>;
}

/** The signal a refresh is handed; its identity is what reaches the opener. */
const signal = new AbortController().signal;

let spies: Spies;

function register(dot: TabDotStatus | "" = ""): void {
  spies = {
    chatShow: vi.fn<TabOpeners["chat"]["show"]>(),
    chatPrefetch: vi.fn<TabOpeners["chat"]["prefetch"]>(),
    chatRefresh: vi.fn<TabOpeners["chat"]["refresh"]>(),
    chatClose: vi.fn<TabOpeners["chat"]["close"]>(),
    chatDot: vi.fn<TabOpeners["chat"]["dot"]>(() => dot),
    editorShow: vi.fn<TabOpeners["editor"]["show"]>(),
    editorRefresh: vi.fn<TabOpeners["editor"]["refresh"]>(),
    editorClose: vi.fn<TabOpeners["editor"]["close"]>(),
    editorMove: vi.fn<TabOpeners["editor"]["move"]>(),
    runShow: vi.fn<TabOpeners["run"]["show"]>(),
    runRefresh: vi.fn<TabOpeners["run"]["refresh"]>(),
    subagentShow: vi.fn<TabOpeners["subagent"]["show"]>(),
    subagentRefresh: vi.fn<TabOpeners["subagent"]["refresh"]>(),
    specShow: vi.fn<TabOpeners["spec"]["show"]>(),
    specRefresh: vi.fn<TabOpeners["spec"]["refresh"]>(),
    chatSelect: vi.fn<TabOpeners["chat"]["select"]>(),
    chatLoadFailed: vi.fn<TabOpeners["chat"]["loadFailed"]>(),
  };
  const openers: TabOpeners = {
    chat: {
      select: spies.chatSelect,
      show: spies.chatShow,
      prefetch: spies.chatPrefetch,
      refresh: spies.chatRefresh,
      loadFailed: spies.chatLoadFailed,
      close: spies.chatClose,
      dot: spies.chatDot,
    },
    editor: {
      show: spies.editorShow,
      refresh: spies.editorRefresh,
      close: spies.editorClose,
      move: spies.editorMove,
    },
    run: { show: spies.runShow, refresh: spies.runRefresh },
    subagent: { show: spies.subagentShow, refresh: spies.subagentRefresh },
    spec: { show: spies.specShow, refresh: spies.specRefresh },
  };
  registerTabOpeners(openers);
}

beforeEach(() => {
  _resetTabOpenersForTest();
  vi.mocked(get).mockReturnValue(undefined);
  vi.mocked(runLabelOf).mockReturnValue("");
});

// --- A view's own module ---

describe("the views whose module loads on demand", () => {
  it.each(["settings", "git", "files", "web", "docs"] as const)(
    "%s names its own view to every load, where a failure is shown",
    (kind) => {
      register();
      vi.mocked(loadView).mockClear();
      const spec = materializeTab(
        subject({ kind, ref: kind === "files" || kind === "web" ? "/w/a" : "" }),
      );
      spec.onShow?.();
      void spec.refresh?.(signal);
      const views = vi.mocked(loadView).mock.calls.map(([view]) => view);
      expect(views.length).toBeGreaterThan(0);
      expect(new Set(views)).toEqual(new Set([spec.view]));
    },
  );
});

// --- Totality ---

// One row per kind, so a kind that stops producing a spec fails here. `ref` is each kind's identity.
const CASES: readonly { kind: TabKind; ref: string; view: string; route: TabRoute }[] = [
  { kind: "chat", ref: "c-abc", view: "#chat-view", route: { kind: "chat", id: "c-abc" } },
  {
    kind: "editor",
    ref: "/workspace/a/b.ts",
    view: "#editor-view",
    route: { kind: "file", path: "/workspace/a/b.ts" },
  },
  { kind: "run", ref: "wf-1", view: "#run-view", route: { kind: "run", id: "wf-1" } },
  {
    kind: "settings",
    ref: "",
    view: "#settings-view",
    route: { kind: "settings", tab: "general" },
  },
  { kind: "git", ref: "", view: "#git-view", route: { kind: "git", tab: "changes" } },
  {
    kind: "files",
    ref: "/workspace/x",
    view: "#files-view",
    route: { kind: "files", path: "/workspace/x" },
  },
  { kind: "docs", ref: "", view: "#docs-view", route: { kind: "docs", tab: "steering" } },
  {
    kind: "spec",
    ref: "repo/.kiro/specs/feature-x",
    view: "#spec-view",
    route: { kind: "spec", dir: "repo/.kiro/specs/feature-x" },
  },
  {
    kind: "web",
    ref: "/workspace/demo/index.html",
    view: "#web-view",
    route: { kind: "web", path: "/workspace/demo/index.html" },
  },
];

/** The kinds hardcoded `owns: false`: subpage VIEWS of work owned elsewhere, so
 *  their × closes a view and stops nothing. */
const VIEW_KINDS: readonly TabKind[] = ["run", "subagent", "spec"];

describe("materializeTab is total over the ten kinds", () => {
  // The view selector is asserted against a LITERAL rather than against
  // TAB_VIEWS[kind], which would be tautological: reading the table to check the
  // table cannot see a kind pointing at another kind's view.
  it.each(CASES)("$kind produces its view, icon and route", ({ kind, ref, view, route }) => {
    register();
    const spec = materializeTab(subject({ kind, ref }));
    expect(spec.view).toBe(view);
    expect(spec.icon).toBe(TAB_ICONS[kind]);
    expect(spec.route).toEqual(route);
  });

  // `owns` is copied from the SUBJECT, never inferred from the kind. VIEW_KINDS are hardcoded FALSE,
  // asserted so they are not re-derived as a subject field.
  it.each(CASES.filter((c) => !VIEW_KINDS.includes(c.kind)))(
    "$kind takes owns from the subject, not from the kind",
    ({ kind, ref }) => {
      register();
      expect(materializeTab(subject({ kind, ref, owns: true })).owns).toBe(true);
      expect(materializeTab(subject({ kind, ref, owns: false })).owns).toBe(false);
    },
  );

  it.each(CASES.filter((c) => VIEW_KINDS.includes(c.kind)))(
    "$kind is a VIEW whatever the subject claims",
    ({ kind, ref }) => {
      register();
      expect(materializeTab(subject({ kind, ref, owns: true })).owns).toBe(false);
      expect(materializeTab(subject({ kind, ref, owns: false })).owns).toBe(false);
    },
  );

  it.each(CASES)("$kind names the tab", ({ kind, ref }) => {
    register();
    expect(materializeTab(subject({ kind, ref })).name).not.toBe("");
  });

  // `refresh` is REQUIRED, so a case that omitted it would already fail typecheck.
  // What this reaches that the compiler cannot: a case satisfying the type with a
  // field that is not callable.
  it.each(CASES)("$kind carries a refresh", ({ kind, ref }) => {
    register();
    expect(typeof materializeTab(subject({ kind, ref })).refresh).toBe("function");
  });
});

// --- The run case ---

// ONE shape whatever door opened it: a run tab NEVER carries a teardown, so no subject field can
// give one.
describe("a run tab is always a view", () => {
  it("carries no teardown, whatever the subject says", () => {
    register();
    for (const owns of [true, false]) {
      const spec = materializeTab(subject({ kind: "run", ref: "wf-7", owns }));
      expect("onClose" in spec).toBe(false);
      expect(spec.owns).toBe(false);
    }
  });

  it("shows the run and tells the view nothing about authority", () => {
    register();
    materializeTab(subject({ kind: "run", ref: "wf-7", owns: true })).onShow?.();
    materializeTab(subject({ kind: "run", ref: "wf-7", owns: false })).onShow?.();
    // ONE argument. The view derives what it may offer from the RUN — its status and
    // verbs — rather than from which door was used.
    expect(spies.runShow.mock.calls).toEqual([["wf-7"], ["wf-7"]]);
  });
});

// --- Sub-tab positioning ---

describe("a subject with a parent", () => {
  it("positions as a sub-tab of that parent", () => {
    register();
    const spec = materializeTab(subject({ kind: "run", ref: "wf-2", parent: "t-parent" }));
    expect(spec.parentId).toBe("t-parent");
  });

  // The store says "top level" with an ABSENT field; `parentId: ""` would send `insertSpec` looking
  // for a tab with an empty id.
  it.each(CASES)("$kind with no parent carries no parentId at all", ({ kind, ref }) => {
    register();
    const spec = materializeTab(subject({ kind, ref, parent: "" }));
    expect("parentId" in spec).toBe(false);
  });

  it("carries the parent for every kind, because a sub-tab is not a chat feature", () => {
    register();
    for (const { kind, ref } of CASES) {
      expect(materializeTab(subject({ kind, ref, parent: "t-parent" })).parentId).toBe("t-parent");
    }
  });
});

// --- The injection seam ---

describe("the injection seam", () => {
  it.each(CASES)("$kind fails loudly when no openers are registered", ({ kind, ref }) => {
    expect(() => materializeTab(subject({ kind, ref }))).toThrow(/no openers registered/);
  });

  it("names the kind it was materializing, so the failure says what was open", () => {
    expect(() => materializeTab(subject({ kind: "chat", ref: "c-1" }))).toThrow(/"chat"/);
  });

  // A spec with an undefined onShow would render a chat that never loads, silently, so no spec at all.
  it("produces no spec rather than one with an inert onShow", () => {
    let escaped: TabViewSpec | undefined;
    try {
      escaped = materializeTab(subject({ kind: "chat", ref: "c-1" }));
    } catch {
      escaped = undefined;
    }
    expect(escaped).toBeUndefined();
  });

  it("materializes again once the openers arrive", () => {
    register();
    materializeTab(subject({ kind: "chat", ref: "c-1" })).onShow?.();
    expect(spies.chatShow).toHaveBeenCalledWith("c-1");
  });
});

// --- Delegation ---

describe("the injected behaviours receive the subject's ref", () => {
  it("chat show and close", () => {
    register();
    const spec = materializeTab(subject({ kind: "chat", ref: "c-9" }));
    spec.onShow?.();
    spec.onClose?.();
    expect(spies.chatShow).toHaveBeenCalledWith("c-9");
    // The ref alone: the teardown is client-local and identical whoever closed
    // the tab, so there is no provenance flag to thread through the factory.
    expect(spies.chatClose).toHaveBeenCalledWith("c-9");
  });

  it("editor show and close", () => {
    register();
    const spec = materializeTab(subject({ kind: "editor", ref: "/w/x.ts" }));
    spec.onShow?.();
    spec.onClose?.();
    expect(spies.editorShow).toHaveBeenCalledWith("/w/x.ts");
    expect(spies.editorClose).toHaveBeenCalledWith("/w/x.ts");
  });

  // A rename moves the open file: the editor's record follows its new path rather than closing.
  it("an editor tab hands its retarget to the opener's move, and a web tab has none", () => {
    register();
    materializeTab(subject({ kind: "editor", ref: "/w/a.md" })).onRetarget?.("/w/b.md");
    expect(spies.editorMove).toHaveBeenCalledWith("/w/a.md", "/w/b.md");
    expect(spies.editorClose).not.toHaveBeenCalled();
    expect(materializeTab(subject({ kind: "web", ref: "/w/a.html" })).onRetarget).toBeUndefined();
  });

  // The DATA half of each injected kind, and it must reach its own opener rather
  // than the show beside it: a refresh that activated would push a route from the
  // dispatcher, and a show that fetched would double every activation.
  it("chat refresh", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "chat", ref: "c-9" })).refresh(signal));
    expect(spies.chatRefresh).toHaveBeenCalledWith("c-9", signal);
    expect(spies.chatShow).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("chat prefetch", () => {
    register();
    materializeTab(subject({ kind: "chat", ref: "c-9" })).prefetch?.(signal);
    expect(spies.chatPrefetch).toHaveBeenCalledWith("c-9", signal);
    expect(spies.chatRefresh).not.toHaveBeenCalled();
    expect(spies.chatShow).not.toHaveBeenCalled();
  });

  // The gesture half and the failure painter reach their own opener, never the show beside them.
  it("chat select and load failure", () => {
    register();
    const spec = materializeTab(subject({ kind: "chat", ref: "c-9" }));
    spec.onSelect?.();
    spec.onLoadFailed?.();
    expect(spies.chatSelect).toHaveBeenCalledWith("c-9");
    expect(spies.chatLoadFailed).toHaveBeenCalledWith("c-9");
    expect(spies.chatShow).not.toHaveBeenCalled();
  });

  // Only a chat can be left blank by a failed load; every other kind's loader paints its own
  // placeholder and error row, so its refresh has nothing to wait on.
  it("a kind with its own placeholder resolves its refresh at once", async () => {
    register();
    for (const kind of ["editor", "run", "spec", "subagent"] as const) {
      const ref = kind === "subagent" ? "c-3/task-8" : "x";
      await expect(materializeTab(subject({ kind, ref })).refresh(signal)).resolves.toBeUndefined();
    }
  });

  it("editor refresh", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "editor", ref: "/w/x.ts" })).refresh(signal));
    expect(spies.editorRefresh).toHaveBeenCalledWith("/w/x.ts");
    expect(spies.editorShow).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("spec show and refresh hand the page the spec directory", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    const spec = materializeTab(subject({ kind: "spec", ref: ".kiro/specs/x" }));
    spec.onShow?.();
    kept.push(spec.refresh(signal));
    expect(spies.specShow).toHaveBeenCalledWith(".kiro/specs/x");
    expect(spies.specRefresh).toHaveBeenCalledWith(".kiro/specs/x");
    await Promise.all(kept);
  });

  it("run refresh", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "run", ref: "wf-7" })).refresh(signal));
    expect(spies.runRefresh).toHaveBeenCalledWith("wf-7");
    expect(spies.runShow).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  // Both halves of the composite ref, split by the factory's own codec.
  it("subagent refresh", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "subagent", ref: "c-3/task-8" })).refresh(signal));
    expect(spies.subagentRefresh).toHaveBeenCalledWith("c-3", "task-8", signal);
    expect(spies.subagentShow).not.toHaveBeenCalled();
    await Promise.all(kept);
  });
});

// --- The dot ---

describe("the chat dot", () => {
  it("rides the spec so a row that is created already knows what to show", () => {
    register("working");
    expect(materializeTab(subject({ kind: "chat", ref: "c-1" })).dotStatus).toBe("working");
  });

  it("is ABSENT rather than empty when nothing is painted", () => {
    register("");
    const spec = materializeTab(subject({ kind: "chat", ref: "c-1" }));
    expect("dotStatus" in spec).toBe(false);
  });

  it("is not asked for on a kind that has no chat state", () => {
    register("working");
    materializeTab(subject({ kind: "docs" }));
    expect(spies.chatDot).not.toHaveBeenCalled();
  });
});

// --- The subagent dot ---

// Seeded from the SAME invocation as the name, so the row never shows a name beside an empty dot
// slot for a frame (`subagent-dots.ts` is a frame late).
describe("the subagent dot", () => {
  /** A chat row holding one delegate invocation, a `tool_call` ENTRY in the issuer's lane;
   *  `findSubagentInvocation` matches id AND title. The server states its turn in flight. */
  function withDelegate(status: string): void {
    stateLive("c-1", true);
    vi.mocked(get).mockReturnValue({
      id: "c-1",
      turn_order: ["t-1"],
      turns: new Map([
        [
          "t-1",
          {
            entries: [
              {
                id: "invoke_subagent_x",
                turn: "t-1",
                kind: "tool_call",
                seq: 1,
                ts: 2,
                payload: {
                  id: "invoke_subagent_x",
                  title: "Sub-agent: wf-workflow-creator",
                  kind: "other",
                  status,
                  ts: 0,
                  agent_subtask_id: "sub-1",
                },
              },
            ],
            openEntries: new Map(),
          },
        ],
      ]),
    } as never);
  }

  it("rides the spec, off the same invocation as the name", () => {
    register();
    withDelegate("completed");
    const spec = materializeTab(subject({ kind: "subagent", ref: "c-1/sub-1" }));
    expect(spec.dotStatus).toBe("done");
    expect(spec.name).toBe("wf-workflow-creator");
  });

  it("carries a running delegate's own state", () => {
    register();
    withDelegate("in_progress");
    expect(materializeTab(subject({ kind: "subagent", ref: "c-1/sub-1" })).dotStatus).toBe(
      "working",
    );
  });

  // The case the report was about: the launching chat holds no invocation for this
  // delegate, so there is no status to seed and none is invented. The row then carries
  // no dot AND no reserved slot, rather than a hole that never fills.
  it("is ABSENT when the launching chat holds no invocation for it", () => {
    register();
    const spec = materializeTab(subject({ kind: "subagent", ref: "c-1/sub-gone" }));
    expect("dotStatus" in spec).toBe(false);
    expect(spec.name).toBe("Subagent");
  });

  it("is ABSENT for a malformed ref, which never resolves a chat to read", () => {
    register();
    withDelegate("completed");
    expect("dotStatus" in materializeTab(subject({ kind: "subagent", ref: "no-slash" }))).toBe(
      false,
    );
  });
});

// --- Names ---

describe("names", () => {
  it("takes a chat's name from the chat store", () => {
    register();
    vi.mocked(get).mockReturnValue({ name: "Fix the parser" } as never);
    expect(materializeTab(subject({ kind: "chat", ref: "c-1" })).name).toBe("Fix the parser");
  });

  // The store row is missing for exactly the case the report calls out: a chat
  // resumed from History has no row yet, and today's opener passes KAS's row
  // title, which the factory cannot see.
  it("falls back for a chat with no store row", () => {
    register();
    expect(materializeTab(subject({ kind: "chat", ref: "c-1" })).name).toBe("New conversation");
  });

  it("names a run from the store's label", () => {
    register();
    vi.mocked(runLabelOf).mockReturnValue("nightly sweep");
    expect(materializeTab(subject({ kind: "run", ref: "wf-1" })).name).toBe("nightly sweep");
  });

  // The store answers `""` for an unfetched run, the normal state when the server's tab offer arrives.
  it("falls back for a run this client has fetched nothing for", () => {
    register();
    expect(materializeTab(subject({ kind: "run", ref: "wf-1" })).name).toBe("Workflow run");
  });

  it("names an editor tab after the file's last path segment", () => {
    register();
    expect(materializeTab(subject({ kind: "editor", ref: "/workspace/a/b.ts" })).name).toBe("b.ts");
  });

  it.each([
    ["settings", "Settings"],
    ["git", "Git"],
    ["docs", "Kiro docs"],
  ] as const)("names the %s singleton", (kind, name) => {
    register();
    expect(materializeTab(subject({ kind })).name).toBe(name);
  });

  // Files is NOT in that table any more: it is one tab per folder, so its label is
  // the folder's last segment rather than a constant.
  it("names a spec tab after the spec directory's last segment", () => {
    register();
    expect(materializeTab(subject({ kind: "spec", ref: "repo/.kiro/specs/feature-x" })).name).toBe(
      "feature-x",
    );
    expect(materializeTab(subject({ kind: "spec", ref: ".kiro/specs/y/" })).name).toBe("y");
  });

  it("names a files tab after the folder it was opened at", () => {
    register();
    expect(materializeTab(subject({ kind: "files", ref: "/workspace/x" })).name).toBe("x");
  });

  it("names a web tab after its page, or its folder for an index page", () => {
    register();
    expect(materializeTab(subject({ kind: "web", ref: "/workspace/demo/index.html" })).name).toBe(
      "demo",
    );
    expect(materializeTab(subject({ kind: "web", ref: "/workspace/demo/about.html" })).name).toBe(
      "about.html",
    );
  });

  it("names a files tab at the mounts listing", () => {
    register();
    expect(materializeTab(subject({ kind: "files", ref: "/" })).name).toBe("Files");
  });
});

// --- The route inverse ---

describe("subjectForRoute inverts the factory's route", () => {
  // A real inverse: both directions are written independently; route kind `file` maps to tab `editor`.
  it.each(CASES)("$kind round-trips through its route", ({ kind, ref }) => {
    register();
    const route = materializeTab(subject({ kind, ref })).route;
    expect(subjectForRoute(route)).toEqual({ kind, ref });
  });

  // Not round-tripping for the three kinds whose route carries a SUB-TAB (corrected by applyRoute);
  // a files path is the folder a route mints, so it survives into the ref.
  it.each([
    [{ kind: "settings", tab: "tools" } as TabRoute, "settings"],
    [{ kind: "git", tab: "prs" } as TabRoute, "git"],
    [{ kind: "docs", tab: "hooks" } as TabRoute, "docs"],
  ])("drops a singleton's sub-position: %o", (route, kind) => {
    expect(subjectForRoute(route)).toEqual({ kind, ref: "" });
  });

  it("keeps a files route's folder, because that is what a mint opens the tab at", () => {
    expect(subjectForRoute({ kind: "files", path: "/workspace/x" })).toEqual({
      kind: "files",
      ref: "/workspace/x",
    });
  });

  // A `#node=` fragment is a POSITION inside the tab, dropped like a sub-tab, so a Back onto another
  // node of an OPEN run resolves to that tab.
  it("drops a run route's node fragment", () => {
    const subject = { kind: "run", ref: "wf_1" };
    expect(subjectForRoute({ kind: "run", id: "wf_1", node: "wf_1/lint" })).toEqual(subject);
    expect(subjectForRoute({ kind: "run", id: "wf_1" })).toEqual(subject);
  });

  // The Bot page is a view of the Bot's own chat tab, not a tab of its own.
  it("drops a chat route's Bot page", () => {
    expect(subjectForRoute({ kind: "chat", id: "c-1", bot: true })).toEqual({
      kind: "chat",
      ref: "c-1",
    });
  });

  // "/" names no chat, so the back/forward guard redirects it to whatever is on screen.
  it("answers an unmatchable subject for the default chat route", () => {
    expect(subjectForRoute({ kind: "chat", id: "" })).toEqual({ kind: "chat", ref: "" });
  });
});

// --- Singleton loaders ---

describe("a singleton's onShow reaches its LOADER, never its toggle", () => {
  /** Let a lazy import settle: mocked loaders resolve from the registry in one macrotask. */
  async function settle(): Promise<void> {
    await new Promise((done) => {
      setTimeout(done, 0);
    });
  }

  // A toggle CLOSES an active tab, so reaching one would destroy the tab being materialized.
  it("docs", async () => {
    register();
    materializeTab(subject({ kind: "docs" })).onShow?.();
    await settle();
    expect(showDocsTab).toHaveBeenCalled();
  });

  // No activation half: settings' and files' `onShow` was the data half (for files, the BIND), so the
  // field is dropped.
  it("settings has no onShow at all", () => {
    register();
    expect(materializeTab(subject({ kind: "settings" })).onShow).toBeUndefined();
  });

  it("files has no onShow at all", () => {
    register();
    expect(materializeTab(subject({ kind: "files", ref: "/workspace/x" })).onShow).toBeUndefined();
  });

  it("git", async () => {
    register();
    materializeTab(subject({ kind: "git" })).onShow?.();
    await settle();
    expect(loadGitRepos).toHaveBeenCalled();
  });

  it("files releases the tab it names", async () => {
    register();
    materializeTab(subject({ kind: "files", ref: "/workspace/x" })).onClose?.();
    await settle();
    expect(releaseFilesTab).toHaveBeenCalledWith("/workspace/x");
  });

  // The singletons' DATA half, each reaching its own module's refresh and not
  // the loader beside it.
  it("settings refresh loads the active panel", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "settings" })).refresh(signal));
    await settle();
    expect(refreshSettingsPanel).toHaveBeenCalled();
    expect(loadSettingsTabData).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("git refresh dispatches the active sub-tab", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "git" })).refresh(signal));
    await settle();
    expect(refreshGitView).toHaveBeenCalled();
    await Promise.all(kept);
  });

  // A files refresh is BIND-then-load, addressed by the subject's own ref: N browsers
  // share one view element, so an activation is what re-points it, and the ref is
  // what says which one.
  it("files refresh binds and loads the tab it names", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "files", ref: "/workspace/x" })).refresh(signal));
    await settle();
    expect(showFilesTab).toHaveBeenCalledWith("/workspace/x");
    await Promise.all(kept);
  });

  it("web refresh shows the page it names", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(
      materializeTab(subject({ kind: "web", ref: "/workspace/demo/index.html" })).refresh(signal),
    );
    await settle();
    expect(showWebTab).toHaveBeenCalledWith("/workspace/demo/index.html");
    await Promise.all(kept);
  });

  // The lazy chunk can land after a newer activation aborted this one.
  it("web refresh shows nothing once its activation is aborted", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    vi.mocked(showWebTab).mockClear();
    const aborted = new AbortController();
    kept.push(
      materializeTab(subject({ kind: "web", ref: "/workspace/demo/index.html" })).refresh(
        aborted.signal,
      ),
    );
    aborted.abort();
    await settle();
    expect(showWebTab).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  it("docs refresh refetches the inventory", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    register();
    kept.push(materializeTab(subject({ kind: "docs" })).refresh(signal));
    await settle();
    expect(refreshDocsView).toHaveBeenCalled();
    expect(showDocsTab).not.toHaveBeenCalled();
    await Promise.all(kept);
  });

  // Docs holds no dispatch, no AbortController and no timer, so it needs no teardown.
  it("docs carries no onClose", () => {
    register();
    expect("onClose" in materializeTab(subject({ kind: "docs" }))).toBe(false);
  });
});

// A persisted ref may carry trailing or double slashes; normalised once so name, route and lazy
// call name the same folder.
describe("a non-canonical files ref resolves to ONE folder", () => {
  async function settle(): Promise<void> {
    await new Promise((done) => {
      setTimeout(done, 0);
    });
  }

  const refs: [string, string][] = [
    ["/workspace/x/", "a trailing slash"],
    ["/workspace//x", "an interior double slash"],
    ["workspace/x", "no leading slash"],
  ];

  for (const [ref, why] of refs) {
    it(`agrees on route, label and loaded folder for ${why}`, async () => {
      const kept: (PromiseLike<unknown> | undefined)[] = [];
      register();
      const spec = materializeTab(subject({ kind: "files", ref }));
      expect(spec.route).toEqual({ kind: "files", path: "/workspace/x" });
      expect(spec.name).toBe("x");
      kept.push(spec.refresh(signal));
      await settle();
      expect(showFilesTab).toHaveBeenCalledWith("/workspace/x");
      await Promise.all(kept);
    });
  }

  it("releases the canonical folder a non-canonical ref opened", async () => {
    register();
    materializeTab(subject({ kind: "files", ref: "/workspace/x/" })).onClose?.();
    await settle();
    expect(releaseFilesTab).toHaveBeenCalledWith("/workspace/x");
  });
});
