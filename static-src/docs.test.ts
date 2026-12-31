import { describe, it, expect, vi, afterEach, beforeEach, beforeAll } from "vitest";
import type * as BannerStack from "./banner-stack.js";
import type * as GitStatusStore from "./git-status-store.js";
import { join as joinKey } from "@cplieger/keyenc";

import type { DocsTab } from "./route-path.js";
import type { EngineStatus } from "./wire/types.gen.js";
import indexHtml from "../static/index.html?raw";

type GitStatusStoreModule = typeof GitStatusStore;

vi.mock("./toast.js", () => import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock()));
// Browser Mode links a mock as real ESM, so every name this graph imports must exist on the factory.
vi.mock("./api-client.js", () => ({
  apiBlobOrError: vi.fn(),
  apiGet: vi.fn(),
  apiGetTyped: vi.fn(),
  apiGetTypedOrError: vi.fn(),
  // Present-but-inert for real-ESM linking; a missing name fails the whole file's collection.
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
vi.mock("./editor-openers.js", () => ({
  // Present-but-undefined for real-ESM linking; the node runner gave the same.
  openFileGitDiff: undefined,
  openFileDiff: undefined,
  openFile: vi.fn(),
}));

const DOCS_PATH = "/api/workspace/kiro-docs";
const ISSUES_PATH = "/api/steering/issues";
const STANDING_PATH = "/api/config/standing";

/**
 * Served off one mock: the inventory through the caller's decoder, hooks empty, steering issues by `issues`, the
 * configuration standing by `standing`. `mockReset` runs between tests, so every case re-arms.
 */
function serveDocsPage(
  inventory: Promise<unknown> | unknown = { docs: [], truncated: false },
  issues: unknown = { issues: {} },
  standing: unknown = { standing: [], load_errors: {} },
): (path: string, decode: (v: unknown) => unknown) => Promise<unknown> {
  return (path, decode) =>
    path === DOCS_PATH
      ? Promise.resolve(inventory).then(decode)
      : path === ISSUES_PATH
        ? Promise.resolve(issues).then(decode)
        : path === STANDING_PATH
          ? Promise.resolve(standing).then(decode)
          : Promise.resolve({ hooks: [] });
}
/** The docs row's route as the strip holds it: null while no row is open, and open on its default otherwise. A signal,
 *  since the real `subTabOf` is a tracked read. */
const docsRoute = await vi.hoisted(async () => {
  const { signal } = await import("@cplieger/reactive");
  return signal<DocsTab | null>("steering");
});
// toggleDocsView runs onShow, which wires and loads the page; swallowing it leaves the SSE cases on an unopened page.
vi.mock("./tabs.js", () => ({
  subTabOf: (kind: string) => (kind === "docs" ? docsRoute.value : null),
  // Present-but-undefined for real-ESM linking.
  getActiveTabRoute: undefined,
  openRunTab: undefined,
  setGitTab: undefined,
  setSettingsTab: undefined,
  openGitView: undefined,
  openSettingsView: undefined,
  // Reached through run-view.js → run-dots.js.
  hasTab: undefined,
  tabIdFor: undefined,
  tabSetVersion: undefined,
  openRunRefs: undefined,
  renameTab: undefined,
  // Reached through run-view.js's run card linkifier.
  closeTab: undefined,
  getActiveTabId: undefined,
  setTabStatus: undefined,
  // Reached through run-view.js's parent-chat note.
  parentChatRef: undefined,
  openTab: undefined,
  // navigate.js's `openSpec`, from this page's spec-group door.
  activateTab: undefined,
  setTabParent: undefined,
  // The real setter's no-op while no row is open.
  setDocsTab: vi.fn((tab: DocsTab) => {
    if (docsRoute.peek() !== null) {
      docsRoute.value = tab;
    }
  }),
  toggleDocsView: vi.fn(() => Promise.resolve()),
}));
/** Every onBus registration since import: engine-read.ts registers its listener once, when the file loads. */
const busCapture = vi.hoisted(() => new Map<string, () => void>());
vi.mock("./bus.js", () => ({
  // Present-but-undefined for real-ESM linking.
  BUS_RUNS_CHANGED: undefined,
  BUS_USER_INPUT_ANSWERED: undefined,
  BUS_CATALOG_MODELS: undefined,
  BUS_COMMAND_FAILED: undefined,
  BUS_EDITOR_VIEW_CHANGED: undefined,
  BUS_FOLDS_CHANGED: undefined,
  BUS_KEYS_ESCAPE: undefined,
  BUS_PAGE_RESUMED: undefined,
  BUS_RECONCILE: "transport:reconcile",
  BUS_TAB_CHANGED: undefined,
  BUS_ENGINE_READY: "engine:ready",
  decodeEnvelope: undefined,
  dispatch: undefined,
  // engine-status.ts emits BUS_ENGINE_READY when a status brings the engine to ready.
  emitBus: vi.fn(),
  onBus: vi.fn((type: string, fn: () => void) => {
    busCapture.set(type, fn);
    return () => undefined;
  }),
  onSSE: vi.fn(() => () => undefined),
}));
// Only the subscription is replaced: subscribing fetches through the transport, which outlived teardown as an
// unhandled AbortError. The store stays real.
vi.mock("./git-status-store.js", async (importOriginal) => ({
  ...(await importOriginal<GitStatusStoreModule>()),
  onGitStatusChange: vi.fn(() => () => undefined),
}));
vi.mock("./actions/hooks.js", () => ({ setHookEnabled: { dispatch: vi.fn() } }));
// The engine status the hint reads also paints the restart banner, whose stack this page fixture does not carry.
vi.mock("./banner-stack.js", async (importOriginal) => ({
  ...(await importOriginal<typeof BannerStack>()),
  showBanner: vi.fn(),
  clearBannerCodes: vi.fn(),
}));

import {
  _deleteBodyForTest,
  _setDocsForTest,
  _setHooksForTest,
  _hookRowsForTest,
  _renderRowForTest,
} from "./docs.js";
import { _setReposForTest } from "./git-status-store.js";
import type { GitRepoStatus } from "./git-types.js";
import { setWorkspaceRoot, _resetForTest as resetWorkspace } from "./workspace.js";

beforeEach(() => {
  _setReposForTest([]);
  _setDocsForTest([]);
  _setHooksForTest([]);
});

afterEach(() => {
  resetWorkspace();
});

function repoStatus(name: string, path: string, status: string): GitRepoStatus {
  return {
    repo: name,
    is_repo: true,
    branch: "main",
    ahead: 0,
    behind: 0,
    has_dirty: true,
    stashes: 0,
    files: [{ path, status, staged: false, display: path }],
  };
}

// `/api/git/status-all` names each repository by its directory under the work dir, "." when the work dir is itself
// one (discoverRepos in internal/git/repos.go), so a row's letter must not depend on which layout holds it.
describe("a row's git letter, whatever repository layout holds it", () => {
  function letterAt(path: string): string | null | undefined {
    return _renderRowForTest({ category: "steering", name: "x", path }).querySelector(
      ".docs-git-letter",
    )?.textContent;
  }

  it("reads the work dir's own .kiro when the work dir is the repository", () => {
    setWorkspaceRoot("/srv/proj");
    _setReposForTest([repoStatus(".", ".kiro/steering/x.md", "M")]);
    expect(letterAt("srv/proj/.kiro/steering/x.md")).toBe("M");
  });

  it("reads a first-level directory's .kiro inside a work dir that is the repository", () => {
    setWorkspaceRoot("/srv/proj");
    _setReposForTest([repoStatus(".", "myrepo/.kiro/steering/x.md", "A")]);
    expect(letterAt("srv/proj/myrepo/.kiro/steering/x.md")).toBe("A");
  });

  it("reads a root .kiro that is a clone of its own under a custom work dir", () => {
    setWorkspaceRoot("/srv/proj");
    _setReposForTest([repoStatus(".kiro", "steering/x.md", "M")]);
    expect(letterAt("srv/proj/.kiro/steering/x.md")).toBe("M");
  });

  it("reads a per-repo .kiro as part of that repository", () => {
    setWorkspaceRoot("/srv/proj");
    _setReposForTest([repoStatus("myrepo", ".kiro/steering/x.md", "M")]);
    expect(letterAt("srv/proj/myrepo/.kiro/steering/x.md")).toBe("M");
  });

  it("reads a / work dir's repositories", () => {
    setWorkspaceRoot("/");
    _setReposForTest([repoStatus(".kiro", "steering/x.md", "M")]);
    expect(letterAt(".kiro/steering/x.md")).toBe("M");
  });

  it("gives no letter to a .kiro tree outside the workspace", () => {
    setWorkspaceRoot("/srv/proj");
    _setReposForTest([repoStatus(".kiro", "steering/x.md", "M")]);
    expect(letterAt("srv/other/.kiro/steering/x.md")).toBeUndefined();
  });
});

describe("row rendering", () => {
  it("shows a steering doc's inclusion badge, with the pattern on hover", () => {
    const row = _renderRowForTest({
      category: "steering",
      name: "actions",
      path: "workspace/.kiro/steering/actions.md",
      description: "The actions framework",
      inclusion: "fileMatch",
      file_match: "actions/**",
    });
    expect(row.textContent).toContain("actions");
    expect(row.textContent).toContain("fileMatch");
    expect(row.textContent).toContain("The actions framework");
    // The class is lowercased; the label keeps the camelCase spelling.
    const badge = row.querySelector(".docs-badge-filematch");
    expect(badge?.getAttribute("data-tooltip")).toBe("actions/**");
  });

  it("shows an agent's model and tool count, with the tools on hover", () => {
    const row = _renderRowForTest({
      category: "agent",
      name: "trial-judge",
      path: "workspace/.kiro/agents/trial-judge.md",
      model: "model-a-5",
      tools: ["read", "write", "shell"],
    });
    expect(row.textContent).toContain("model-a-5");
    expect(row.textContent).toContain("3 tools");
    const chip = [...row.querySelectorAll(".docs-badge")].find((e) => e.textContent === "3 tools");
    expect(chip?.getAttribute("data-tooltip")).toBe("read, write, shell");
  });

  it("singularises a one-tool agent", () => {
    const row = _renderRowForTest({
      category: "agent",
      name: "solo",
      path: "workspace/.kiro/agents/solo.md",
      tools: ["read"],
    });
    expect(row.textContent).toContain("1 tool");
    expect(row.textContent).not.toContain("1 tools");
  });

  it("marks a skill that overrides the steering set", () => {
    const row = _renderRowForTest({
      category: "skill",
      name: "triage",
      path: "workspace/.kiro/skills/triage/SKILL.md",
      inclusion: "manual",
      steering_override: true,
    });
    expect(row.textContent).toContain("override");
  });

  it("shows a hook's trigger and its action as the subtitle", () => {
    const row = _renderRowForTest({
      category: "hook",
      name: "Knowledge Map regen",
      path: "workspace/.kiro/hooks/km.json",
      trigger: "PostFileSave",
      action: "python3 .kiro/scripts/generate-knowledge-map.py",
    });
    expect(row.textContent).toContain("PostFileSave");
    expect(row.textContent).toContain("generate-knowledge-map.py");
  });

  it("renders a spec row with no metadata badges (specs carry no front-matter)", () => {
    const row = _renderRowForTest({
      category: "spec",
      name: "Requirements — Something",
      path: "workspace/.kiro/specs/feature/requirements.md",
      group: "feature",
    });
    expect(row.textContent).toContain("Requirements — Something");
    expect(row.querySelectorAll(".docs-badge")).toHaveLength(0);
  });

  it("decorates a dirty document with its git letter", () => {
    setWorkspaceRoot("/workspace");
    _setReposForTest([repoStatus(".kiro", "steering/actions.md", "M")]);
    const row = _renderRowForTest({
      category: "steering",
      name: "actions",
      path: "workspace/.kiro/steering/actions.md",
    });
    const letter = row.querySelector(".docs-git-letter");
    expect(letter?.textContent).toBe("M");
    expect(letter?.getAttribute("aria-label")).toBe("Git status: Modified");
  });

  it("omits the git letter for a clean document", () => {
    setWorkspaceRoot("/workspace");
    _setReposForTest([repoStatus(".kiro", "steering/other.md", "M")]);
    const row = _renderRowForTest({
      category: "steering",
      name: "actions",
      path: "workspace/.kiro/steering/actions.md",
    });
    expect(row.querySelector(".docs-git-letter")).toBeNull();
  });

  it("makes the body a real button named after the document", () => {
    const row = _renderRowForTest({
      category: "steering",
      name: "actions",
      path: "workspace/.kiro/steering/actions.md",
    });
    const door = row.querySelector<HTMLElement>("button.entry-open");
    expect(door?.getAttribute("type")).toBe("button");
    expect(door?.getAttribute("aria-label")).toBe("Open actions");
  });

  it("the pencil and the body open the absolute path", async () => {
    const { openFile } = await import("./editor-openers.js");
    vi.mocked(openFile).mockClear();
    const row = _renderRowForTest({
      category: "steering",
      name: "actions",
      path: "workspace/.kiro/steering/actions.md",
    });
    row.querySelector<HTMLButtonElement>("button.entry-open")?.click();
    row.querySelector<HTMLButtonElement>(".docs-edit")?.click();
    // The absolute spelling the file browser opens it by, so both doors share one editor tab.
    expect(vi.mocked(openFile).mock.calls).toEqual([
      ["/workspace/.kiro/steering/actions.md"],
      ["/workspace/.kiro/steering/actions.md"],
    ]);
    expect(row.querySelector(".docs-edit")?.getAttribute("aria-label")).toBe("Edit actions");
  });

  it("renders a feature spec's path and its group as the two lines under the title", () => {
    const row = _renderRowForTest({
      category: "spec",
      name: "Design",
      path: "workspace/.kiro/specs/search/design.md",
      group: "search",
    });
    const lines = [...(row.querySelector(".entry-lines")?.children ?? [])];
    expect(lines.map((l) => l.textContent)).toEqual([
      "workspace/.kiro/specs/search/design.md",
      "search",
    ]);
    expect(lines[0]?.classList.contains("entry-sub-mono")).toBe(true);
  });

  it("a loose spec shows its path alone", () => {
    // The server sends no group for a document loose in specs/.
    const row = _renderRowForTest({
      category: "spec",
      name: "Loose",
      path: "workspace/.kiro/specs/loose.md",
    });
    expect([...row.querySelectorAll(".entry-sub")].map((l) => l.textContent)).toEqual([
      "workspace/.kiro/specs/loose.md",
    ]);
  });

  it("draws no empty subtitle line on any tab", () => {
    _setHooksForTest([
      wsHook({ id: "id-bare", name: "bare" }),
      wsHook({ id: "id-matched", name: "matched", trigger: "PreToolUse", matcher: "fsWrite" }),
    ]);
    const rows = [
      _renderRowForTest({
        category: "prompt",
        name: "Remember",
        path: "workspace/.kiro/prompts/Remember.md",
      }),
      _renderRowForTest({ category: "steering", name: "s", path: "workspace/.kiro/steering/s.md" }),
      _renderRowForTest({
        category: "skill",
        name: "k",
        path: "workspace/.kiro/skills/k/SKILL.md",
      }),
      _renderRowForTest({ category: "agent", name: "a", path: "workspace/.kiro/agents/a.md" }),
      _renderRowForTest(wsHookDoc({ name: "bare" })),
      _renderRowForTest(wsHookDoc({ name: "matched", trigger: "PreToolUse" })),
      _renderRowForTest({ category: "spec", name: "L", path: "workspace/.kiro/specs/l.md" }),
    ];
    for (const row of rows) {
      for (const line of row.querySelectorAll(".entry-sub")) {
        expect(line.textContent, row.dataset["key"]).not.toBe("");
      }
    }
    expect(rows[0]?.querySelector(".entry-sub")).toBeNull();
    expect(rows[0]?.querySelector(".entry-lines")).toBeNull();
  });

  it("clamps a description to two lines", () => {
    const row = _renderRowForTest({
      category: "agent",
      name: "a",
      path: "workspace/.kiro/agents/a.md",
      description: "A paragraph of description.",
    });
    expect(row.querySelector(".entry-sub")?.classList.contains("entry-sub-clamp")).toBe(true);
  });
});

describe("row affordances", () => {
  it("gives a writable row a delete button", () => {
    const row = _renderRowForTest({
      category: "steering",
      name: "actions",
      path: "workspace/.kiro/steering/actions.md",
    });
    const del = row.querySelector<HTMLButtonElement>(".entry-delete");
    expect(del).not.toBeNull();
    expect(del?.getAttribute("aria-label")).toBe("Delete actions");
  });

  it("gives an asserted read-only row neither an edit glyph nor a delete", () => {
    const row = _renderRowForTest({
      category: "steering",
      name: "locked",
      path: "workspace/.kiro/steering/locked.md",
      read_only: true,
    });
    expect(row.querySelector(".entry-delete")).toBeNull();
    expect(row.querySelector(".docs-edit")).toBeNull();
  });

  it("makes no read-only claim, because the surface still opens the file", () => {
    // A row states what it can back up: no "read-only" badge on a file the editor can save.
    const row = _renderRowForTest({
      category: "steering",
      name: "locked",
      path: "workspace/.kiro/steering/locked.md",
      read_only: true,
    });
    expect(row.textContent).not.toContain("read-only");
    expect(row.querySelector(".docs-badge-readonly")).toBeNull();
  });

  it("keeps a symlinked row's edit and withholds only its delete", () => {
    // Editing through a link writes the target; deleting it would remove a file listed elsewhere on the page.
    const row = _renderRowForTest({
      category: "steering",
      name: "alias",
      path: "workspace/.kiro/steering/alias.md",
      delete_protected: true,
    });
    expect(row.querySelector(".entry-delete")).toBeNull();
    expect(row.querySelector(".docs-edit")).not.toBeNull();
    const badge = row.querySelector(".docs-badge-link");
    expect(badge?.textContent).toBe("link");
    expect(badge?.getAttribute("data-tooltip")).toContain("delete is disabled");
  });

  it("treats absent provenance fields as unrestricted", () => {
    // A restriction is asserted by the server, never inferred from an absent field.
    const row = _renderRowForTest({
      category: "hook",
      name: "h",
      path: "workspace/.kiro/hooks/h.json",
    });
    expect(row.querySelector(".entry-delete")).not.toBeNull();
    expect(row.querySelector(".docs-edit")).not.toBeNull();
  });

  it("keeps the actions OUTSIDE the open button", () => {
    // A button cannot hold another (invalid HTML), so the two are siblings.
    const row = _renderRowForTest({
      category: "agent",
      name: "a",
      path: "workspace/.kiro/agents/a.md",
    });
    const door = row.querySelector<HTMLElement>("button.entry-open");
    const actions = row.querySelector<HTMLElement>(".entry-actions");
    expect(door).not.toBeNull();
    expect(actions?.querySelectorAll("button")).toHaveLength(2);
    expect(door?.contains(actions ?? null)).toBe(false);
    expect(door?.querySelector("button")).toBeNull();
  });
});

// The Hooks tab joins the scan's rows against GET /api/hooks for state a file scan cannot see, and synthesizes rows
// for global hooks the scan cannot reach.

interface HookLike {
  id: string;
  name: string;
  enabled: boolean;
  scope?: string;
  disabled_reason?: string;
  file_path?: string;
  index?: number;
  entry?: string;
  trigger?: string;
  command?: string;
  prompt?: string;
  matcher?: string;
  matcher_warning?: string;
}

/** `entry` matches `wsHookDoc`'s default `hook_entry`, as the server sends one identity for one entry. */
function wsHook(over: Partial<HookLike> = {}): HookLike {
  const name = over.name ?? "greet";
  return {
    id: "id-greet",
    name,
    entry: "e0",
    enabled: true,
    scope: "workspace",
    file_path: ".kiro/hooks/greet.json",
    index: 0,
    trigger: "Manual",
    command: "echo hello",
    ...over,
  };
}

// The key genuinely absent: `decodeHook` copies only present keys, so `{ scope: undefined }` is a shape production
// never produces.

function withoutScope(hook: HookLike): HookLike {
  const { scope: _scope, ...rest } = hook;
  return rest;
}

function withoutCommand(hook: HookLike): HookLike {
  const { command: _command, ...rest } = hook;
  return rest;
}

/** The hook's path lacks the work directory the row's carries, which is why the join normalizes. */
function wsHookDoc(over: Partial<Parameters<typeof _renderRowForTest>[0]> = {}) {
  return {
    category: "hook",
    name: "greet",
    path: "workspace/.kiro/hooks/greet.json",
    hook_file: ".kiro/hooks/greet.json",
    hook_index: 0,
    hook_entry: "e0",
    group: "greet.json",
    trigger: "Manual",
    action: "echo hello",
    ...over,
  };
}

describe("the delete confirm", () => {
  it("names the other hooks a hook row's file delete takes with it", () => {
    const greet = wsHookDoc();
    const wave = wsHookDoc({ name: "wave" });
    const alone = wsHookDoc({
      name: "alone",
      path: "workspace/.kiro/hooks/alone.json",
      group: "alone.json",
    });
    _setDocsForTest([greet, wave, alone]);
    expect(_deleteBodyForTest(greet)).toBe(
      "It shares greet.json with wave, which go too. This cannot be undone.",
    );
    expect(_deleteBodyForTest(alone)).toBe("This cannot be undone.");
  });
});

describe("the Hooks tab: joining state onto a scanned row", () => {
  it("joins across the two path SHAPES the endpoints use", () => {
    // hookInfo.FilePath is workDir-relative; kiroDoc.Path carries the workdir. A raw join loses the toggle.
    _setHooksForTest([wsHook()]);
    const row = _renderRowForTest(wsHookDoc());
    expect(row.querySelector(".hook-toggle")).not.toBeNull();
  });

  it("keys the join on the hook's place in its file, because one file can hold several hooks", () => {
    // One v1 envelope expands to one row per hook sharing a Path; keyed on path alone, one toggle would apply to all.
    _setHooksForTest([
      wsHook({ id: "id-a", name: "first", enabled: true, index: 0 }),
      wsHook({ id: "id-b", name: "second", enabled: false, index: 1 }),
    ]);
    const first = _renderRowForTest(wsHookDoc({ name: "first", hook_index: 0 }));
    const second = _renderRowForTest(wsHookDoc({ name: "second", hook_index: 1 }));
    expect((first.querySelector(".hook-toggle") as HTMLInputElement | null)?.checked).toBe(true);
    expect((second.querySelector(".hook-toggle") as HTMLInputElement | null)?.checked).toBe(false);
    expect(first.querySelector("[data-hook-id]")?.getAttribute("data-hook-id")).toBe("id-a");
    expect(second.querySelector("[data-hook-id]")?.getAttribute("data-hook-id")).toBe("id-b");
  });

  it("renders the enabled state the scan cannot know", () => {
    _setHooksForTest([wsHook({ enabled: false })]);
    const off = _renderRowForTest(wsHookDoc());
    expect((off.querySelector(".hook-toggle") as HTMLInputElement).checked).toBe(false);
    expect(off.querySelector(".hook-toggle")?.getAttribute("aria-label")).toBe("Enable hook greet");

    _setHooksForTest([wsHook({ enabled: true })]);
    const on = _renderRowForTest(wsHookDoc());
    expect((on.querySelector(".hook-toggle") as HTMLInputElement).checked).toBe(true);
    expect(on.querySelector(".hook-toggle")?.getAttribute("aria-label")).toBe("Disable hook greet");
  });

  it("shows why KAS disabled a hook", () => {
    _setHooksForTest([wsHook({ enabled: false, disabled_reason: "its command is empty" })]);
    const row = _renderRowForTest(wsHookDoc());
    const badge = row.querySelector(".docs-badge-disabled");
    expect(badge?.textContent).toBe("disabled");
    expect(badge?.getAttribute("data-tooltip")).toBe("its command is empty");
  });

  it("names the Settings row when an untrusted engine keeps a hook from running, and leaves other reasons raw", () => {
    _setHooksForTest([wsHook({ enabled: false, disabled_reason: "untrusted-workspace" })]);
    const row = _renderRowForTest(wsHookDoc());
    expect(row.querySelector(".docs-badge-disabled")?.getAttribute("data-tooltip")).toBe(
      "Hooks do not run while the agent engine is untrusted (Settings → Workspace trust)",
    );
    _setHooksForTest([wsHook({ enabled: false, disabled_reason: "untrusted" })]);
    const other = _renderRowForTest(wsHookDoc());
    expect(other.querySelector(".docs-badge-disabled")?.getAttribute("data-tooltip")).toBe(
      "untrusted",
    );
    _setHooksForTest([wsHook({ enabled: false, disabled_reason: "constructor" })]);
    const inherited = _renderRowForTest(wsHookDoc());
    expect(inherited.querySelector(".docs-badge-disabled")?.getAttribute("data-tooltip")).toBe(
      "constructor",
    );
  });

  it("renders the matcher as the first line under the title, the command as the second", () => {
    // Trigger says when, matcher says which. The trigger comes from the scan, the matcher only from the joined row.
    _setHooksForTest([wsHook({ trigger: "PreToolUse", matcher: "fsWrite" })]);
    const row = _renderRowForTest(wsHookDoc({ trigger: "PreToolUse" }));
    expect(row.querySelector(".docs-badge-trigger")?.textContent).toBe("PreToolUse");
    const lines = [...(row.querySelector(".entry-lines")?.children ?? [])];
    expect(lines.map((l) => l.textContent)).toEqual(["fsWrite", "echo hello"]);
    // Mono on both: a regex and a command are read character by character.
    expect(lines.every((l) => l.classList.contains("entry-sub-mono"))).toBe(true);
  });

  it("a hook with no matcher shows its action as its one line", () => {
    _setHooksForTest([wsHook()]);
    const row = _renderRowForTest(wsHookDoc());
    const lines = [...row.querySelectorAll(".entry-sub")];
    expect(lines.map((l) => l.textContent)).toEqual(["echo hello"]);
    expect(lines[0]?.classList.contains("entry-sub-mono")).toBe(true);
  });

  it("keeps the trigger and drops the tail when a row has more than two badges", () => {
    // Two badges, most important first: trigger, scope, matcher defect, disabled reason. All stay in the haystack.
    _setHooksForTest([
      wsHook({
        scope: "global",
        file_path: "~/.kiro/hooks/greet.json",
        matcher_warning: "missing_tool_matcher",
        disabled_reason: "its command is empty",
      }),
    ]);
    const row = _renderRowForTest(
      wsHookDoc({
        path: "~/.kiro/hooks/greet.json",
        hook_file: "~/.kiro/hooks/greet.json",
        hook_scope: "global",
      }),
    );
    const badges = [...(row.querySelector(".entry-badges")?.children ?? [])];
    expect(badges.map((b) => b.textContent)).toEqual(["Manual", "global"]);
  });

  it("puts the toggle first among the actions", () => {
    _setHooksForTest([wsHook()]);
    const actions = [
      ...(_renderRowForTest(wsHookDoc()).querySelector(".entry-actions")?.children ?? []),
    ];
    expect(actions.map((a) => a.className)).toEqual([
      "toggle toggle-inline",
      "icon-btn docs-edit",
      "icon-btn entry-delete",
    ]);
  });

  it("badges a hook that runs on every tool call", () => {
    // Server-computed: a second trigger-to-subject table could disagree with the Go one.
    _setHooksForTest([wsHook({ trigger: "PreToolUse", matcher_warning: "missing_tool_matcher" })]);
    const row = _renderRowForTest(wsHookDoc());
    const badge = row.querySelector(".docs-badge-warn");
    expect(badge?.textContent).toBe("every tool");
    expect(badge?.getAttribute("data-tooltip")).toContain("EVERY tool call");
  });

  it("badges a matcher that governs nothing", () => {
    _setHooksForTest([wsHook({ trigger: "SessionStart", matcher_warning: "ineffective" })]);
    const row = _renderRowForTest(wsHookDoc());
    expect(row.querySelector(".docs-badge-warn")?.textContent).toBe("no effect");
  });

  it.each(["someFutureDefect", "constructor"])(
    "renders no warning badge for %s, a value it does not recognise",
    (warning) => {
      // A server-side enum: an older client must stay quiet about an unknown value, an inherited name included.
      _setHooksForTest([wsHook({ matcher_warning: warning })]);
      const row = _renderRowForTest(wsHookDoc());
      expect(row.querySelector(".docs-badge-warn")).toBeNull();
    },
  );

  it("repaints when only the matcher or its warning changed", () => {
    // Path and name do not move when a matcher is edited, so the row signature carries both fields.
    _setHooksForTest([wsHook({ trigger: "PreToolUse", matcher: "fsWrite" })]);
    const row = _renderRowForTest(wsHookDoc());
    const first = row.getAttribute("data-sig");

    _setHooksForTest([wsHook({ trigger: "PreToolUse", matcher: "fsAppend" })]);
    const second = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    expect(second).not.toBe(first);

    _setHooksForTest([wsHook({ trigger: "PreToolUse", matcher_warning: "missing_tool_matcher" })]);
    const third = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    expect(third).not.toBe(second);
  });

  it("keeps a workspace hook's open surface and its delete", () => {
    // A hook gets every document affordance plus the toggle.
    _setHooksForTest([wsHook()]);
    const row = _renderRowForTest(wsHookDoc());
    expect(row.querySelector("button.entry-open")?.getAttribute("aria-label")).toBe("Open greet");
    expect(row.querySelector(".entry-delete")).not.toBeNull();
    expect(row.querySelector(".docs-edit")).not.toBeNull();
  });

  it("leaves a non-hook row untouched by the join", () => {
    _setHooksForTest([wsHook()]);
    const row = _renderRowForTest({
      category: "steering",
      name: "greet",
      path: "workspace/.kiro/hooks/greet.json",
    });
    expect(row.querySelector(".hook-toggle")).toBeNull();
  });

  it("renders a hook with no state as a plain document row", () => {
    // The hooks fetch is best-effort, so a row with no state degrades to open + delete.
    const row = _renderRowForTest(wsHookDoc());
    expect(row.querySelector(".hook-toggle")).toBeNull();
    expect(row.querySelector(".entry-delete")).not.toBeNull();
  });
});

// The third gate: a global hook's file is unreachable (container HOME is deny-listed by internal/filebrowse), so the
// activation surface goes too. The three gates must agree, not stack.
describe("the Hooks tab: a global hook is unreachable, not merely read-only", () => {
  const globalHook = (over: Partial<HookLike> = {}) =>
    wsHook({ scope: "global", file_path: "~/.kiro/hooks/greet.json", ...over });

  // A synthesized global row carries `hook_scope`, which the join keys on.
  const globalDoc = () =>
    wsHookDoc({
      path: "~/.kiro/hooks/greet.json",
      hook_file: "~/.kiro/hooks/greet.json",
      hook_scope: "global",
    });

  it("gives it neither an open surface nor a delete", () => {
    _setHooksForTest([globalHook()]);
    const row = _renderRowForTest(globalDoc());
    expect(row.querySelector(".entry-delete")).toBeNull();
    expect(row.querySelector(".docs-edit")).toBeNull();
  });

  it("offers no file action on a global row whose file could not be read", () => {
    // No entry: the row joins no state, and its scope alone must still withhold the workspace actions.
    const { entry: _entry, ...unread } = globalHook();
    _setHooksForTest([unread]);
    const row = _renderRowForTest(globalDoc());
    expect(row.querySelector(".entry-open")).toBeNull();
    expect(row.querySelector(".entry-delete")).toBeNull();
    expect(row.querySelector(".docs-edit")).toBeNull();
    expect(row.querySelector(".hook-toggle")).toBeNull();
  });

  it("makes the body INERT, not a disabled-looking button", () => {
    // A withheld row must not open a file on click, and a disabled button still announces itself.
    _setHooksForTest([globalHook()]);
    const row = _renderRowForTest(globalDoc());
    expect(row.querySelector(".entry-open")).toBeNull();
    const body = row.querySelector<HTMLElement>(".entry-body");
    expect(body?.tagName).toBe("DIV");
    expect(body?.getAttribute("role")).toBeNull();
    expect(body?.getAttribute("tabindex")).toBeNull();
    expect(body?.getAttribute("aria-label")).toBeNull();
  });

  it("does not open the file when its body is clicked or Entered", async () => {
    const { openFile } = await import("./editor-openers.js");
    vi.mocked(openFile).mockClear();
    _setHooksForTest([globalHook()]);
    const body = _renderRowForTest(globalDoc()).querySelector<HTMLElement>(".entry-body");
    expect(body).not.toBeNull();
    body?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    body?.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    expect(vi.mocked(openFile)).not.toHaveBeenCalled();
  });

  it("STILL offers the toggle, which is the point of the three gates agreeing", () => {
    // The toggle goes through POST /api/hooks/{id}/enabled (KAS writes the file), never the file surface.
    _setHooksForTest([globalHook({ enabled: true })]);
    const row = _renderRowForTest(globalDoc());
    expect((row.querySelector(".hook-toggle") as HTMLInputElement).checked).toBe(true);
  });

  it("says where the file is, since the row cannot open it", () => {
    _setHooksForTest([globalHook()]);
    const badge = _renderRowForTest(globalDoc()).querySelector(".docs-badge-global");
    expect(badge?.textContent).toBe("global");
    expect(badge?.getAttribute("data-tooltip")).toContain("~/.kiro/hooks/greet.json");
    expect(badge?.getAttribute("data-tooltip")).toContain("cannot be opened or deleted");
  });

  it("carries no git letter, whose lookup its path cannot answer", () => {
    // The workspace's own hook of the same name is dirty, so a suffix match would paint its letter here.
    setWorkspaceRoot("/workspace");
    _setReposForTest([repoStatus(".kiro", "hooks/greet.json", "M")]);
    _setHooksForTest([globalHook()]);
    expect(_renderRowForTest(globalDoc()).querySelector(".docs-git-letter")).toBeNull();
  });

  it("carries no git letter under a / work dir whose repository tracks a literal ~ directory", () => {
    // `/` + `~/.kiro/hooks/greet.json` is the absolute key of that tracked file.
    setWorkspaceRoot("/");
    _setReposForTest([repoStatus(".", "~/.kiro/hooks/greet.json", "M")]);
    _setHooksForTest([globalHook()]);
    expect(_renderRowForTest(globalDoc()).querySelector(".docs-git-letter")).toBeNull();
  });

  it("treats an absent scope as workspace, which is the safe direction", () => {
    // An older server sends no scope; defaulting to global would strip a workspace hook's affordances.
    _setHooksForTest([withoutScope(wsHook())]);
    const row = _renderRowForTest(wsHookDoc());
    expect(row.querySelector("button.entry-open")).not.toBeNull();
    expect(row.querySelector(".entry-delete")).not.toBeNull();
  });
});

describe("the Skills tab: MCP-served skills", () => {
  it("a home skill opens nothing, since the file API denies the container HOME", () => {
    const row = _renderRowForTest({
      category: "skill",
      name: "mine",
      path: "config/home/.kiro/skills/mine/SKILL.md",
      group: "~/.kiro/skills",
      scope: "home",
      read_only: true,
    });
    expect(row.querySelector(".entry-open")).toBeNull();
    expect(row.querySelector(".docs-edit")).toBeNull();
    expect(row.querySelector(".entry-delete")).toBeNull();
  });

  it("a home skill the file API serves keeps its open and delete", () => {
    const row = _renderRowForTest({
      category: "skill",
      name: "mine",
      path: "srv/work/kiro-state/skills/mine/SKILL.md",
      group: "/srv/work/kiro-state/skills",
      scope: "home",
    });
    expect(row.querySelector("button.entry-open")).not.toBeNull();
    expect(row.querySelector(".entry-delete")).not.toBeNull();
  });
});

// Global hooks have no docs row: kiroRoots() scans only the workspace, so they would vanish without synthesis.
describe("the Hooks tab: rows the file scan cannot see", () => {
  it("synthesizes a row for a global hook", () => {
    _setDocsForTest([]);
    _setHooksForTest([
      wsHook({
        scope: "global",
        file_path: "~/.kiro/hooks/format.json",
        name: "format",
        trigger: "PostFileSave",
        command: "make fmt",
      }),
    ]);
    const rows = _hookRowsForTest();
    expect(rows).toHaveLength(1);
    expect(rows[0]?.name).toBe("format");
    expect(rows[0]?.trigger).toBe("PostFileSave");
    expect(rows[0]?.action).toBe("make fmt");
    expect(rows[0]?.group).toBe("format.json");
  });

  it("does not duplicate a hook the scan already reported", () => {
    _setDocsForTest([wsHookDoc()]);
    _setHooksForTest([wsHook()]);
    const rows = _hookRowsForTest();
    expect(rows).toHaveLength(1);
    // The scanned row wins, keeping a path the editor and delete accept.
    expect(rows[0]?.path).toBe("workspace/.kiro/hooks/greet.json");
  });

  it("orders workspace rows before global ones, like the server's own list", () => {
    _setDocsForTest([wsHookDoc()]);
    _setHooksForTest([
      wsHook(),
      wsHook({
        id: "id-g",
        name: "format",
        scope: "global",
        file_path: "~/.kiro/hooks/format.json",
      }),
    ]);
    expect(_hookRowsForTest().map((d) => d.name)).toEqual(["greet", "format"]);
  });

  it("synthesizes nothing for a workspace hook the scan missed", () => {
    // An unscanned workspace hook means the surfaces disagree; inventing a row would get its affordances wrong.
    _setDocsForTest([]);
    _setHooksForTest([wsHook()]);
    expect(_hookRowsForTest()).toHaveLength(0);
  });

  it("keeps a global hook whose relative path and name a workspace hook shares", () => {
    // `hookPathKey` reduces both scopes to one tail, so without scope in the key the global state would win the workspace
    // row and the real global row would be dropped.
    _setDocsForTest([wsHookDoc()]);
    _setHooksForTest([
      wsHook({ id: "id-ws", enabled: true }),
      wsHook({
        id: "id-global",
        enabled: false,
        scope: "global",
        file_path: "~/.kiro/hooks/greet.json",
      }),
    ]);

    const rows = _hookRowsForTest();
    expect(rows).toHaveLength(2);
    expect(rows.map((d) => d.path)).toEqual([
      "workspace/.kiro/hooks/greet.json",
      "~/.kiro/hooks/greet.json",
    ]);

    const ws = _renderRowForTest(rows[0] as Parameters<typeof _renderRowForTest>[0]);
    const global = _renderRowForTest(rows[1] as Parameters<typeof _renderRowForTest>[0]);

    expect(ws.querySelector("[data-hook-id]")?.getAttribute("data-hook-id")).toBe("id-ws");
    expect(global.querySelector("[data-hook-id]")?.getAttribute("data-hook-id")).toBe("id-global");
    expect((ws.querySelector(".hook-toggle") as HTMLInputElement).checked).toBe(true);
    expect((global.querySelector(".hook-toggle") as HTMLInputElement).checked).toBe(false);

    expect(ws.querySelector("button.entry-open")).not.toBeNull();
    expect(ws.querySelector(".entry-delete")).not.toBeNull();
    expect(global.querySelector("button.entry-open")).toBeNull();
    expect(global.querySelector(".entry-delete")).toBeNull();
  });

  it("uses an askAgent hook's prompt as its subtitle", () => {
    // The scan sets Action from the command only, so the join fills an askAgent global hook's subtitle.
    _setDocsForTest([]);
    _setHooksForTest([
      withoutCommand(
        wsHook({
          scope: "global",
          file_path: "~/.kiro/hooks/ask.json",
          name: "ask",
          prompt: "Review the diff",
        }),
      ),
    ]);
    expect(_hookRowsForTest()[0]?.action).toBe("Review the diff");
  });
});

// Reconcile keeps a row by path+name, which a toggle does not move, so the update pass must repaint it.
describe("the Hooks tab: a kept row repaints when its state changes", () => {
  it("changes its signature when the hook's enabled flag flips", () => {
    _setHooksForTest([wsHook({ enabled: true })]);
    const on = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    _setHooksForTest([wsHook({ enabled: false })]);
    const off = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    expect(on).not.toBe(off);
  });

  it("changes its signature when the git letter changes", () => {
    setWorkspaceRoot("/workspace");
    const clean = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    _setReposForTest([repoStatus(".kiro", "hooks/greet.json", "M")]);
    const dirty = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    expect(clean).not.toBe(dirty);
  });

  it("keeps the signature stable for an unchanged row", () => {
    _setHooksForTest([wsHook()]);
    const a = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    const b = _renderRowForTest(wsHookDoc()).getAttribute("data-sig");
    expect(a).toBe(b);
    expect(a).not.toBeNull();
  });

  it("distinguishes two rows whose text could forge one signature", () => {
    // Every component is arbitrary text, so keyenc's join stops a separator impersonating a field boundary.
    const a = _renderRowForTest(wsHookDoc({ name: "a:b", action: "c" })).getAttribute("data-sig");
    const b = _renderRowForTest(wsHookDoc({ name: "a", action: "b:c" })).getAttribute("data-sig");
    expect(a).not.toBe(b);
  });
});

// `settings_updated` does not fire for a hook file, and the scan is memoized on directory mtime and names, so an
// in-place edit needs `hooks_changed` (from KAS's `_kiro/hooks/didChange`). Wired once: initDocsView has an `inited` flag.

describe("the Hooks tab: staying current", () => {
  let sseHandlers: Map<string, () => void>;
  let busHandlers: Map<string, () => void>;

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
        <div data-docs-panel="hooks" class="docs-panel hidden"></div>
        <div data-docs-panel="specs" class="docs-panel hidden"></div>
      </div>`;
    // The shipped hint, so the test reads the markup the page carries.
    const shipped = new DOMParser()
      .parseFromString(indexHtml, "text/html")
      .getElementById("docs-untrusted-hint");
    document.getElementById("docs-header")?.after(document.importNode(shipped!, true));
    // Both SSE handlers skip work while offsetParent is null; forced truthy to exercise the open page.
    Object.defineProperty(document.getElementById("docs-view"), "offsetParent", {
      get: () => document.body,
      configurable: true,
    });

    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage());
    const { onSSE } = await import("./bus.js");
    // Activation init, the row's sub-tab and the fetch are separate doors; `toggleDocsView` only toggles the tab.
    const { showDocsTab, refreshDocsView } = await import("./docs.js");
    showDocsTab();
    docsRoute.value = "hooks";
    refreshDocsView();
    sseHandlers = new Map(vi.mocked(onSSE).mock.calls.map((c) => [c[0], c[1] as () => void]));
    busHandlers = busCapture;
  });

  it("says workspace content does not load only while the running engine is untrusted", async () => {
    const { adoptEngineStatus } = await import("./engine-status.js");
    const hint = document.getElementById("docs-untrusted-hint") as HTMLElement;
    expect(hint.closest("#docs-view")).not.toBeNull();
    expect(hint.classList.contains("section-hint")).toBe(true);
    expect(hint.textContent).toBe(
      "The agent engine is untrusted: steering, skills, agents and hooks from the workspace are listed here but do not load.",
    );
    // No status yet: nothing says the engine is untrusted.
    expect(hint.hidden).toBe(true);
    let seq = 0;
    const status = (untrusted: boolean, state: EngineStatus["state"] = "ready"): EngineStatus => {
      seq += 1;
      return {
        version: { boot_ms: 1_760_000_000_000, seq },
        since: "2026-10-16T00:00:00Z",
        state,
        busy: { turns: [], runs: [], jobs: [] },
        // A stored Untrusted waiting for the restart: the engine running is still trusted.
        restart: {
          pending: !untrusted,
          reasons: untrusted ? [] : ["workspace_trust"],
          config_unreadable: false,
        },
        unavailable: false,
        untrusted,
      };
    };
    adoptEngineStatus(status(false));
    expect(hint.hidden).toBe(true);
    adoptEngineStatus(status(true));
    expect(hint.hidden).toBe(false);
    adoptEngineStatus(status(false));
    expect(hint.hidden).toBe(true);
    // A down engine after a failed untrusted start runs nothing, so the hint keys on a running engine only.
    adoptEngineStatus(status(true, "down"));
    expect(hint.hidden).toBe(true);
  });

  it("mcp skill rows are read-only and grouped by server, and follow the server's status", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockImplementation(
      serveDocsPage({
        docs: [
          {
            category: "skill",
            name: "local",
            path: "workspace/.kiro/skills/local/SKILL.md",
            group: ".kiro/skills",
            scope: "workspace",
          },
        ],
        truncated: false,
      }),
    );
    document
      .getElementById("docs-view")
      ?.insertAdjacentHTML("beforeend", '<div data-docs-panel="skills" class="docs-panel"></div>');
    const { refreshDocsView } = await import("./docs.js");
    const { mcpState } = await import("./mcp-state.js");
    docsRoute.value = "skills";
    refreshDocsView();
    const panel = document.querySelector('[data-docs-panel="skills"]');
    const titles = (): (string | null)[] =>
      [...(panel?.querySelectorAll(".entry-title") ?? [])].map((t) => t.textContent);
    await vi.waitFor(() => {
      expect(titles()).toEqual(["local"]);
    });
    mcpState.applyStatusFrame(
      "docs-server",
      {
        name: "docs-server",
        state: "connected",
        origin: "user",
        skills: [{ handle: "mcp/docs-server::write", name: "write", description: "Write docs" }],
      },
      { kind: "mcp_status", ref: "", version: "1" },
    );
    await vi.waitFor(() => {
      expect(titles()).toEqual(["local", "write"]);
    });
    expect(panel?.textContent).toContain("mcp/docs-server");
    const mcpRow = panel?.querySelector(
      `[data-key="${CSS.escape(joinKey("d", "mcp/docs-server::write", "write"))}"]`,
    );
    expect(mcpRow?.textContent).toContain("Write docs");
    expect(mcpRow?.querySelector(".entry-open")).toBeNull();
    expect(mcpRow?.querySelector(".docs-edit")).toBeNull();
    expect(mcpRow?.querySelector(".entry-delete")).toBeNull();
    mcpState.applyStatusFrame("docs-server", undefined, {
      kind: "mcp_status",
      ref: "",
      version: "2",
    });
    await vi.waitFor(() => {
      expect(titles()).toEqual(["local"]);
    });
    panel?.remove();
    docsRoute.value = "hooks";
  });

  it("badges a steering doc KAS reported an issue for, and refetches on steering_issues_changed", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const path = "workspace/.kiro/steering/api.md";
    vi.mocked(apiGetTyped)
      .mockClear()
      .mockImplementation(
        serveDocsPage(
          { docs: [{ category: "steering", name: "api", path }], truncated: false },
          {
            issues: {
              [path]: [
                { code: "contextReferenceUnresolved", remediation: "Fix the #[[file:x]] path" },
                {
                  code: "always_size",
                  reason: "41,000 characters, recommended under 40,000",
                  remediation: "Set inclusion: auto.",
                },
              ],
            },
          },
        ),
      );
    const { refreshDocsView } = await import("./docs.js");
    docsRoute.value = "steering";
    refreshDocsView();
    sseHandlers.get("steering_issues_changed")?.();
    const panel = document.querySelector('[data-docs-panel="steering"]');
    await vi.waitFor(() => {
      expect(panel?.querySelector(".docs-badge-warn")?.textContent).toBe("2 issues");
    });
    expect(panel?.querySelector(".docs-badge-warn")?.getAttribute("data-tooltip")).toBe(
      "Fix the #[[file:x]] path · Set inclusion: auto.",
    );
    // A finding on a row is the row's badge, never the tab's line.
    expect(document.querySelector(".docs-size-warning")?.hasAttribute("hidden") ?? true).toBe(true);
    expect(vi.mocked(apiGetTyped)).toHaveBeenCalledWith(ISSUES_PATH, expect.anything());
    docsRoute.value = "hooks";
  });

  it("shows the always-on steering total and unplaced size findings above the Steering list", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const path = "workspace/.kiro/steering/api.md";
    const inventory = { docs: [{ category: "steering", name: "api", path }], truncated: false };
    const over = {
      issues: {
        "config/home/.kiro/steering/custom.md": [
          {
            code: "always_size",
            reason: "52,000 characters, recommended under 40,000",
            remediation: "Make the file smaller.",
          },
        ],
      },
      always_total: {
        code: "always_size",
        reason: "161,000 characters, recommended under 100,000",
        remediation: "Set some of them to inclusion: auto.",
      },
    };
    vi.mocked(apiGetTyped).mockClear().mockImplementation(serveDocsPage(inventory, over));
    const { refreshDocsView } = await import("./docs.js");
    docsRoute.value = "steering";
    refreshDocsView();
    const line = (): Element | null => document.querySelector(".docs-size-warning");
    await vi.waitFor(() => {
      expect([...(line()?.children ?? [])].map((c) => c.textContent)).toEqual([
        "Always-included steering: 161,000 characters, recommended under 100,000. Set some of them to inclusion: auto.",
        "config/home/.kiro/steering/custom.md: 52,000 characters, recommended under 40,000. Make the file smaller.",
      ]);
    });
    expect(line()?.hasAttribute("hidden")).toBe(false);
    // Above the list, inside the page.
    const panel = document.querySelector('[data-docs-panel="steering"]');
    expect(line()?.nextElementSibling).toBe(panel);

    // Another tab does not carry the Steering tab's line.
    docsRoute.value = "hooks";
    await vi.waitFor(() => {
      expect(line()?.hasAttribute("hidden")).toBe(true);
    });

    // KAS re-measured under the limits: the line clears.
    docsRoute.value = "steering";
    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage(inventory));
    sseHandlers.get("steering_issues_changed")?.();
    await vi.waitFor(() => {
      expect(line()?.hasAttribute("hidden")).toBe(true);
    });
    docsRoute.value = "hooks";
  });

  it("keeps the documents with their time when they cannot be read again, until a try answers", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const path = "workspace/.kiro/steering/kept.md";
    const inventory = { docs: [{ category: "steering", name: "kept", path }], truncated: false };
    const { refreshDocsView } = await import("./docs.js");
    const panel = document.querySelector('[data-docs-panel="steering"]');
    docsRoute.value = "steering";
    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage(inventory));
    refreshDocsView();
    await vi.waitFor(() => {
      expect(panel?.textContent).toContain("kept");
    });

    const page = serveDocsPage(inventory);
    vi.mocked(apiGetTyped).mockImplementation(((p: string, decode: (v: unknown) => unknown) =>
      p === DOCS_PATH ? Promise.resolve(null) : page(p, decode)) as typeof apiGetTyped);
    refreshDocsView();
    await vi.waitFor(() => {
      expect(panel?.querySelector(".read-failed")?.textContent).toMatch(
        /^As of .+\. Could not load \.kiro documents again\./,
      );
    });
    expect(panel?.textContent).toContain("kept");

    vi.mocked(apiGetTyped).mockImplementation(page);
    panel?.querySelector<HTMLButtonElement>(".read-failed button")?.click();
    await vi.waitFor(() => {
      expect(panel?.querySelector(".read-failed")).toBeNull();
    });
    expect(panel?.textContent).toContain("kept");
    docsRoute.value = "hooks";
  });

  it("standing badge: names the layer that replaced a row, on that row only, and follows config_standing_changed", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const replaced = "workspace/.kiro/steering/api.md";
    const active = "workspace/.kiro/steering/style.md";
    const inventory = {
      docs: [
        { category: "steering", name: "api", path: replaced },
        { category: "steering", name: "style", path: active },
      ],
      truncated: false,
    };
    vi.mocked(apiGetTyped).mockClear().mockImplementation(serveDocsPage(inventory));
    const { refreshDocsView } = await import("./docs.js");
    docsRoute.value = "steering";
    refreshDocsView();
    const panel = document.querySelector('[data-docs-panel="steering"]');
    const row = (path: string): Element | null | undefined =>
      panel?.querySelector(
        `[data-key="${CSS.escape(joinKey("d", path, path === replaced ? "api" : "style"))}"]`,
      );
    await vi.waitFor(() => {
      expect(row(active)).not.toBeNull();
    });
    expect(panel?.querySelector(".docs-badge-standing")).toBeNull();

    vi.mocked(apiGetTyped).mockImplementation(
      serveDocsPage(inventory, undefined, {
        standing: [
          {
            type: "steering",
            key: replaced,
            kind: "displaced",
            decided_by: "user-local",
            decided_by_name: "Local Settings (~/.kiro)",
            compose: "override",
          },
        ],
        load_errors: {},
      }),
    );
    sseHandlers.get("config_standing_changed")?.();
    await vi.waitFor(() => {
      expect(row(replaced)?.querySelector(".docs-badge-standing")?.textContent).toBe(
        "Replaced by Local Settings (~/.kiro)",
      );
    });
    expect(row(replaced)?.querySelector(".docs-badge-standing")?.getAttribute("data-tooltip")).toBe(
      "Local Settings (~/.kiro) has an item that replaces this one (compose rule: override).",
    );
    expect(row(active)?.querySelector(".docs-badge-standing")).toBeNull();
    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage(inventory));
    sseHandlers.get("config_standing_changed")?.();
    await vi.waitFor(() => {
      expect(panel?.querySelector(".docs-badge-standing")).toBeNull();
    });
    docsRoute.value = "hooks";
  });

  it("agent load error under the badge: shown on its row whatever the row's standing", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const broken = "workspace/.kiro/agents/broken.json";
    const both = "workspace/repo/.kiro/agents/broken.json";
    const inventory = {
      docs: [
        { category: "agent", name: "broken", path: broken, description: "reviews code" },
        { category: "agent", name: "broken", path: both },
      ],
      truncated: false,
    };
    const loadError = {
      at: "2026-10-16T00:00:00Z",
      reason_code: "invalid_config",
      error: "expected value at line 1",
    };
    vi.mocked(apiGetTyped)
      .mockClear()
      .mockImplementation(
        serveDocsPage(inventory, undefined, {
          standing: [
            {
              type: "agent",
              key: both,
              kind: "disabled",
              decided_by: "workspace",
              decided_by_name: "Workspace",
            },
          ],
          load_errors: { [broken]: loadError, [both]: loadError },
        }),
      );
    document
      .getElementById("docs-view")
      ?.insertAdjacentHTML("beforeend", '<div data-docs-panel="agents" class="docs-panel"></div>');
    const { refreshDocsView } = await import("./docs.js");
    docsRoute.value = "agents";
    refreshDocsView();
    const panel = document.querySelector('[data-docs-panel="agents"]');
    const row = (path: string): Element | null | undefined =>
      panel?.querySelector(`[data-key="${CSS.escape(joinKey("d", path, "broken"))}"]`);
    const errorLine = (path: string): string | null | undefined =>
      row(path)?.querySelector(".entry-sub-error")?.textContent;
    await vi.waitFor(() => {
      expect(errorLine(broken)).toBe(
        "kiro-cli could not load this agent: expected value at line 1",
      );
    });
    expect(row(broken)?.textContent).toContain("reviews code");
    expect(row(broken)?.querySelector(".docs-badge-standing")).toBeNull();
    expect(errorLine(both)).toBe("kiro-cli could not load this agent: expected value at line 1");
    expect(row(both)?.querySelector(".docs-badge-standing")?.textContent).toBe("Off by Workspace");
    panel?.remove();
    docsRoute.value = "hooks";
  });

  it("a skill kiro-cli did not load shows Not loaded and its reason", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const refused = "workspace/.kiro/skills/my-skill/SKILL.md";
    const loaded = "workspace/.kiro/skills/review/SKILL.md";
    const agent = "workspace/.kiro/agents/legacy.json";
    const old = "2026-11-19T00:00:00Z";
    const inventory = {
      docs: [
        {
          category: "skill",
          name: "My Skill",
          path: refused,
          description: "Triage a bug",
          modified_at: old,
          kas_refusal: "skill_name_invalid",
        },
        { category: "skill", name: "review", path: loaded, modified_at: old },
        {
          category: "agent",
          name: "legacy",
          path: agent,
          modified_at: old,
          kas_refusal: "agent_cli_only",
        },
      ],
      truncated: false,
    };
    vi.mocked(apiGetTyped)
      .mockClear()
      .mockImplementation(
        serveDocsPage(inventory, undefined, {
          standing: [],
          load_errors: {
            [agent]: {
              at: "2026-11-20T00:00:00Z",
              reason_code: "cli_only_agent",
              error: "needs permissions",
            },
          },
          loaded: { scope: "workspace/.kiro", keys: [loaded], read_at: "2026-11-20T00:00:00Z" },
        }),
      );
    document
      .getElementById("docs-view")
      ?.insertAdjacentHTML(
        "beforeend",
        '<div data-docs-panel="skills" class="docs-panel"></div><div data-docs-panel="agents" class="docs-panel"></div>',
      );
    const { refreshDocsView } = await import("./docs.js");
    docsRoute.value = "skills";
    refreshDocsView();
    const row = (tab: string, path: string, name: string): Element | null | undefined =>
      document
        .querySelector(`[data-docs-panel="${tab}"]`)
        ?.querySelector(`[data-key="${CSS.escape(joinKey("d", path, name))}"]`);
    const badge = (r: Element | null | undefined): string | null | undefined =>
      r?.querySelector(".docs-badge-warn")?.textContent;
    const reason =
      "kiro-cli did not load this skill: its name must be 1 to 64 lowercase letters, digits and single inner hyphens";
    await vi.waitFor(() => {
      expect(
        row("skills", refused, "My Skill")?.querySelector(".entry-sub-error")?.textContent,
      ).toBe(reason);
    });
    expect(badge(row("skills", refused, "My Skill"))).toBe("Not loaded");
    expect(
      row("skills", refused, "My Skill")
        ?.querySelector(".docs-badge-warn")
        ?.getAttribute("data-tooltip"),
    ).toBe(reason);
    expect(badge(row("skills", loaded, "review"))).toBeUndefined();
    expect(row("skills", loaded, "review")?.querySelector(".entry-sub-error")).toBeNull();

    docsRoute.value = "agents";
    await vi.waitFor(() => {
      expect(row("agents", agent, "legacy")?.querySelector(".entry-sub-error")?.textContent).toBe(
        "kiro-cli could not load this agent: needs permissions",
      );
    });
    expect(badge(row("agents", agent, "legacy"))).toBe("Not loaded");

    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage(inventory));
    sseHandlers.get("config_standing_changed")?.();
    await vi.waitFor(() => {
      expect(badge(row("agents", agent, "legacy"))).toBeUndefined();
    });
    document.querySelector('[data-docs-panel="skills"]')?.remove();
    document.querySelector('[data-docs-panel="agents"]')?.remove();
    docsRoute.value = "hooks";
  });

  // The server names an unnamed hook after its file, so one file can give two rows one path and name.
  it("renders two hooks sharing a file and a name as two rows, and leaves neither behind", async () => {
    const { _renderActiveForTest } = await import("./docs.js");
    const panel = document.querySelector('[data-docs-panel="hooks"]');
    const titles = (): string[] =>
      [...(panel?.querySelectorAll(".entry-title") ?? [])].map((t) => t.textContent);
    const toggles = (): [boolean, string | null | undefined][] =>
      [...(panel?.querySelectorAll<HTMLInputElement>(".hook-toggle") ?? [])].map((t) => [
        t.checked,
        t.closest("[data-hook-id]")?.getAttribute("data-hook-id"),
      ]);
    docsRoute.value = "hooks";
    _setDocsForTest([
      wsHookDoc({ trigger: "Manual", action: "echo one" }),
      wsHookDoc({ trigger: "Manual", action: "echo two", hook_index: 1 }),
    ]);
    _setHooksForTest([
      wsHook({ id: "id-one", command: "echo one", enabled: true }),
      wsHook({ id: "id-two", command: "echo two", enabled: false, index: 1 }),
    ]);
    _renderActiveForTest();
    expect(titles()).toEqual(["greet", "greet"]);
    expect(panel?.textContent).toContain("echo one");
    expect(panel?.textContent).toContain("echo two");
    // Each row joins its own hook, so its toggle shows and flips that hook.
    expect(toggles()).toEqual([
      [true, "id-one"],
      [false, "id-two"],
    ]);

    _setDocsForTest([wsHookDoc({ name: "wave", action: "echo wave" })]);
    _renderActiveForTest();
    expect(titles()).toEqual(["wave"]);
  });

  // A synthesized row is built from its hook, entry identity included, so any name keeps the toggle.
  it("keeps the toggle on a global hook whose name holds a backtick", async () => {
    const { _renderActiveForTest } = await import("./docs.js");
    const panel = document.querySelector('[data-docs-panel="hooks"]');
    docsRoute.value = "hooks";
    _setDocsForTest([]);
    _setHooksForTest([
      wsHook({
        id: "id-g",
        scope: "global",
        file_path: "~/.kiro/hooks/g.json",
        name: "Run `lint`",
      }),
      wsHook({
        id: "id-h",
        scope: "global",
        file_path: "~/.kiro/hooks/g.json",
        name: "plain",
        index: 1,
      }),
    ]);
    _renderActiveForTest();
    const ids = [...(panel?.querySelectorAll(".hook-toggle") ?? [])].map((t) =>
      t.closest("[data-hook-id]")?.getAttribute("data-hook-id"),
    );
    expect(ids).toEqual(["id-g", "id-h"]);
    expect([...(panel?.querySelectorAll(".entry-title") ?? [])].map((t) => t.textContent)).toEqual([
      "Run `lint`",
      "plain",
    ]);
  });

  // The scan defuses a name (a tab reads as a space) and both sides name the same file differently, so each row
  // joins its hook by the hook file's workspace-relative path and the hook's place in it.
  it("gives each toggle its own hook when the scan and /api/hooks spell a name differently", async () => {
    const { _renderActiveForTest } = await import("./docs.js");
    const panel = document.querySelector('[data-docs-panel="hooks"]');
    const ids = (): (string | null | undefined)[] =>
      [...(panel?.querySelectorAll(".entry-row, [data-key]") ?? [])]
        .filter((r) => r.querySelector(".entry-title") !== null)
        .map((r) =>
          r.querySelector(".hook-toggle")?.closest("[data-hook-id]")?.getAttribute("data-hook-id"),
        );
    docsRoute.value = "hooks";
    _setDocsForTest([
      wsHookDoc({ name: "Run checks", action: "make check", hook_index: 0 }),
      wsHookDoc({ name: "Run checks", action: "make lint", hook_index: 1 }),
    ]);
    _setHooksForTest([
      wsHook({
        id: "id-tab",
        name: "Run\tchecks",
        command: "make check",
        index: 0,
      }),
      wsHook({ id: "id-space", name: "Run checks", command: "make lint", index: 1 }),
    ]);
    _renderActiveForTest();
    expect(ids()).toEqual(["id-tab", "id-space"]);
  });

  // The two reads can disagree while a file changes; a hook at the row's place under another name is not the row's.
  it("gives a row no toggle when the hook at its place carries another name", () => {
    _setHooksForTest([wsHook({ id: "id-next", name: "wave", entry: "e-wave", index: 0 })]);
    const row = _renderRowForTest(wsHookDoc({ name: "greet", hook_index: 0 }));
    expect(row.querySelector(".hook-toggle")).toBeNull();
  });

  // Two hooks of one name traded places between the two reads: each row's place now holds the
  // other's definition, so neither row may toggle it.
  it("gives no toggle to a row whose place now holds another definition of the same name", async () => {
    const { _renderActiveForTest } = await import("./docs.js");
    const panel = document.querySelector('[data-docs-panel="hooks"]');
    docsRoute.value = "hooks";
    _setDocsForTest([
      wsHookDoc({ action: "echo one", hook_index: 0, hook_entry: "p-one" }),
      wsHookDoc({ action: "echo two", hook_index: 1, hook_entry: "p-two" }),
    ]);
    _setHooksForTest([
      wsHook({ id: "id-0", command: "echo two", index: 0, entry: "p-two" }),
      wsHook({ id: "id-1", command: "echo one", index: 1, entry: "p-one" }),
    ]);
    _renderActiveForTest();
    expect(panel?.querySelectorAll(".entry-title")).toHaveLength(2);
    expect(panel?.querySelectorAll(".hook-toggle")).toHaveLength(0);
  });

  it("keeps two repositories' same-named hook files apart", async () => {
    const { _renderActiveForTest } = await import("./docs.js");
    const panel = document.querySelector('[data-docs-panel="hooks"]');
    const ids = (): (string | null | undefined)[] =>
      [...(panel?.querySelectorAll(".hook-toggle") ?? [])].map((t) =>
        t.closest("[data-hook-id]")?.getAttribute("data-hook-id"),
      );
    docsRoute.value = "hooks";
    _setDocsForTest([
      wsHookDoc({
        path: "workspace/a/.kiro/hooks/greet.json",
        hook_file: "a/.kiro/hooks/greet.json",
      }),
      wsHookDoc({
        path: "workspace/b/.kiro/hooks/greet.json",
        hook_file: "b/.kiro/hooks/greet.json",
      }),
    ]);
    _setHooksForTest([
      wsHook({ id: "id-b", file_path: "b/.kiro/hooks/greet.json" }),
      wsHook({ id: "id-a", file_path: "a/.kiro/hooks/greet.json" }),
    ]);
    _renderActiveForTest();
    expect(ids()).toEqual(["id-a", "id-b"]);
  });

  it("refetches the inventory when kiro_docs_changed arrives", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockClear().mockImplementation(serveDocsPage());

    sseHandlers.get("kiro_docs_changed")?.();

    expect(vi.mocked(apiGetTyped)).toHaveBeenCalledWith(
      DOCS_PATH,
      expect.anything(),
      expect.anything(),
    );
  });

  it("after a rename the Prompts list shows the new name", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const prompt = (name: string): unknown => ({
      category: "prompt",
      name,
      path: `workspace/.kiro/prompts/${name}.md`,
      description: "Remember this.",
    });
    vi.mocked(apiGetTyped)
      .mockClear()
      .mockImplementation(serveDocsPage({ docs: [prompt("Remember")], truncated: false }));
    document
      .getElementById("docs-view")
      ?.insertAdjacentHTML("beforeend", '<div data-docs-panel="prompts" class="docs-panel"></div>');
    const { refreshDocsView } = await import("./docs.js");
    docsRoute.value = "prompts";
    refreshDocsView();
    const panel = document.querySelector('[data-docs-panel="prompts"]');
    const titles = (): string[] =>
      [...(panel?.querySelectorAll(".entry-name") ?? [])].map((t) => t.textContent);
    await vi.waitFor(() => {
      expect(titles()).toEqual(["Remember"]);
    });

    vi.mocked(apiGetTyped).mockImplementation(
      serveDocsPage({ docs: [prompt("Recall")], truncated: false }),
    );
    sseHandlers.get("kiro_docs_changed")?.();
    await vi.waitFor(() => {
      expect(titles()).toEqual(["Recall"]);
    });
    panel?.remove();
    docsRoute.value = "hooks";
  });

  it("subscribes to hooks_changed, not only to settings_updated", () => {
    expect([...sseHandlers.keys()]).toContain("hooks_changed");
    expect([...sseHandlers.keys()]).toContain("settings_updated");
  });

  it("refetches BOTH halves when a hook file changes underneath it", async () => {
    // Both: a hand edit can change the body or the enabled flag.
    const { apiGetTyped } = await import("./api-client.js");
    // This project's vitest resets the implementation with the call log, and an unresolved fetch throws.
    vi.mocked(apiGetTyped).mockClear().mockImplementation(serveDocsPage());

    sseHandlers.get("hooks_changed")?.();

    expect(vi.mocked(apiGetTyped)).toHaveBeenCalledWith(
      DOCS_PATH,
      expect.anything(),
      expect.anything(),
    );
    expect(vi.mocked(apiGetTyped)).toHaveBeenCalledWith("/api/hooks", expect.anything());
  });

  // A read the server refused while no engine was ready is asked again when the engine is back.
  it("re-asks a refused hook-state read when the engine is back, and not one that answered", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const ready = busHandlers.get("engine:ready");
    expect(ready, "the page listens for the engine's return").toBeDefined();
    const serve = serveDocsPage();
    vi.mocked(apiGetTyped)
      .mockClear()
      .mockImplementation((path, decode) =>
        path === "/api/hooks" ? Promise.resolve(null) : serve(path, decode),
      );
    sseHandlers.get("hooks_changed")?.();
    await vi.waitFor(() => {
      expect(vi.mocked(apiGetTyped)).toHaveBeenCalledWith("/api/hooks", expect.anything());
    });
    await Promise.resolve();
    vi.mocked(apiGetTyped).mockClear().mockImplementation(serve);

    ready?.();
    expect(vi.mocked(apiGetTyped)).toHaveBeenCalledWith("/api/hooks", expect.anything());
    await Promise.resolve();
    await Promise.resolve();
    vi.mocked(apiGetTyped).mockClear();
    ready?.();
    expect(vi.mocked(apiGetTyped), "a read that answered").not.toHaveBeenCalled();
  });

  it("reads hook state once more after the engine came back during a read", async () => {
    const { apiGetTyped } = await import("./api-client.js");
    const serve = serveDocsPage();
    let held = true;
    let release = (): void => undefined;
    vi.mocked(apiGetTyped)
      .mockClear()
      .mockImplementation((path, decode) => {
        if (path === "/api/hooks" && held) {
          held = false;
          return new Promise((r) => {
            release = () => {
              r(serve(path, decode));
            };
          });
        }
        return serve(path, decode);
      });
    const hookReads = (): number =>
      vi.mocked(apiGetTyped).mock.calls.filter((c) => c[0] === "/api/hooks").length;
    sseHandlers.get("hooks_changed")?.();
    await vi.waitFor(() => {
      expect(hookReads()).toBe(1);
    });

    busHandlers.get("engine:ready")?.();
    busHandlers.get("engine:ready")?.();
    await Promise.resolve();
    expect(hookReads(), "no second read beside the one out").toBe(1);
    release();
    await vi.waitFor(() => {
      expect(hookReads(), "one more read after it").toBe(2);
    });
  });

  it("dispatches the toggle for the row it was clicked on", async () => {
    const { setHookEnabled } = await import("./actions/hooks.js");
    const { _setDocsForTest, _setHooksForTest, _renderActiveForTest } = await import("./docs.js");
    const ok = Object.assign(Promise.resolve(null), {
      abort: vi.fn(),
      outcome: Promise.resolve({ status: "success", value: undefined }),
    });
    vi.mocked(setHookEnabled.dispatch)
      .mockClear()
      .mockReturnValue(ok as never);
    // The handler chains into loadHookState, so its fetch is armed too.
    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockImplementation(serveDocsPage());

    _setDocsForTest([wsHookDoc()]);
    _setHooksForTest([wsHook({ enabled: true })]);
    _renderActiveForTest();

    const toggle = document
      .querySelector('[data-docs-panel="hooks"]')
      ?.querySelector<HTMLInputElement>(".hook-toggle");
    expect(toggle).not.toBeNull();
    toggle!.checked = false;
    toggle!.dispatchEvent(new Event("change", { bubbles: true }));

    expect(vi.mocked(setHookEnabled.dispatch)).toHaveBeenCalledWith({
      id: "id-greet",
      entry: "e0",
      enabled: false,
    });
  });

  it("repaints a kept row when only its entry's identity changed", async () => {
    const { _setDocsForTest, _setHooksForTest, _renderActiveForTest } = await import("./docs.js");
    _setDocsForTest([wsHookDoc()]);
    _setHooksForTest([wsHook()]);
    _renderActiveForTest();
    const holder = (): HTMLElement | null =>
      document
        .querySelector('[data-docs-panel="hooks"]')
        ?.querySelector<HTMLElement>("[data-hook-entry]") ?? null;
    expect(holder()?.getAttribute("data-hook-entry")).toBe("e0");
    // A timeout edit changes the identity and nothing the row shows.
    _setDocsForTest([wsHookDoc({ hook_entry: "e1" })]);
    _setHooksForTest([wsHook({ entry: "e1" })]);
    _renderActiveForTest();
    expect(holder()?.getAttribute("data-hook-entry")).toBe("e1");
  });

  it("puts a refused toggle back and reads both lists again", async () => {
    const { setHookEnabled } = await import("./actions/hooks.js");
    const { _setDocsForTest, _setHooksForTest, _renderActiveForTest } = await import("./docs.js");
    const { apiGetTyped } = await import("./api-client.js");
    const reads: string[] = [];
    const serve = serveDocsPage();
    vi.mocked(apiGetTyped).mockImplementation((path: string, decode: (v: unknown) => unknown) => {
      reads.push(path);
      return serve(path, decode);
    });
    const refused = Object.assign(Promise.resolve(null), {
      abort: vi.fn(),
      outcome: Promise.resolve({
        status: "error",
        error: { message: "changed", code: "hook_changed" },
      }),
    });
    vi.mocked(setHookEnabled.dispatch)
      .mockClear()
      .mockReturnValue(refused as never);
    _setDocsForTest([wsHookDoc()]);
    _setHooksForTest([wsHook({ enabled: true })]);
    _renderActiveForTest();
    const toggle = document
      .querySelector('[data-docs-panel="hooks"]')
      ?.querySelector<HTMLInputElement>(".hook-toggle");
    toggle!.checked = false;
    toggle!.dispatchEvent(new Event("change", { bubbles: true }));
    await vi.waitFor(() => {
      expect(reads).toContain("/api/hooks");
      expect(reads).toContain(DOCS_PATH);
    });
    expect(toggle!.checked).toBe(true);
  });

  it("ignores a change event that is not a hook toggle", async () => {
    const { setHookEnabled } = await import("./actions/hooks.js");
    // The listener is delegated on the whole page, so it must ignore other controls.
    const other = document.createElement("input");
    other.type = "checkbox";
    document.getElementById("docs-view")?.appendChild(other);
    vi.mocked(setHookEnabled.dispatch).mockClear();
    other.dispatchEvent(new Event("change", { bubbles: true }));
    expect(vi.mocked(setHookEnabled.dispatch)).not.toHaveBeenCalled();
    other.remove();
  });

  // Every category scrolls in `#docs-view`: each one is its own page, so it opens at its own place.
  it("opens each category at its own scroll position, the top for one not read before", async () => {
    const view = document.getElementById("docs-view") as HTMLElement;
    const panels = ["steering", "hooks", "specs"].map(
      (tab) => document.querySelector<HTMLElement>(`[data-docs-panel="${tab}"]`) as HTMLElement,
    );
    view.style.cssText = "overflow-y: auto; block-size: 200px";
    for (const p of panels) {
      p.style.minBlockSize = "4000px";
    }
    const readAt = async (top: number): Promise<void> => {
      const done = new Promise((r) => {
        view.addEventListener("scroll", r, { once: true });
      });
      view.scrollTop = top;
      await done;
    };
    try {
      docsRoute.value = "steering";
      await readAt(900);
      docsRoute.value = "specs";
      expect(view.scrollTop, "Specs was never read").toBe(0);
      docsRoute.value = "steering";
      expect(view.scrollTop, "Steering comes back where it was read").toBe(900);
    } finally {
      view.style.cssText = "";
      for (const p of panels) {
        p.style.minBlockSize = "";
      }
      docsRoute.value = "hooks";
    }
  });
});

// Forcing the sub-tab on every activation discarded the reader's sub-tab, so activation and fetch are separate.

describe("showDocsTab and refreshDocsView", () => {
  function panel(tab: string): HTMLElement | null {
    return document.querySelector<HTMLElement>(`[data-docs-panel="${tab}"]`);
  }

  beforeEach(async () => {
    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockClear().mockImplementation(serveDocsPage());
  });

  it("a re-activation leaves the reader's sub-tab where it was", async () => {
    const { showDocsTab } = await import("./docs.js");
    docsRoute.value = "hooks";
    expect(panel("hooks")?.classList.contains("hidden")).toBe(false);

    showDocsTab();

    expect(panel("hooks")?.classList.contains("hidden")).toBe(false);
    expect(panel("steering")?.classList.contains("hidden")).toBe(true);
  });

  it("the activation fetches nothing and the refresh fetches", async () => {
    const { showDocsTab, refreshDocsView } = await import("./docs.js");
    const { apiGetTyped } = await import("./api-client.js");
    const inventoryReads = (): string[] =>
      vi
        .mocked(apiGetTyped)
        .mock.calls.map((c) => c[0])
        .filter((p) => p === DOCS_PATH);

    showDocsTab();
    expect(inventoryReads()).toEqual([]);

    refreshDocsView();
    expect(inventoryReads()).toEqual([DOCS_PATH]);
  });

  it("arms no placeholder for a category with no documents once the inventory answered", async () => {
    // An empty category and an unread one look identical, and a gap reaches this refresh with no tab switch.
    const { apiGetTyped } = await import("./api-client.js");
    let settle = (_v: unknown): void => {
      /* replaced below */
    };
    // Pending across the show delay, or the answer cancels the timer whatever the arm decided.
    vi.mocked(apiGetTyped).mockImplementation(
      serveDocsPage(
        new Promise((resolve) => {
          settle = resolve as (v: unknown) => void;
        }),
      ),
    );
    vi.useFakeTimers();
    try {
      const { refreshDocsView } = await import("./docs.js");
      docsRoute.value = "steering";
      refreshDocsView();
      await vi.advanceTimersByTimeAsync(150);

      const steering = panel("steering");
      expect(steering).not.toBeNull();
      expect(steering?.querySelector(".entry-skel")).toBeNull();
    } finally {
      settle({ docs: [], truncated: false });
      vi.useRealTimers();
    }
  });
});

// A group is a label plus its own list card, so a header does not read as a row.

describe("grouped tabs render one section per group", () => {
  function panel(tab: string): HTMLElement {
    return document.querySelector<HTMLElement>(`[data-docs-panel="${tab}"]`) as HTMLElement;
  }

  it("labels each hook file and gives it its own list card", async () => {
    const { _setDocsForTest, _setHooksForTest, _renderActiveForTest } = await import("./docs.js");
    _setHooksForTest([]);
    _setDocsForTest([
      wsHookDoc({
        name: "first",
        group: "a.json",
        path: "workspace/.kiro/hooks/a.json",
        hook_file: ".kiro/hooks/a.json",
      }),
      wsHookDoc({
        name: "second",
        group: "a.json",
        path: "workspace/.kiro/hooks/a.json",
        hook_file: ".kiro/hooks/a.json",
        hook_index: 1,
      }),
      wsHookDoc({
        name: "third",
        group: "b.json",
        path: "workspace/.kiro/hooks/b.json",
        hook_file: ".kiro/hooks/b.json",
      }),
    ]);
    docsRoute.value = "hooks";
    _renderActiveForTest();

    const out = [...panel("hooks").querySelectorAll<HTMLElement>(":scope > .docs-section")].map(
      (s) => ({
        label: s.querySelector(".entry-section-label")?.textContent ?? null,
        rows: [...s.querySelectorAll(".entry-title")].map((r) => r.textContent),
        list: s.querySelector(".list-container")?.getAttribute("role"),
      }),
    );
    expect(out).toEqual([
      { label: "a.json", rows: ["first", "second"], list: "list" },
      { label: "b.json", rows: ["third"], list: "list" },
    ]);
  });

  it("renders a flat category as one unlabelled section", async () => {
    const { _setDocsForTest, _renderActiveForTest } = await import("./docs.js");
    _setDocsForTest([
      { category: "steering", name: "alpha", path: "workspace/.kiro/steering/alpha.md" },
      { category: "steering", name: "beta", path: "workspace/.kiro/steering/beta.md" },
    ]);
    docsRoute.value = "steering";
    _renderActiveForTest();

    const secs = panel("steering").querySelectorAll(":scope > .docs-section");
    expect(secs).toHaveLength(1);
    expect(secs[0]?.querySelector(".entry-section-label")).toBeNull();
    expect(secs[0]?.querySelectorAll(".entry")).toHaveLength(2);
  });

  it("keeps a root-level spec out of the feature above it", async () => {
    // A spec loose in specs/ has no group; two unlabelled runs are two sections.
    const { _setDocsForTest, _renderActiveForTest } = await import("./docs.js");
    _setDocsForTest([
      { category: "spec", name: "Loose", path: "workspace/.kiro/specs/loose.md" },
      { category: "spec", name: "Design", path: "workspace/.kiro/specs/f/design.md", group: "f" },
      { category: "spec", name: "Notes", path: "workspace/.kiro/specs/notes.md" },
    ]);
    docsRoute.value = "specs";
    _renderActiveForTest();

    const labels = [...panel("specs").querySelectorAll<HTMLElement>(":scope > .docs-section")].map(
      (s) => s.querySelector(".entry-section-label")?.textContent ?? "",
    );
    expect(labels).toEqual(["", "f", ""]);
    _renderActiveForTest();
    expect(panel("specs").querySelectorAll(":scope > .docs-section")).toHaveLength(3);
  });

  it("repaints a kept row in place when its state moves", async () => {
    const { _setDocsForTest, _setHooksForTest, _renderActiveForTest } = await import("./docs.js");
    _setDocsForTest([wsHookDoc()]);
    _setHooksForTest([wsHook({ enabled: true })]);
    docsRoute.value = "hooks";
    _renderActiveForTest();
    const row = panel("hooks").querySelector<HTMLElement>(".entry");
    expect((row?.querySelector(".hook-toggle") as HTMLInputElement).checked).toBe(true);

    _setHooksForTest([wsHook({ enabled: false })]);
    _renderActiveForTest();
    expect(panel("hooks").querySelector<HTMLElement>(".entry")).toBe(row);
    expect((row?.querySelector(".hook-toggle") as HTMLInputElement).checked).toBe(false);
  });
});

describe("the docs page's sub-tab is its row's", () => {
  function shown(): string[] {
    return [...document.querySelectorAll<HTMLElement>("[data-docs-panel]")]
      .filter((p) => !p.classList.contains("hidden"))
      .map((p) => p.dataset["docsPanel"] ?? "");
  }

  afterEach(() => {
    docsRoute.value = "steering";
  });

  it("a row born on Steering after one closed on Hooks shows Steering", async () => {
    const { showDocsTab } = await import("./docs.js");
    showDocsTab();
    docsRoute.value = "steering";
    document.querySelector<HTMLElement>('#docs-tab-bar [data-docs-tab="hooks"]')?.click();
    expect(shown()).toEqual(["hooks"]);

    docsRoute.value = null;
    docsRoute.value = "steering";

    expect(shown()).toEqual(["steering"]);
    expect(
      document
        .querySelector('#docs-tab-bar [data-docs-tab="steering"]')
        ?.classList.contains("active"),
    ).toBe(true);
  });
});
