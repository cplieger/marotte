// The file browser is multi-instance over one shared view: each browser keeps its own directory, selection and offset,
// and middle-click opens another in the background.

import { describe, it, expect, vi, beforeEach } from "vitest";
import { userEvent } from "vitest/browser";
import type * as Toast from "./toast.js";

// One hoisted block: `vi.mock` factories run above module consts, and this file value-imports two mocked modules.
const h = vi.hoisted(() => {
  // A memoizing registry, so a row built into `$.fbList` is still there to click.
  const els = new Map<string, HTMLElement>();
  function stub(key: string): HTMLElement {
    const existing = els.get(key);
    if (existing !== undefined) {
      return existing;
    }
    const made =
      key === "fbPath" || key === "fbSearchInput"
        ? document.createElement("input")
        : key === "fbBack" || key === "fbFwd" || key === "fbUp"
          ? document.createElement("button")
          : document.createElement("div");
    els.set(key, made);
    return made;
  }
  return {
    els,
    stub,
    openTab: vi.fn((_subject: { kind: string; ref: string; activate?: boolean }) =>
      Promise.resolve("opened"),
    ),
    setFilesRoute: vi.fn(),
    renameTab: vi.fn(),
    openFile: vi.fn(),
    openFileInBackground: vi.fn(),
    toastError: vi.fn((_message: string) => () => undefined),
    /** Every SSE handler the browser subscribed, by type. */
    sse: new Map<string, ((chatID: string, payload: unknown) => void)[]>(),
    /** Every bus handler the browser subscribed, by event. */
    bus: new Map<string, ((payload: unknown) => void)[]>(),
    activateTab: vi.fn((_id: string) => Promise.resolve()),
    /** The browser a files route would re-point, "" ids when none is open. */
    filesTabForRoute: vi.fn((_path: string) => ({ id: "", ref: "" })),
    activeKind: "files",
    /** Paint the rows placeholder at once instead of never, for the cases that read the loading cue. */
    paintSkeleton: false,
  };
});

vi.mock("./dom.js", () => ({
  $: new Proxy({} as Record<string, HTMLElement>, { get: (_t, k: string) => h.stub(k) }),
  el: () => document.createElement("div"),
  byId: (id: string) => h.stub(id),
  // `skeleton.ts` imports it and Browser Mode links for real; the real body rather than `undefined`.
  setBusy: (el: Element, busy: boolean) => {
    if (busy) {
      el.setAttribute("aria-busy", "true");
    } else {
      el.removeAttribute("aria-busy");
    }
  },
}));
vi.mock("./bus.js", () => ({
  onSSE: (type: string, fn: (chatID: string, payload: unknown) => void) => {
    h.sse.set(type, [...(h.sse.get(type) ?? []), fn]);
    return () => undefined;
  },
  onBus: (event: string, fn: (payload: unknown) => void) => {
    h.bus.set(event, [...(h.bus.get(event) ?? []), fn]);
    return () => undefined;
  },
  BUS_KEYS_ESCAPE: "escape",
  BUS_FILES_REVEAL: "files:reveal",
}));

vi.mock("./tabs.js", () => ({
  // navigate.js's `openSpec` imports these; one missing name fails this file's import.
  activateTab: h.activateTab,
  filesTabForRoute: h.filesTabForRoute,
  parentChatRef: undefined,
  setTabParent: undefined,
  tabIdFor: undefined,
  setGitTab: undefined,
  openGitView: undefined,
  toggleFilesView: vi.fn(() => Promise.resolve()),
  openFilesView: vi.fn(() => Promise.resolve()),
  getActiveTabKind: vi.fn(() => h.activeKind),
  setFilesRoute: h.setFilesRoute,
  renameTab: h.renameTab,
  filesTabIdFor: vi.fn(() => "t-files"),
  openTab: h.openTab,
}));

vi.mock("./editor-openers.js", () => ({
  openFileGitDiff: undefined,
  openFileDiff: undefined,
  openFile: h.openFile,
  openFileInBackground: h.openFileInBackground,
}));
vi.mock("./modals.js", () => ({ closeModal: vi.fn() }));
vi.mock("./confirm.js", () => ({ confirm: vi.fn().mockResolvedValue(true) }));
vi.mock("./upload.js", () => ({ uploadFiles: vi.fn() }));
vi.mock("./icons.js", () => ({
  fileIcon: vi.fn(() => ""),
  FILE_ICONS: {},
  ICON_SAVE_OK: "",
  ICON_SAVE_FAIL: "",
  ICON_TAB_WEB: "",
  ICON_RENAME_UI: '<svg data-glyph="rename"></svg>',
}));
vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  error: h.toastError,
}));
vi.mock("./chat.js", () => ({ attachPathsToChat: vi.fn(), attachTarget: vi.fn() }));
vi.mock("./files-browser-drop.js", () => ({ initBrowserDragDrop: vi.fn() }));
vi.mock("./files-search.js", () => ({
  initFilesSearch: vi.fn(),
  resetFilesSearch: vi.fn(),
  closeFilesSearch: vi.fn(),
}));
vi.mock("./files-picker.js", () => ({ setOnUploadComplete: vi.fn() }));
vi.mock("./api-client.js", () => ({
  apiBlobOrError: vi.fn(),
  apiPost: vi.fn(),
  apiGet: vi.fn(),
  // Linked through the settings actions, never called.
  apiGetTyped: undefined,
  apiGetOrError: vi.fn(() => Promise.resolve({ ok: false, status: 0, data: null, error: "" })),
}));
vi.mock("./legacy-ui/skeleton.js", () => ({
  skeletonTiming: (show: () => (() => void) | undefined) => {
    const teardown = h.paintSkeleton ? show() : undefined;
    return { cancel: () => teardown?.(), commit: (r: () => void) => r() };
  },
}));
vi.mock("./scroll.js", () => ({
  scroll: vi.fn(),
  pressHold: vi.fn(),
  apiGetTyped: vi.fn(),
}));
vi.mock("./transport.js", () => ({ send: vi.fn() }));
vi.mock("./store.js", () => ({
  activeSession: undefined,
  getActiveId: vi.fn(() => ""),
  newOpID: vi.fn(() => "op-test"),
  get: vi.fn(() => undefined),
  getActive: vi.fn(() => undefined),
  getSessions: vi.fn(() => []),
  tabStatusFor: vi.fn(() => ""),
}));

import { $ } from "./dom.js";
import { setWorkspaceRoot } from "./workspace.js";
import { apiGetOrError } from "./api-client.js";
import { uploadFiles } from "./upload.js";
import { FB_CHECK, FB_NAME, FB_ROOT } from "./files-shared.js";
import { openFilesView, toggleFilesView } from "./tabs.js";
import { initFilesSearch } from "./files-search.js";
import {
  bindFilesTab,
  initFileBrowser,
  pointFilesTab,
  releaseFilesTab,
  showFilesTab,
} from "./files.js";

