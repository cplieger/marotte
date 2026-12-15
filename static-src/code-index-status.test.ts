// The Kiro Code Analysis sub-row: the wording of each status kiro-cli reports, and the row's one button.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { BUS_FRAME_GAP, BUS_RECONCILE, dispatch, emitBus } from "./bus.js";
import { codeIndexFolderText, codeIndexLine } from "./code-index-line.js";
import { mountCodeIndexStatus } from "./code-index-status.js";
import { shownSettingsSignal } from "./persist.js";
import type {
  CodeIndexBuild,
  CodeIndexStatusPayload,
  EffectiveSettings,
  ToolCodeIndexFolder,
} from "./wire/types.gen.js";

const ROOT = "/workspace";

function status(over: Partial<CodeIndexStatusPayload>): CodeIndexStatusPayload {
  return { workspace_root: ROOT, store: { state: "none" }, ...over };
}

const runningBuild: CodeIndexBuild = {
  build_id: "b1",
  state: "running",
  message: "reading 120 files",
};
const building: CodeIndexStatusPayload = status({ build: runningBuild });
const ready: CodeIndexStatusPayload = status({
  store: { state: "ready", summary: { files: 1234, functions: 5678 } },
  build: { build_id: "b1", state: "succeeded", message: "The code index was built." },
});

describe("codeIndexLine", () => {
  const cases: [string, CodeIndexStatusPayload | undefined, string, string, "build" | "cancel"][] =
    [
      ["no status reported yet", undefined, "No index yet", "", "build"],
      ["no saved index", status({}), "No index yet", "", "build"],
      ["a running build", building, "Building", "reading 120 files", "cancel"],
      [
        "a build waiting behind another",
        status({
          build: { build_id: "b2", state: "queued", message: "Waiting for another build" },
        }),
        "Build queued",
        "Waiting for another build",
        "cancel",
      ],
      ["a saved index", ready, "Ready: 1,234 files, 5,678 functions", "", "build"],
      [
        "an index files changed since its build",
        status({
          store: {
            state: "stale",
            summary: { files: 1234, functions: 5678 },
            staleness: { reason: "files-changed", edited: 3, added: 1, deleted: 0 },
          },
        }),
        "Out of date: 1,234 files, 5,678 functions",
        "Files changed since it was built: 3 edited, 1 added",
        "build",
      ],
      [
        "an index built under other ignore rules",
        status({
          store: {
            state: "stale",
            summary: { files: 12, functions: 34 },
            staleness: { reason: "other-ignore-rules" },
          },
        }),
        "Out of date: 12 files, 34 functions",
        "This index was built under other ignore rules, or before kiro-cli recorded them, so it is not searched until it is built again",
        "build",
      ],
      [
        "an index an older indexer built",
        status({ store: { state: "stale", staleness: { reason: "indexer-changed" } } }),
        "Out of date",
        "kiro-cli's indexer changed since it was built",
        "build",
      ],
      [
        "a staleness reason kiro-cli added later",
        status({ store: { state: "stale", staleness: { reason: "moved" } } }),
        "Out of date",
        "moved",
        "build",
      ],
      [
        "a folder kiro-cli did not report",
        status({ store: { state: "unknown" } }),
        "Status unknown",
        "kiro-cli did not report this folder's index; it is read again when the index changes",
        "build",
      ],
      [
        "an index that cannot be read",
        status({ store: { state: "unreadable" } }),
        "The index cannot be read",
        "",
        "build",
      ],
      [
        "a failed build",
        status({
          build: {
            build_id: "b1",
            state: "failed",
            message: "",
            reason: "error",
            detail: "disk full",
          },
        }),
        "Build failed",
        "error: disk full",
        "build",
      ],
      [
        "a cancelled build",
        status({
          build: {
            build_id: "b1",
            state: "canceled",
            message: "",
            reason: "client",
          },
        }),
        "Build cancelled",
        "client",
        "build",
      ],
    ];
  for (const [name, st, text, detail, action] of cases) {
    it(name, () => {
      expect(codeIndexLine(st)).toEqual({ text, detail, action });
    });
  }
});