function listing(): { files: { name: string; isDir: boolean }[]; writable: boolean } {
  return {
    files: [
      { name: "sub", isDir: true },
      { name: "note.txt", isDir: false },
    ],
    writable: true,
  };
}

function okAnswer(body: unknown): unknown {
  return { ok: true, status: 200, data: body, error: "" };
}

/** Per-path answers, each path's queue consumed in order and its last entry repeated; unlisted paths list. */
const answers = new Map<string, unknown[]>();

function answerFor(url: string): unknown {
  const path = new URLSearchParams(url.slice(url.indexOf("?") + 1)).get("path") ?? "";
  const queue = answers.get(path);
  if (queue === undefined || queue.length === 0) {
    return okAnswer(listing());
  }
  return queue.length > 1 ? queue.shift() : queue[0];
}

async function show(ref: string): Promise<void> {
  showFilesTab(ref);
  await new Promise((r) => setTimeout(r, 0));
}

/** A request that stays pending until `release` answers it, so another load can supersede it first. */
function held(): { answer: Promise<unknown>; release: (v: unknown) => void } {
  let release: (v: unknown) => void = () => undefined;
  const answer = new Promise<unknown>((r) => {
    release = r;
  });
  return { answer, release };
}

/** Lets a settled request's continuations, and any request they start, run before an assertion that nothing happened. */
async function settleTasks(): Promise<void> {
  for (let i = 0; i < 5; i++) {
    await new Promise((r) => setTimeout(r, 0));
  }
}

/** Narrows without a `!`. */
function must<T>(v: T | null | undefined): T {
  if (v === null || v === undefined) {
    throw new Error("expected the node to exist");
  }
  return v;
}

/** Throws rather than asserting, so `expect.assertions` counts stay true. */
function rowFor(name: string): HTMLElement {
  const row = [...$.fbList.children].find((c) => (c as HTMLElement).dataset["name"] === name) as
    HTMLElement | undefined;
  if (row === undefined) {
    throw new Error(`no row for ${name}`);
  }
  return row;
}

/** Mousedown then auxclick; returns the mousedown for `defaultPrevented`. */
function middleClick(target: HTMLElement): MouseEvent {
  const down = new MouseEvent("mousedown", { button: 1, bubbles: true, cancelable: true });
  target.dispatchEvent(down);
  target.dispatchEvent(new MouseEvent("auxclick", { button: 1, bubbles: true, cancelable: true }));
  return down;
}

beforeEach(() => {
  releaseFilesTab("/a");
  releaseFilesTab("/b");
  releaseFilesTab("/w");
  h.els.clear();
  h.sse.clear();
  h.bus.clear();
  h.activeKind = "files";
  h.paintSkeleton = false;
  vi.clearAllMocks();
  h.filesTabForRoute.mockImplementation(() => ({ id: "", ref: "" }));
  answers.clear();
  vi.mocked(apiGetOrError).mockImplementation((url: string) =>
    Promise.resolve(answerFor(url) as never),
  );
});

describe("two browsers over one view element", () => {
  it("acts on nothing from a closed browser's late answer", async () => {
    const late = held();
    answers.set("/a", [late.answer]);
    showFilesTab("/a");
    releaseFilesTab("/a");
    late.release({ ok: false, status: 404, data: null, error: "not found" });
    await new Promise((r) => setTimeout(r, 0));
    expect(h.setFilesRoute, "no route is written for a tab that is gone").not.toHaveBeenCalled();
    expect(vi.mocked(apiGetOrError), "and nothing is fetched on its behalf").toHaveBeenCalledTimes(
      1,
    );
  });

  it("gives each tab its own directory, and a switch re-points rather than merging", async () => {
    expect.assertions(2);
    await show("/a");
    rowFor("sub").querySelector(`.${FB_NAME}`)?.dispatchEvent(new MouseEvent("click"));
    await new Promise((r) => setTimeout(r, 0));
    expect(($.fbPath as HTMLInputElement).value).toBe("/a/sub");

    await show("/b");
    expect(($.fbPath as HTMLInputElement).value).toBe("/b");
  });

  it("keeps each tab's selection across a switch", async () => {
    expect.assertions(2);
    await show("/a");
    const check = rowFor("note.txt").querySelector<HTMLInputElement>(`.${FB_CHECK}`);
    must(check).checked = true;
    check?.dispatchEvent(new Event("change"));

    await show("/b");
    expect(
      rowFor("note.txt").querySelector<HTMLInputElement>(`.${FB_CHECK}`)?.checked,
      "the second browser starts with nothing selected",
    ).toBe(false);

    await show("/a");
    expect(rowFor("note.txt").querySelector<HTMLInputElement>(`.${FB_CHECK}`)?.checked).toBe(true);
  });

  it("keeps each tab's nav trail, so Back never walks into another browser's", async () => {
    expect.assertions(2);
    await show("/a");
    rowFor("sub").querySelector(`.${FB_NAME}`)?.dispatchEvent(new MouseEvent("click"));
    await new Promise((r) => setTimeout(r, 0));

    await show("/b");
    expect(($.fbBack as HTMLButtonElement).disabled).toBe(true);

    await show("/a");
    expect(($.fbBack as HTMLButtonElement).disabled).toBe(false);
  });
});