describe("codeIndexFolderText", () => {
  const folder = (over: Partial<ToolCodeIndexFolder>): ToolCodeIndexFolder => ({
    workspace_root: ROOT,
    ...over,
  });
  const cases: [string, ToolCodeIndexFolder, string][] = [
    [
      "an answered folder",
      folder({ outcome: "answered", store: ready.store }),
      "Ready: 1,234 files, 5,678 functions",
    ],
    ["an answered folder with no counts", folder({ outcome: "answered" }), "Ready"],
    [
      "an answered folder whose index is out of date",
      folder({
        outcome: "answered",
        store: {
          state: "stale",
          summary: { files: 10, functions: 20 },
          staleness: { reason: "files-changed", edited: 1 },
        },
      }),
      "Out of date: 10 files, 20 functions",
    ],
    ["a folder still building", folder({ outcome: "building", build: runningBuild }), "Building"],
    [
      "a folder whose build is queued",
      folder({ outcome: "building", build: { build_id: "b2", state: "queued" } }),
      "Build queued",
    ],
    ["a folder building with no build named", folder({ outcome: "building" }), "Building"],
    [
      "a folder whose build failed",
      folder({
        outcome: "buildFailed",
        build: { build_id: "b1", state: "canceled", reason: "client" },
      }),
      "Build cancelled",
    ],
    [
      "a folder whose build failed with no build named",
      folder({ outcome: "buildFailed" }),
      "Build failed",
    ],
    ["a folder whose query failed", folder({ outcome: "queryFailed" }), "Query failed"],
    ["a folder with no index to read", folder({ outcome: "unavailable" }), "Index unavailable"],
    ["an outcome kiro-cli added later", folder({ outcome: "throttled" }), "Index throttled"],
    ["a build-progress frame's folder", folder({ build: runningBuild }), "Building"],
  ];
  for (const [name, f, text] of cases) {
    it(name, () => {
      expect(codeIndexFolderText(f)).toBe(text);
    });
  }
});