describe("middle-click opens in the background", () => {
  it("opens a folder row in an unfocused browser at that folder", async () => {
    expect.assertions(2);
    await show("/a");
    middleClick(rowFor("sub"));
    expect(h.openTab).toHaveBeenCalledWith({ kind: "files", ref: "/a/sub", activate: false });
    // `activate: false` never reaches activateTab, so no view swap or pushRoute runs.
    expect(h.setFilesRoute).not.toHaveBeenCalled();
  });

  it("leaves the on-screen listing exactly where it was", async () => {
    expect.assertions(2);
    await show("/a");
    middleClick(rowFor("sub"));
    await new Promise((r) => setTimeout(r, 0));
    expect(($.fbPath as HTMLInputElement).value).toBe("/a");
    expect(rowFor("note.txt")).toBeDefined();
  });

  it("opens a file row in an unfocused editor tab", async () => {
    expect.assertions(3);
    await show("/a");
    middleClick(rowFor("note.txt"));
    expect(h.openFileInBackground).toHaveBeenCalledWith("/a/note.txt");
    // No current engine emits `click` for a middle button, so the two paths are disjoint.
    expect(h.openFile).not.toHaveBeenCalled();
    expect(h.setFilesRoute).not.toHaveBeenCalled();
  });

  it("opens the .. row's parent in the background too", async () => {
    expect.assertions(1);
    await show("/a/deep");
    const parent = [...$.fbList.children].find(
      (c) => (c as HTMLElement).dataset["name"] === undefined,
    ) as HTMLElement;
    middleClick(parent);
    expect(h.openTab).toHaveBeenCalledWith({ kind: "files", ref: "/a", activate: false });
  });

  it("cancels the mousedown default, which is what suppresses autoscroll and paste", async () => {
    expect.assertions(1);
    await show("/a");
    // Autoscroll is not observable headless; the cancelled default is. `.fb-list-wrap` scrolls, so auxclick alone is not enough.
    expect(middleClick(rowFor("sub")).defaultPrevented).toBe(true);
  });

  it("does nothing at all for the LEFT button", async () => {
    expect.assertions(1);
    await show("/a");
    rowFor("sub").dispatchEvent(
      new MouseEvent("auxclick", { button: 0, bubbles: true, cancelable: true }),
    );
    expect(h.openTab).not.toHaveBeenCalled();
  });

  it("is excluded on the checkbox", async () => {
    expect.assertions(2);
    await show("/a");
    const check = rowFor("sub").querySelector<HTMLElement>(`.${FB_CHECK}`);
    middleClick(must(check));
    expect(h.openTab).not.toHaveBeenCalled();
    expect(h.openFileInBackground).not.toHaveBeenCalled();
  });

  it("is excluded on the git badge", async () => {
    expect.assertions(2);
    await show("/a");
    // Asserts the gate: a synthetic child with the class is what `closest` looks for.
    const row = rowFor("sub");
    const badge = document.createElement("span");
    badge.className = "fb-git-letter";
    row.appendChild(badge);
    middleClick(badge);
    expect(h.openTab).not.toHaveBeenCalled();
    expect(h.openFileInBackground).not.toHaveBeenCalled();
  });

  it("names ONE subject for two clicks on one row, which is what the dedupe reads", async () => {
    expect.assertions(2);
    await show("/a");
    const row = rowFor("sub");
    middleClick(row);
    middleClick(row);
    // The collapse is the action framework's `dedupe` on (kind, ref) (actions/tabs-actions.test.ts); this owes it one key.
    expect(h.openTab).toHaveBeenCalledTimes(2);
    expect(new Set(h.openTab.mock.calls.map((c) => JSON.stringify(c[0]))).size).toBe(1);
  });

  it("survives a bind with no load, so a queued row is clickable before its fetch", async () => {
    expect.assertions(1);
    await show("/a");
    bindFilesTab("/a");
    middleClick(rowFor("sub"));
    expect(h.openTab).toHaveBeenCalledWith({ kind: "files", ref: "/a/sub", activate: false });
  });
});

describe("each browser keeps its own scroll position over the shared list", () => {
  function mountScroller(): HTMLElement {
    const wrap = document.createElement("div");
    wrap.className = "fb-list-wrap";
    wrap.style.cssText = "height:200px;overflow-y:auto";
    wrap.appendChild($.fbList);
    document.body.appendChild(wrap);
    return wrap;
  }

  function tall(): { files: { name: string; isDir: boolean }[]; writable: boolean } {
    return {
      files: Array.from({ length: 120 }, (_, i) => ({ name: `f${String(i)}.txt`, isDir: false })),
      writable: true,
    };
  }

  async function frame(): Promise<void> {
    await new Promise<void>((r) => requestAnimationFrame(() => r()));
  }

  it("lands A, then B, then A each where it was left", async () => {
    vi.mocked(apiGetOrError).mockImplementation(() => Promise.resolve(okAnswer(tall()) as never));
    const wrap = mountScroller();
    initFileBrowser();
    try {
      await show("/a");
      expect(wrap.scrollHeight).toBeGreaterThan(wrap.clientHeight);
      wrap.scrollTop = 600;
      await frame();
      await show("/b");
      expect(wrap.scrollTop, "a browser opened for the first time starts at the top").toBe(0);
      wrap.scrollTop = 250;
      await frame();
      await show("/a");
      expect(wrap.scrollTop).toBe(600);
      await show("/b");
      expect(wrap.scrollTop).toBe(250);
    } finally {
      wrap.remove();
    }
  });

  // The offset belongs to the folder.
  it("brings a browser back at the top of a folder it moved to and was not scrolled in", async () => {
    vi.mocked(apiGetOrError).mockImplementation(() => Promise.resolve(okAnswer(tall()) as never));
    const wrap = mountScroller();
    initFileBrowser();
    try {
      await show("/a");
      wrap.scrollTop = 600;
      await frame();
      pointFilesTab("/a", "/a/deeper");
      await new Promise((r) => setTimeout(r, 0));
      await show("/b");
      await show("/a");
      expect(wrap.scrollTop).toBe(0);
    } finally {
      wrap.remove();
    }
  });

  // A move is a new folder in the same scroller: the folder left behind's offset is not this one's.
  it("lands a move from a read folder onto a long one at that folder's top", async () => {
    vi.mocked(apiGetOrError).mockImplementation(() => Promise.resolve(okAnswer(tall()) as never));
    const wrap = mountScroller();
    initFileBrowser();
    try {
      await show("/a");
      wrap.scrollTop = 600;
      await frame();
      pointFilesTab("/a", "/a/deeper");
      await new Promise((r) => setTimeout(r, 0));
      await new Promise((r) => setTimeout(r, 0));
      await frame();
      expect(wrap.scrollHeight, "the folder moved to is long too").toBeGreaterThan(
        600 + wrap.clientHeight,
      );
      expect(wrap.scrollTop).toBe(0);
    } finally {
      wrap.remove();
    }
  });
});

describe("the path field and the listing error", () => {
  const notADirectory = {
    ok: false,
    status: 400,
    data: null,
    error: "not a directory",
    code: "not_a_directory",
  };
  const notFound = { ok: false, status: 404, data: null, error: "not found" };

  function typePath(path: string): void {
    const input = $.fbPath as HTMLInputElement;
    input.click();
    input.value = path;
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  }

  function notices(): HTMLElement[] {
    return [...$.fbList.querySelectorAll<HTMLElement>(".fb-notice")];
  }

  function buttonLabels(notice: HTMLElement): string[] {
    return [...notice.querySelectorAll("button")].map((b) => b.textContent);
  }

  function clickButton(label: string): void {
    const btn = [...$.fbList.querySelectorAll("button")].find((b) => b.textContent === label);
    must(btn).click();
  }

  async function showFailedListing(): Promise<void> {
    answers.set("/w/gone", [notFound]);
    initFileBrowser();
    await show("/w");
    typePath("/w/gone");
    await vi.waitFor(() => {
      expect(notices()).toHaveLength(1);
    });
  }

  it("opens a page typed in the field in its Preview tab", async () => {
    setWorkspaceRoot("/w");
    answers.set("/w/demo/index.html", [notADirectory]);
    initFileBrowser();
    await show("/w");
    typePath("/w/demo/index.html");
    await vi.waitFor(() => {
      expect(($.fbPath as HTMLInputElement).value).toBe("/w/demo");
    });
    expect(h.openTab).toHaveBeenCalledWith({ kind: "web", ref: "/w/demo/index.html" });
    expect(h.openFile).not.toHaveBeenCalled();
  });

  it("opens a FILE typed in the field and shows its folder, with no file in the trail", async () => {
    answers.set("/a/note.txt", [notADirectory]);
    initFileBrowser();
    await show("/w");
    typePath("/a/note.txt");
    await vi.waitFor(() => {
      expect(($.fbPath as HTMLInputElement).value).toBe("/a");
      expect(rowFor("note.txt")).toBeDefined();
    });
    expect(h.openFile.mock.calls.map((c) => c[0])).toEqual(["/a/note.txt"]);
    expect(notices()).toEqual([]);
    expect(h.setFilesRoute.mock.calls.at(-1)?.[1]).toBe("/a");
    expect(h.setFilesRoute.mock.calls.map((c) => c[1] as string)).not.toContain("/a/note.txt");

    ($.fbBack as HTMLButtonElement).click();
    await new Promise((r) => setTimeout(r, 0));
    expect(($.fbPath as HTMLInputElement).value).toBe("/w");
    expect(($.fbBack as HTMLButtonElement).disabled, "Back now sits at the trail's start").toBe(
      true,
    );
  });

  it("lands an outside pointer at a file on its folder without opening it", async () => {
    answers.set("/a/note.txt", [notADirectory]);
    await show("/a");
    pointFilesTab("/a", "/a/note.txt");
    await vi.waitFor(() => {
      expect(h.setFilesRoute.mock.calls.at(-1)?.[1]).toBe("/a");
    });
    await new Promise((r) => setTimeout(r, 0));
    expect(($.fbPath as HTMLInputElement).value).toBe("/a");
    expect(rowFor("note.txt")).toBeDefined();
    expect(h.openFile).not.toHaveBeenCalled();
  });

  it("shows the server's own words for a failed listing, with Retry and Go to root", async () => {
    await showFailedListing();
    const [notice] = notices();
    expect(must(notice).textContent).toContain("not found");
    expect(must(notice).textContent).not.toContain("fetch failed");
    expect(buttonLabels(must(notice))).toEqual(["Retry", "Go to root"]);
    expect($.fbList.children, "the notice replaces every row").toHaveLength(1);
    expect($.fbList.hasAttribute("role"), "a notice is not a list").toBe(false);
  });

  it("leaves no error behind after Go to root", async () => {
    await showFailedListing();
    clickButton("Go to root");
    await vi.waitFor(() => {
      expect(rowFor("sub")).toBeDefined();
    });
    expect(notices()).toEqual([]);
    expect($.fbList.getAttribute("role")).toBe("list");
    expect(($.fbPath as HTMLInputElement).value).toBe("/");
  });

  it("takes the error down the moment Go to root is pressed, before the root answers", async () => {
    await showFailedListing();
    const root = held();
    answers.set("/", [root.answer]);
    clickButton("Go to root");
    await vi.waitFor(() => {
      expect(notices()).toEqual([]);
    });
    expect(($.fbPath as HTMLInputElement).value).toBe("/");
    expect($.fbList.getAttribute("role")).toBe("list");
    root.release(okAnswer(listing()));
    await vi.waitFor(() => {
      expect(rowFor("sub")).toBeDefined();
    });
  });

  it("shows a typed folder's error even when the opening folder had not answered yet", async () => {
    const origin = held();
    answers.set("/w", [origin.answer]);
    answers.set("/w/gone", [notFound]);
    initFileBrowser();
    showFilesTab("/w");
    typePath("/w/gone");
    await vi.waitFor(() => {
      expect(notices()).toHaveLength(1);
    });
    expect(must(notices()[0]).textContent).toContain("not found");
    expect(buttonLabels(must(notices()[0]))).toEqual(["Retry", "Go to root"]);
    expect(($.fbPath as HTMLInputElement).value).toBe("/w/gone");
    expect(h.setFilesRoute.mock.calls.map((c) => c[1] as string)).not.toContain("/");
    origin.release(okAnswer(listing()));
  });

  it("takes the error down the moment Retry is pressed, showing the loading rows until the answer", async () => {
    await showFailedListing();
    h.paintSkeleton = true;
    const again = held();
    answers.set("/w/gone", [again.answer]);
    clickButton("Retry");
    expect(notices()).toEqual([]);
    expect($.fbList.getAttribute("role")).toBe("list");
    expect($.fbList.querySelector(".fb-skeleton")).not.toBeNull();
    again.release(okAnswer(listing()));
    await vi.waitFor(() => {
      expect(rowFor("sub")).toBeDefined();
    });
    expect($.fbList.querySelector(".fb-skeleton")).toBeNull();
  });

  it("takes the error down the moment the failed path is entered again, showing the loading rows", async () => {
    await showFailedListing();
    h.paintSkeleton = true;
    const again = held();
    answers.set("/w/gone", [again.answer]);
    typePath("/w/gone");
    expect(notices()).toEqual([]);
    expect($.fbList.getAttribute("role")).toBe("list");
    expect($.fbList.querySelector(".fb-skeleton")).not.toBeNull();
    again.release(okAnswer(listing()));
    await vi.waitFor(() => {
      expect(rowFor("sub")).toBeDefined();
    });
  });

  it("shows the loading rows beside .. while Back leaves a failed folder", async () => {
    await showFailedListing();
    h.paintSkeleton = true;
    const back = held();
    answers.set("/w", [back.answer]);
    ($.fbBack as HTMLButtonElement).click();
    expect(notices()).toEqual([]);
    expect($.fbList.querySelector('[data-reconcile-key="__parent__"]')).not.toBeNull();
    expect($.fbList.querySelector(".fb-skeleton")).not.toBeNull();
    back.release(okAnswer(listing()));
    await vi.waitFor(() => {
      expect(rowFor("sub")).toBeDefined();
    });
    expect($.fbList.querySelector(".fb-skeleton")).toBeNull();
  });

  it("shows the loading rows on a Retry after a failed refresh of a folder it had read", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() => Promise.resolve(new Response("{}", { status: 200 }))),
    );
    answers.set("/w", [okAnswer(listing()), notFound]);
    initFileBrowser();
    await show("/w");
    $.fbNewFile.click();
    await vi.waitFor(() => {
      expect(notices()).toHaveLength(1);
    });
    h.paintSkeleton = true;
    const again = held();
    answers.set("/w", [again.answer]);
    clickButton("Retry");
    expect($.fbList.querySelector(".fb-skeleton")).not.toBeNull();
    again.release(okAnswer(listing()));
  });

  it("leaves no error behind after a Retry that succeeds", async () => {
    answers.set("/w/gone", [notFound, okAnswer(listing())]);
    initFileBrowser();
    await show("/w");
    typePath("/w/gone");
    await vi.waitFor(() => {
      expect(notices()).toHaveLength(1);
    });
    clickButton("Retry");
    await vi.waitFor(() => {
      expect(rowFor("sub")).toBeDefined();
    });
    expect(notices()).toEqual([]);
    expect($.fbList.getAttribute("role")).toBe("list");
  });

  it("keeps the error with its own browser across a tab switch", async () => {
    answers.set("/a/gone", [notFound]);
    initFileBrowser();
    await show("/a");
    typePath("/a/gone");
    await vi.waitFor(() => {
      expect(notices()).toHaveLength(1);
    });
    await show("/b");
    expect(notices(), "the healthy browser shows its rows").toEqual([]);
    expect(rowFor("sub")).toBeDefined();
    bindFilesTab("/a");
    expect(notices(), "the failed browser still shows its error").toHaveLength(1);
  });

  it("still opens a typed file after another browser superseded its request", async () => {
    const first = held();
    answers.set("/a/note.txt", [first.answer, notADirectory]);
    initFileBrowser();
    await show("/a");
    typePath("/a/note.txt");
    await show("/b");
    first.release(notADirectory);
    await new Promise((r) => setTimeout(r, 0));
    expect(h.openFile, "the superseded answer paints nothing").not.toHaveBeenCalled();

    await show("/a");
    await vi.waitFor(() => {
      expect(h.openFile.mock.calls.map((c) => c[0])).toEqual(["/a/note.txt"]);
    });
    expect(($.fbPath as HTMLInputElement).value).toBe("/a");
    expect(h.renameTab.mock.calls.map((c) => c[1] as string)).not.toContain("note.txt");
  });

  it("publishes a typed folder once a load after a supersession answers it", async () => {
    const first = held();
    answers.set("/a/sub", [first.answer, okAnswer(listing())]);
    initFileBrowser();
    await show("/a");
    typePath("/a/sub");
    await show("/b");
    first.release(okAnswer(listing()));
    h.setFilesRoute.mockClear();

    await show("/a");
    await vi.waitFor(() => {
      expect(h.setFilesRoute.mock.calls).toEqual([["/a", "/a/sub"]]);
    });
  });

  it("shows the server's words when the refresh after a create fails", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() => Promise.resolve(new Response("{}", { status: 200 }))),
    );
    answers.set("/w", [okAnswer(listing()), notFound]);
    initFileBrowser();
    await show("/w");
    $.fbNewFile.click();
    await vi.waitFor(() => {
      expect(notices()).toHaveLength(1);
    });
    expect(must(notices()[0]).textContent).toContain("not found");
  });

  it("treats Enter on the unchanged path as a reload, not a move", async () => {
    initFileBrowser();
    await show("/a");
    vi.mocked(apiGetOrError).mockClear();
    typePath("/a");
    await new Promise((r) => setTimeout(r, 0));
    expect(($.fbBack as HTMLButtonElement).disabled).toBe(true);
    expect(vi.mocked(apiGetOrError)).toHaveBeenCalledTimes(1);
  });
});