describe("mountCodeIndexStatus", () => {
  const posts: { path: string; body: unknown }[] = [];
  let answer: (path: string) => Response;
  let view: { root: string; statuses: CodeIndexStatusPayload[] };

  beforeEach(() => {
    document.body.innerHTML = `
      <div id="code-index-status" hidden>
        <span id="code-index-status-text"></span>
        <span id="code-index-status-detail"></span>
        <ul id="code-index-status-folders" hidden></ul>
        <button id="code-index-action" type="button"></button>
      </div>`;
    posts.length = 0;
    answer = () => new Response(null, { status: 204 });
    view = { root: ROOT, statuses: [building] };
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const path = new URL(input instanceof Request ? input.url : String(input), location.href)
          .pathname;
        if (path === "/api/code-index") {
          return Promise.resolve(Response.json(view));
        }
        posts.push({
          path,
          body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
        });
        return Promise.resolve(answer(path));
      }),
    );
    shownSettingsSignal.value = { code_analysis_enabled: true } as EffectiveSettings;
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    shownSettingsSignal.value = null;
    document.body.innerHTML = "";
  });

  const el = (id: string): HTMLElement => document.getElementById(id) as HTMLElement;

  it("shows the switch's status, with Cancel replacing Build while a build runs", async () => {
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(el("code-index-status-text").textContent).toBe("Building");
    });
    expect(el("code-index-status").hidden).toBe(false);
    expect(el("code-index-status-detail").textContent).toBe("reading 120 files");
    expect(el("code-index-action").textContent).toBe("Cancel");

    dispatch({ type: "code_index_status", chat_id: "", payload: ready });

    expect(el("code-index-status-text").textContent).toBe("Ready: 1,234 files, 5,678 functions");
    expect(el("code-index-status-detail").hidden).toBe(true);
    expect(el("code-index-action").textContent).toBe("Build");
  });

  // The status has no digest subject: a same-epoch hello past the replay window is a gap the digest finds clean.
  it("re-reads the status at a frame gap", async () => {
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(el("code-index-action").textContent).toBe("Cancel");
    });
    dispatch({ type: "code_index_status", chat_id: "", payload: ready });
    expect(el("code-index-action").textContent).toBe("Build");

    emitBus(BUS_FRAME_GAP, { at: performance.now() });
    await vi.waitFor(() => {
      expect(el("code-index-status-text").textContent).toBe("Building");
    });
  });

  it("is hidden while the switch is off", () => {
    shownSettingsSignal.value = { code_analysis_enabled: false } as EffectiveSettings;
    mountCodeIndexStatus();
    expect(el("code-index-status").hidden).toBe(true);
  });

  it("cancels the running build by its id", async () => {
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(el("code-index-action").textContent).toBe("Cancel");
    });
    el("code-index-action").click();
    await vi.waitFor(() => {
      expect(posts).toEqual([{ path: "/api/code-index/cancel", body: { build_id: "b1" } }]);
    });
  });

  it("starts a build and shows kiro-cli's refusal under the line", async () => {
    answer = () => Response.json({ error: "The code index is not enabled." }, { status: 409 });
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(el("code-index-action").textContent).toBe("Cancel");
    });
    dispatch({ type: "code_index_status", chat_id: "", payload: ready });
    el("code-index-action").click();

    await vi.waitFor(() => {
      expect(el("code-index-status-detail").textContent).toBe("The code index is not enabled.");
    });
    expect(posts.map((p) => p.path)).toEqual(["/api/code-index/build"]);
    expect(el("code-index-status-detail").hidden).toBe(false);
    expect((el("code-index-action") as HTMLButtonElement).disabled).toBe(false);
  });

  const folders = (): { text: string | null; title: string }[] =>
    [...el("code-index-status-folders").querySelectorAll("li")].map((li) => ({
      text: li.textContent,
      title: li.title,
    }));

  it("names the work dir first and lists every other folder under it", async () => {
    view = {
      root: ROOT,
      statuses: [status({ ...ready, workspace_root: "/data/media" }), building],
    };
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(el("code-index-status-text").textContent).toBe("workspace: Building");
    });
    expect(folders()).toEqual([
      { text: "media: Ready: 1,234 files, 5,678 functions", title: "/data/media" },
    ]);
    expect(el("code-index-status-folders").hidden).toBe(false);
    expect(el("code-index-action").textContent).toBe("Cancel");
  });

  it("gives another folder's row the reason its index is out of date", async () => {
    view = {
      root: ROOT,
      statuses: [
        status({
          workspace_root: "/data/media",
          store: {
            state: "stale",
            summary: { files: 12, functions: 34 },
            staleness: { reason: "other-ignore-rules" },
          },
        }),
        ready,
      ],
    };
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(folders()).toHaveLength(1);
    });
    expect(folders()[0]?.text).toBe(
      "media: Out of date: 12 files, 34 functions. This index was built under other ignore rules, or before kiro-cli recorded them, so it is not searched until it is built again",
    );
    expect(el("code-index-status-detail").hidden).toBe(true);
  });

  it("adds a folder kiro-cli reports later, sorted by path", async () => {
    view = { root: ROOT, statuses: [status({ workspace_root: "/srv" }), building] };
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(folders()).toHaveLength(1);
    });
    dispatch({
      type: "code_index_status",
      chat_id: "",
      payload: status({ ...ready, workspace_root: "/data" }),
    });
    expect(folders().map((f) => f.text)).toEqual([
      "data: Ready: 1,234 files, 5,678 functions",
      "srv: No index yet",
    ]);
  });

  it("shows only the work dir's line while it is the one folder", async () => {
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(el("code-index-status-text").textContent).toBe("Building");
    });
    expect(el("code-index-status-folders").hidden).toBe(true);
    expect(folders()).toEqual([]);
  });

  it("builds the work dir while another folder's build runs", async () => {
    view = {
      root: ROOT,
      statuses: [ready, { ...building, workspace_root: "/data" }],
    };
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(folders()).toHaveLength(1);
    });
    expect(el("code-index-action").textContent).toBe("Build");
    el("code-index-action").click();
    await vi.waitFor(() => {
      expect(posts.map((p) => p.path)).toEqual(["/api/code-index/build"]);
    });
  });

  it("drops a folder the next read no longer reports", async () => {
    view = { root: ROOT, statuses: [building, status({ workspace_root: "/data" })] };
    mountCodeIndexStatus();
    await vi.waitFor(() => {
      expect(folders()).toHaveLength(1);
    });
    view = { root: ROOT, statuses: [building] };
    emitBus(BUS_RECONCILE, { cause: "full:test", signal: new AbortController().signal });
    await vi.waitFor(() => {
      expect(el("code-index-status-folders").hidden).toBe(true);
    });
    expect(el("code-index-status-text").textContent).toBe("Building");
  });

  it("places a folder kiro-cli reports before the first read once the work dir is known", async () => {
    view = { root: ROOT, statuses: [building] };
    mountCodeIndexStatus();
    dispatch({
      type: "code_index_status",
      chat_id: "",
      payload: status({ workspace_root: "/data" }),
    });
    expect(el("code-index-status-folders").hidden).toBe(true);
    await vi.waitFor(() => {
      expect(el("code-index-status-text").textContent).toBe("workspace: Building");
    });
    expect(folders()).toEqual([{ text: "data: No index yet", title: "/data" }]);
  });

  it("keeps a newer read's statuses when an older read answers last", async () => {
    const pending: ((v: typeof view) => void)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            pending.push((v) => {
              resolve(Response.json(v));
            });
          }),
      ),
    );
    mountCodeIndexStatus();
    emitBus(BUS_RECONCILE, { cause: "full:test", signal: new AbortController().signal });
    // Rows mounted by earlier tests re-read on the reconcile too; only this mount's first read answers last.
    for (const answerRead of pending.slice(1)) {
      answerRead({ root: ROOT, statuses: [building, status({ workspace_root: "/data" })] });
    }
    await vi.waitFor(() => {
      expect(folders()).toHaveLength(1);
    });
    pending[0]?.({ root: ROOT, statuses: [building] });
    await new Promise((r) => setTimeout(r, 20));
    expect(folders()).toEqual([{ text: "data: No index yet", title: "/data" }]);
  });
});