describe("the Upload files button", () => {
  it("opens the dialog on an input in the document and uploads what it picks to the shown folder", async () => {
    initFileBrowser();
    await show("/w");
    const file = new File(["x"], "note.txt");
    let connected: boolean | null = null;
    const click = vi.spyOn(HTMLInputElement.prototype, "click").mockImplementation(function (
      this: HTMLInputElement,
    ) {
      connected = this.isConnected;
      const dt = new DataTransfer();
      dt.items.add(file);
      this.files = dt.files;
      this.dispatchEvent(new Event("change"));
    });
    try {
      $.fbUpload.click();
    } finally {
      click.mockRestore();
    }
    expect(connected).toBe(true);
    await vi.waitFor(() => {
      expect(uploadFiles).toHaveBeenCalledOnce();
    });
    const opts = vi.mocked(uploadFiles).mock.calls[0]?.[0];
    expect(opts?.targetDir).toBe("/w");
    expect(Array.from(opts?.files ?? [])).toEqual([file]);
  });
});

describe("a closed browser's folder", () => {
  /** A browser opened at /a, moved into /a/sub, then closed. */
  async function navigateThenClose(): Promise<void> {
    initFileBrowser();
    await show("/a");
    rowFor("sub").querySelector(`.${FB_NAME}`)?.dispatchEvent(new MouseEvent("click"));
    await new Promise((r) => setTimeout(r, 0));
    expect(($.fbPath as HTMLInputElement).value, "the browser moved before it closed").toBe(
      "/a/sub",
    );
    releaseFilesTab("/a");
  }

  it("is forgotten, so the sidebar button opens the next browser at the root", async () => {
    await navigateThenClose();
    $.filesBtn.dispatchEvent(new MouseEvent("click"));
    expect(vi.mocked(toggleFilesView)).toHaveBeenCalledExactlyOnceWith(FB_ROOT);
  });

  it("is forgotten by the find shortcut's door too", async () => {
    await navigateThenClose();
    const deps = vi.mocked(initFilesSearch).mock.calls[0]?.[0];
    deps?.activateBrowser();
    expect(vi.mocked(openFilesView)).toHaveBeenCalledExactlyOnceWith(FB_ROOT);
  });
});

describe("New file and New folder beside entries holding the default name", () => {
  const sent: { action: string; path: string }[] = [];
  /** Status per create, in order; past the end every create answers 200. */
  const statuses: number[] = [];
  const TAKEN = 409;
  /** The idempotency layer's 409 for a retry whose first attempt is still running. */
  const IN_PROGRESS = -409;

  beforeEach(() => {
    sent.length = 0;
    statuses.length = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn((_url: string, init: RequestInit) => {
        sent.push(JSON.parse(init.body as string) as { action: string; path: string });
        const status = statuses.shift() ?? 200;
        if (status === IN_PROGRESS) {
          return Promise.resolve(
            new Response('{"error":"request already in progress"}', { status: 409 }),
          );
        }
        const body = status === TAKEN ? '{"error":"taken","code":"name_taken"}' : "{}";
        return Promise.resolve(new Response(body, { status }));
      }),
    );
    return () => {
      vi.unstubAllGlobals();
    };
  });

  async function create(
    button: HTMLElement,
    existing: { name: string; isDir: boolean }[],
    created: { name: string; isDir: boolean },
  ): Promise<void> {
    answers.set("/w", [
      okAnswer({ files: existing, writable: true }),
      okAnswer({ files: [...existing, created], writable: true }),
    ]);
    initFileBrowser();
    await show("/w");
    button.click();
    await vi.waitFor(() => {
      expect(rowFor(created.name).querySelector(`.${FB_NAME}`), "the rename opened").toBeNull();
    });
  }

  it("creates the next free file name and opens the rename on it, not on the existing file", async () => {
    const existing = [
      { name: "new file", isDir: false },
      { name: "new file 2", isDir: false },
      { name: "new folder", isDir: true },
    ];
    await create($.fbNewFile, existing, { name: "new file 3", isDir: false });
    expect(sent).toEqual([{ action: "touch", path: "/w/new file 3" }]);
    expect(rowFor("new file").querySelector(`.${FB_NAME}`)).not.toBeNull();
  });

  it("creates the next free folder name, counting a file that holds it", async () => {
    const existing = [{ name: "new folder", isDir: false }];
    await create($.fbNewFolder, existing, { name: "new folder 2", isDir: true });
    expect(sent).toEqual([{ action: "mkdir", path: "/w/new folder 2" }]);
  });

  for (const key of ["Enter", "Escape"]) {
    it(`opens the file from its name after ${key} leaves the proposed name as it was`, async () => {
      await create($.fbNewFile, [], { name: "new file", isDir: false });
      const input = must(rowFor("new file").querySelector<HTMLInputElement>(".fb-name-edit"));
      input.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
      must(rowFor("new file").querySelector<HTMLElement>(`.${FB_NAME}`)).click();
      expect(h.openFile.mock.calls.map((c) => c[0])).toEqual(["/w/new file"]);
    });
  }

  it("takes the next free name when another writer took the chosen one since the listing", async () => {
    statuses.push(409);
    const other = { name: "new file", isDir: false };
    answers.set("/w", [
      okAnswer({ files: [], writable: true }),
      okAnswer({ files: [other], writable: true }),
      okAnswer({ files: [other, { name: "new file 2", isDir: false }], writable: true }),
    ]);
    initFileBrowser();
    await show("/w");
    $.fbNewFile.click();
    await vi.waitFor(() => {
      expect(
        rowFor("new file 2").querySelector(".fb-name-edit"),
        "the rename opened",
      ).not.toBeNull();
    });
    expect(sent).toEqual([
      { action: "touch", path: "/w/new file" },
      { action: "touch", path: "/w/new file 2" },
    ]);
    expect(rowFor("new file").querySelector(".fb-name-edit"), "the other writer's file").toBeNull();
  });

  it("gives up with the create's error once every try found its name taken", async () => {
    statuses.push(409, 409, 409, 409);
    answers.set("/w", [okAnswer({ files: [], writable: true })]);
    initFileBrowser();
    await show("/w");
    $.fbNewFolder.click();
    await vi.waitFor(() => {
      expect(h.toastError).toHaveBeenCalledOnce();
    });
    expect(String(h.toastError.mock.calls[0]?.[0])).toMatch(/^Could not create folder: /);
    expect(sent.map((r) => r.action)).toEqual(["mkdir", "mkdir", "mkdir"]);
    expect($.fbList.querySelector(".fb-name-edit")).toBeNull();
  });

  it("tries no other name when the server is still running the same create, and shows what it made", async () => {
    statuses.push(IN_PROGRESS);
    answers.set("/w", [
      okAnswer({ files: [], writable: true }),
      okAnswer({ files: [{ name: "new file", isDir: false }], writable: true }),
    ]);
    initFileBrowser();
    await show("/w");
    $.fbNewFile.click();
    await vi.waitFor(() => {
      expect(sent).toHaveLength(1);
    });
    await settleTasks();
    expect(sent).toEqual([{ action: "touch", path: "/w/new file" }]);
    expect($.fbList.querySelector(".fb-name-edit")).toBeNull();
    expect(rowFor("new file"), "the first attempt's file, listed").toBeDefined();
  });

  for (const [status, outcome] of [
    [TAKEN, "taken"],
    [200, "created"],
  ] as const) {
    for (const [move, go] of [
      [
        "opened a subfolder",
        () => rowFor("sub").querySelector(`.${FB_NAME}`)?.dispatchEvent(new MouseEvent("click")),
      ],
      ["switched files tab", () => show("/b")],
    ] as const) {
      it(`acts on nothing shown when the reload after a ${outcome} create lands after the user ${move}`, async () => {
        statuses.push(status);
        const there = { name: "new file", isDir: false };
        const reload = held();
        answers.set("/w", [
          okAnswer({ files: [{ name: "sub", isDir: true }], writable: true }),
          reload.answer,
        ]);
        answers.set("/w/sub", [okAnswer({ files: [there], writable: true })]);
        answers.set("/b", [okAnswer({ files: [there], writable: true })]);
        initFileBrowser();
        await show("/w");
        $.fbNewFile.click();
        await vi.waitFor(() => {
          const loads = vi
            .mocked(apiGetOrError)
            .mock.calls.filter((c) => String(c[0]).endsWith("path=%2Fw"));
          expect(loads, "the reload after the create was asked for").toHaveLength(2);
        });

        await go();
        await vi.waitFor(() => {
          expect(rowFor("new file")).toBeDefined();
        });
        reload.release(okAnswer({ files: [{ name: "sub", isDir: true }, there], writable: true }));
        await settleTasks();

        expect(sent).toEqual([{ action: "touch", path: "/w/new file" }]);
        expect(
          $.fbList.querySelector(".fb-name-edit"),
          "a rename opened on the folder now shown",
        ).toBeNull();
      });
    }
  }

  it("keeps the default name when no entry holds it", async () => {
    await create($.fbNewFile, [{ name: "new file.txt", isDir: false }], {
      name: "new file",
      isDir: false,
    });
    expect(sent).toEqual([{ action: "touch", path: "/w/new file" }]);
  });

  // The create's own reload and a files_changed re-list share one request slot: the later one
  // aborts the earlier, which answers stale at once, before the later one lands.
  function filesChanged(): void {
    for (const fn of h.sse.get("files_changed") ?? []) {
      fn("", { dirs: ["/w"] });
    }
  }
  function loadsOfW(): number {
    return vi.mocked(apiGetOrError).mock.calls.filter((c) => String(c[0]).endsWith("path=%2Fw"))
      .length;
  }

  it("opens the name field when files_changed re-lists the folder before the create's reload answers", async () => {
    const reload = held();
    const relist = held();
    answers.set("/w", [okAnswer({ files: [], writable: true }), reload.answer, relist.answer]);
    initFileBrowser();
    await show("/w");
    $.fbNewFile.click();
    await vi.waitFor(() => {
      expect(loadsOfW(), "the reload after the create was asked for").toBe(2);
    });
    filesChanged();
    reload.release(okAnswer({ files: [], writable: true }));
    await settleTasks();
    relist.release(okAnswer({ files: [{ name: "new file", isDir: false }], writable: true }));
    await vi.waitFor(() => {
      expect(rowFor("new file").querySelector(".fb-name-edit"), "the rename opened").not.toBeNull();
    });
  });

  it("retries with another name when files_changed supersedes the reload after a taken create", async () => {
    statuses.push(TAKEN);
    const reload = held();
    const relist = held();
    const other = { name: "new file", isDir: false };
    answers.set("/w", [
      okAnswer({ files: [], writable: true }),
      reload.answer,
      relist.answer,
      okAnswer({ files: [other, { name: "new file 2", isDir: false }], writable: true }),
    ]);
    initFileBrowser();
    await show("/w");
    $.fbNewFile.click();
    await vi.waitFor(() => {
      expect(loadsOfW(), "the reload after the taken create was asked for").toBe(2);
    });
    filesChanged();
    reload.release(okAnswer({ files: [], writable: true }));
    await settleTasks();
    expect(sent, "no retry before a listing shows which names are taken").toHaveLength(1);
    relist.release(okAnswer({ files: [other], writable: true }));
    await vi.waitFor(() => {
      expect(sent).toEqual([
        { action: "touch", path: "/w/new file" },
        { action: "touch", path: "/w/new file 2" },
      ]);
    });
    await vi.waitFor(() => {
      expect(
        rowFor("new file 2").querySelector(".fb-name-edit"),
        "the rename opened",
      ).not.toBeNull();
    });
  });

  it("opens no name field when the reader comes back to the folder after leaving it mid-create", async () => {
    const reload = held();
    const there = { name: "new file", isDir: false };
    answers.set("/w", [
      okAnswer({ files: [], writable: true }),
      reload.answer,
      okAnswer({ files: [there], writable: true }),
    ]);
    answers.set("/b", [okAnswer({ files: [], writable: true })]);
    initFileBrowser();
    await show("/w");
    $.fbNewFile.click();
    await vi.waitFor(() => {
      expect(loadsOfW(), "the reload after the create was asked for").toBe(2);
    });
    await show("/b");
    reload.release(okAnswer({ files: [there], writable: true }));
    await settleTasks();
    await show("/w");
    await vi.waitFor(() => {
      expect(rowFor("new file")).toBeDefined();
    });
    await settleTasks();
    expect($.fbList.querySelector(".fb-name-edit")).toBeNull();
  });
});

describe("renaming an entry", () => {
  let renames: { release: (r: Response) => void }[] = [];

  beforeEach(() => {
    renames = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((release) => {
            renames.push({ release });
          }),
      ),
    );
    return () => {
      // The rename's scope queues the next case's rename behind a held one.
      for (const r of renames) {
        r.release(new Response("{}", { status: 200 }));
      }
      vi.unstubAllGlobals();
    };
  });

  it("draws the Rename button with the app's one Rename icon", () => {
    initFileBrowser();
    expect($.fbRename.querySelector('svg[data-glyph="rename"]')).not.toBeNull();
  });

  async function renameTo(name: string): Promise<void> {
    answers.set("/w", [okAnswer({ files: [{ name: "a.txt", isDir: false }], writable: true })]);
    initFileBrowser();
    await show("/w");
    const check = must(rowFor("a.txt").querySelector<HTMLInputElement>(`.${FB_CHECK}`));
    check.checked = true;
    check.dispatchEvent(new Event("change"));
    $.fbRename.click();
    const input = must(rowFor("a.txt").querySelector<HTMLInputElement>(".fb-name-edit"));
    input.value = name;
    input.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }),
    );
    await vi.waitFor(() => {
      expect(renames).toHaveLength(1);
    });
  }

  it("opens nothing from the new name's label before the listing reloads", async () => {
    await renameTo("b.txt");
    const label = must(rowFor("a.txt").querySelector<HTMLElement>(`.${FB_NAME}`));
    expect(label.textContent).toBe("b.txt");
    label.click();
    expect(h.openFile).not.toHaveBeenCalled();
  });

  it("opens nothing in the background from the new name's label before the listing reloads", async () => {
    await renameTo("b.txt");
    document.body.appendChild($.fbList);
    try {
      const label = must(rowFor("a.txt").querySelector<HTMLElement>(`.${FB_NAME}`));
      await userEvent.click(label, { button: "middle", force: true });
      expect(h.openFileInBackground).not.toHaveBeenCalled();
    } finally {
      $.fbList.remove();
    }
  });

  it("opens the original in the background from its label after the rename failed", async () => {
    await renameTo("b.txt");
    must(renames[0]).release(new Response('{"error":"no"}', { status: 403 }));
    await vi.waitFor(() => {
      expect(rowFor("a.txt").querySelector(`.${FB_NAME}`)?.textContent).toBe("a.txt");
    });
    document.body.appendChild($.fbList);
    try {
      await userEvent.click(must(rowFor("a.txt").querySelector<HTMLElement>(`.${FB_NAME}`)), {
        button: "middle",
      });
      expect(h.openFileInBackground.mock.calls.map((c) => c[0])).toEqual(["/w/a.txt"]);
    } finally {
      $.fbList.remove();
    }
  });

  it("opens no second rename on F2 while the rename is pending, and restores the label when it fails", async () => {
    await renameTo("b.txt");
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "F2", cancelable: true }));
    expect(rowFor("a.txt").querySelector(".fb-name-edit")).toBeNull();
    must(renames[0]).release(new Response('{"error":"no"}', { status: 403 }));
    await vi.waitFor(() => {
      expect(rowFor("a.txt").querySelector(`.${FB_NAME}`)?.textContent).toBe("a.txt");
    });
    expect(rowFor("a.txt").querySelector(".fb-name-edit")).toBeNull();
  });

  it("opens the original from its label after the rename failed", async () => {
    await renameTo("b.txt");
    must(renames[0]).release(new Response('{"error":"no"}', { status: 403 }));
    await vi.waitFor(() => {
      expect(rowFor("a.txt").querySelector(`.${FB_NAME}`)?.textContent).toBe("a.txt");
    });
    must(rowFor("a.txt").querySelector<HTMLElement>(`.${FB_NAME}`)).click();
    expect(h.openFile.mock.calls.map((c) => c[0])).toEqual(["/w/a.txt"]);
  });

  // A focused chat tab row takes F2 for the chat's own rename (tabs.ts) and prevents its default.
  it("F2 on a focused chat tab row renames the chat, not the selected file", async () => {
    answers.set("/w", [okAnswer({ files: [{ name: "a.txt", isDir: false }], writable: true })]);
    initFileBrowser();
    await show("/w");
    const check = must(rowFor("a.txt").querySelector<HTMLInputElement>(`.${FB_CHECK}`));
    check.checked = true;
    check.dispatchEvent(new Event("change"));
    const tabRow = document.createElement("div");
    tabRow.addEventListener("keydown", (e) => {
      e.preventDefault();
    });
    document.body.append(tabRow);
    try {
      tabRow.dispatchEvent(
        new KeyboardEvent("keydown", { key: "F2", bubbles: true, cancelable: true }),
      );
    } finally {
      tabRow.remove();
    }
    expect(rowFor("a.txt").querySelector(".fb-name-edit")).toBeNull();
    document.body.dispatchEvent(
      new KeyboardEvent("keydown", { key: "F2", bubbles: true, cancelable: true }),
    );
    expect(rowFor("a.txt").querySelector(".fb-name-edit")).not.toBeNull();
  });
});

describe("a file changed through another door", () => {
  function filesChanged(dirs: string[]): void {
    for (const fn of h.sse.get("files_changed") ?? []) {
      fn("", { dirs });
    }
  }
  const renamed = okAnswer({ files: [{ name: "Recall.md", isDir: false }], writable: true });

  it("files_changed naming the shown folder re-lists it, and another folder's does nothing", async () => {
    initFileBrowser();
    await show("/w");
    const before = vi.mocked(apiGetOrError).mock.calls.length;
    filesChanged(["/elsewhere"]);
    await settleTasks();
    expect(vi.mocked(apiGetOrError).mock.calls.length, "another folder lists nothing").toBe(before);

    answers.set("/w", [renamed]);
    filesChanged(["/w/"]);
    await settleTasks();
    expect(rowFor("Recall.md").dataset["name"]).toBe("Recall.md");
  });

  it("an off-screen browser lists nothing on files_changed, and re-lists when shown", async () => {
    initFileBrowser();
    await show("/w");
    h.activeKind = "editor";
    const before = vi.mocked(apiGetOrError).mock.calls.length;
    answers.set("/w", [renamed]);
    filesChanged(["/w"]);
    await settleTasks();
    expect(vi.mocked(apiGetOrError).mock.calls.length, "nothing listed off screen").toBe(before);

    h.activeKind = "files";
    await show("/w");
    expect(rowFor("Recall.md").dataset["name"]).toBe("Recall.md");
  });
});

// The editor's Show in file browser: the browser opens or re-points at the file's folder, and the
// listing's answer selects the file.
describe("showing a file in the browser", () => {
  const PROMPTS = "/workspace/.kiro/prompts";
  const FILE = `${PROMPTS}/Recall.md`;
  const prompts = okAnswer({
    files: [
      { name: "Recall.md", isDir: false },
      { name: "Remember.md", isDir: false },
    ],
    writable: true,
  });

  function reveal(path: string): void {
    for (const fn of h.bus.get("files:reveal") ?? []) {
      fn({ path });
    }
  }

  function selectedNames(): string[] {
    return [...$.fbList.children]
      .filter((r) => r.classList.contains("fb-row-selected"))
      .map((r) => (r as HTMLElement).dataset["name"] ?? "");
  }

  function checkOf(name: string): HTMLInputElement {
    return must(rowFor(name).querySelector<HTMLInputElement>(`.${FB_CHECK}`));
  }

  /** Focus needs the list in the document. */
  function attachList(): () => void {
    const wrap = document.createElement("div");
    wrap.append($.fbList);
    document.body.append(wrap);
    return () => {
      wrap.remove();
    };
  }

  it("with no browser open it opens one at the file's folder and selects the file", async () => {
    const detach = attachList();
    initFileBrowser();
    answers.set(PROMPTS, [prompts]);
    reveal(FILE);
    expect(h.openTab).toHaveBeenCalledWith({ kind: "files", ref: PROMPTS });
    expect(h.activateTab).not.toHaveBeenCalled();
    // The materialized tab's activation.
    await show(PROMPTS);
    expect(selectedNames()).toEqual(["Recall.md"]);
    expect(checkOf("Recall.md").checked).toBe(true);
    expect(checkOf("Remember.md").checked).toBe(false);
    expect($.fbRename.disabled, "Rename acts on the shown file").toBe(false);
    expect(document.activeElement).toBe(checkOf("Recall.md"));
    detach();
    releaseFilesTab(PROMPTS);
  });

  it("re-points the open browser at the folder and selects the file", async () => {
    initFileBrowser();
    await show("/w");
    rowFor("note.txt").querySelector<HTMLInputElement>(`.${FB_CHECK}`)?.click();
    h.filesTabForRoute.mockImplementation(() => ({ id: "t-files", ref: "/w" }));
    answers.set(PROMPTS, [prompts]);
    reveal(FILE);
    expect(h.filesTabForRoute).toHaveBeenCalledWith(PROMPTS);
    expect(h.openTab).not.toHaveBeenCalled();
    expect(h.setFilesRoute).toHaveBeenLastCalledWith("/w", PROMPTS);
    expect(h.activateTab).toHaveBeenCalledWith("t-files");
    await settleTasks();
    expect(selectedNames()).toEqual(["Recall.md"]);
  });

  it("selects only the file when the browser already shows its folder", async () => {
    initFileBrowser();
    answers.set(PROMPTS, [prompts]);
    await show(PROMPTS);
    rowFor("Remember.md").querySelector<HTMLInputElement>(`.${FB_CHECK}`)?.click();
    h.filesTabForRoute.mockImplementation(() => ({ id: "t-files", ref: PROMPTS }));
    reveal(FILE);
    await settleTasks();
    expect(selectedNames()).toEqual(["Recall.md"]);
    releaseFilesTab(PROMPTS);
  });

  it("a refused open leaves nothing to select when the folder is opened later", async () => {
    initFileBrowser();
    h.openTab.mockResolvedValueOnce("failed");
    answers.set(PROMPTS, [prompts]);
    reveal(FILE);
    await settleTasks();
    await show(PROMPTS);
    expect(rowFor("Recall.md").dataset["name"]).toBe("Recall.md");
    expect(selectedNames()).toEqual([]);
    releaseFilesTab(PROMPTS);
  });

  it("a relative docs spelling lands on the absolute folder", () => {
    initFileBrowser();
    reveal("workspace/.kiro/prompts/Recall.md");
    expect(h.openTab).toHaveBeenCalledWith({ kind: "files", ref: PROMPTS });
  });

  it("a name missing from the listing selects nothing, and a later listing does not select it", async () => {
    initFileBrowser();
    const other = okAnswer({ files: [{ name: "Other.md", isDir: false }], writable: true });
    answers.set(PROMPTS, [other, prompts]);
    reveal(FILE);
    await show(PROMPTS);
    expect(selectedNames()).toEqual([]);
    await show(PROMPTS);
    expect(rowFor("Recall.md").dataset["name"]).toBe("Recall.md");
    expect(selectedNames()).toEqual([]);
    releaseFilesTab(PROMPTS);
  });

  it("a failed listing selects nothing, and the retry does not select it", async () => {
    initFileBrowser();
    const failed = { ok: false, status: 500, data: null, error: "boom" };
    const other = okAnswer({ files: [{ name: "Other.md", isDir: false }], writable: true });
    // Listed once first, so the failure is not the origin's, which would heal to the root.
    answers.set(PROMPTS, [other, failed, prompts]);
    await show(PROMPTS);
    h.filesTabForRoute.mockImplementation(() => ({ id: "t-files", ref: PROMPTS }));
    reveal(FILE);
    await settleTasks();
    expect(selectedNames()).toEqual([]);
    await show(PROMPTS);
    expect(rowFor("Recall.md").dataset["name"]).toBe("Recall.md");
    expect(selectedNames()).toEqual([]);
    releaseFilesTab(PROMPTS);
  });

  it("a reader's move before the answer drops the selection", async () => {
    initFileBrowser();
    await show("/w");
    h.filesTabForRoute.mockImplementation(() => ({ id: "t-files", ref: "/w" }));
    const late = held();
    answers.set(PROMPTS, [late.answer, prompts]);
    reveal(FILE);
    $.fbBack.click();
    late.release(prompts);
    await settleTasks();
    $.fbForward.click();
    await settleTasks();
    expect($.fbPath.value).toBe(PROMPTS);
    expect(rowFor("Recall.md").dataset["name"]).toBe("Recall.md");
    expect(selectedNames()).toEqual([]);
  });
});
