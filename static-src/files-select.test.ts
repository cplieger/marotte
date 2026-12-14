// Selecting many entries in the file browser: the header's select-all box, Ctrl/Cmd+A, Escape, shift ranges and
// Ctrl/Cmd toggles from the box, the row and the name, and the selection across a move and a refresh. The bulk
// delete's per-item failures are actions/files-actions.test.ts's.

import { describe, it, expect, vi, beforeAll, beforeEach } from "vitest";
import type * as Dom from "./dom.js";
import type * as Bus from "./bus.js";
import type * as Tabs from "./tabs.js";
import type * as EditorOpeners from "./editor-openers.js";
import type * as Confirm from "./confirm.js";
import type * as Upload from "./upload.js";
import type * as Chat from "./chat.js";
import type * as FilesBrowserDrop from "./files-browser-drop.js";
import type * as FilesSearch from "./files-search.js";
import type * as FilesPicker from "./files-picker.js";
import type * as ApiClient from "./api-client.js";
import type * as Transport from "./transport.js";
import type * as Store from "./store.js";
import type * as Skeleton from "./legacy-ui/skeleton.js";

const h = vi.hoisted(() => {
  const els = new Map<string, HTMLElement>();
  function stub(key: string): HTMLElement {
    const existing = els.get(key);
    if (existing !== undefined) {
      return existing;
    }
    let made: HTMLElement;
    if (key === "fbSelectAll") {
      const box = document.createElement("input");
      box.type = "checkbox";
      made = box;
    } else if (key === "fbPath") {
      made = document.createElement("input");
    } else if (key === "fbSelectCount") {
      made = document.createElement("span");
    } else if (key.startsWith("fb") && key !== "fbList") {
      made = document.createElement("button");
    } else {
      made = document.createElement("div");
    }
    els.set(key, made);
    return made;
  }
  /** dir → its listing; a dir absent here answers an empty folder. */
  const listings = new Map<string, { name: string; isDir: boolean }[]>();
  /** path → the delete's refusal; a path absent here deletes. */
  const refusals = new Map<string, { status: number; error: string }>();
  return { els, stub, listings, refusals };
});

vi.mock("./dom.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Dom>()),
  $: new Proxy({} as Record<string, HTMLElement>, { get: (_t, k: string) => h.stub(k) }),
  byId: (id: string) => h.stub(id),
  setBusy: vi.fn(),
}));
vi.mock("./bus.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Bus>()),
  onSSE: vi.fn(),
  onBus: vi.fn(),
  BUS_KEYS_ESCAPE: "escape",
}));
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Tabs>()),
  ...(await import("./__test-helpers__/tabs-mock.js")).tabsMock(),
  getActiveTabKind: vi.fn(() => "files"),
  filesTabIdFor: vi.fn(() => "t-files"),
}));
vi.mock("./editor-openers.js", async (importOriginal) => ({
  ...(await importOriginal<typeof EditorOpeners>()),
  openFile: vi.fn(),
  openFileInBackground: vi.fn(),
}));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  // A factory implementation: the config's mockReset drops one set by mockResolvedValue.
  confirm: vi.fn(() => Promise.resolve(true)),
}));
vi.mock("./upload.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Upload>()),
  uploadFiles: vi.fn(),
}));
vi.mock("./chat.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Chat>()),
  attachPathsToChat: vi.fn(),
}));
vi.mock("./files-browser-drop.js", async (importOriginal) => ({
  ...(await importOriginal<typeof FilesBrowserDrop>()),
  initBrowserDragDrop: vi.fn(),
}));
vi.mock("./files-search.js", async (importOriginal) => ({
  ...(await importOriginal<typeof FilesSearch>()),
  initFilesSearch: vi.fn(),
  resetFilesSearch: vi.fn(),
  closeFilesSearch: vi.fn(),
}));
vi.mock("./files-picker.js", async (importOriginal) => ({
  ...(await importOriginal<typeof FilesPicker>()),
  setOnUploadComplete: vi.fn(),
}));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiPost: vi.fn(),
  apiGet: vi.fn(),
  apiGetOrError: vi.fn((url: string) => {
    const dir = new URL(url, location.origin).searchParams.get("path") ?? "";
    return Promise.resolve({
      ok: true,
      status: 200,
      data: { files: h.listings.get(dir) ?? [], writable: true },
      error: "",
    });
  }),
}));
vi.mock("./legacy-ui/skeleton.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Skeleton>()),
  skeletonTiming: () => ({ cancel: vi.fn(), commit: (r: () => void) => r() }),
}));
vi.mock("./transport.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Transport>()),
  send: vi.fn(),
}));
vi.mock("./store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Store>()),
  getActiveId: vi.fn(() => ""),
  get: vi.fn(() => undefined),
  getActive: vi.fn(() => undefined),
  getSessions: vi.fn(() => []),
  tabStatusFor: vi.fn(() => ""),
}));

import { configure } from "@cplieger/reactive/actions";
import { $ } from "./dom.js";
import { onBus, onSSE } from "./bus.js";
import { confirm } from "./confirm.js";
import { openFile } from "./editor-openers.js";
import { noticeWords } from "./actions/server-sentence.js";
import { FB_CHECK, FB_META, FB_NAME } from "./files-shared.js";
import { initFileBrowser, releaseFilesTab, showFilesTab } from "./files.js";
import { getActiveTabKind } from "./tabs.js";
import { setWorkspaceRoot } from "./workspace.js";

const FILES = ["a.txt", "b.txt", "c.txt", "d.txt", "e.txt"];
const files = (names: string[]): { name: string; isDir: boolean }[] =>
  names.map((name) => ({ name, isDir: false }));

let shown = "";
let dirSeq = 0;
const errors: string[] = [];

const tick = (): Promise<void> => new Promise((r) => setTimeout(r, 0));

/** A fresh folder holding `entries`, shown in the browser; returns its path. */
async function show(entries: { name: string; isDir: boolean }[]): Promise<string> {
  if (shown !== "") {
    releaseFilesTab(shown);
  }
  dirSeq++;
  const dir = `/workspace/sel${String(dirSeq)}`;
  h.listings.set(dir, entries);
  shown = dir;
  showFilesTab(dir);
  await tick();
  return dir;
}

function row(name: string): HTMLElement {
  const r = [...$.fbList.children].find((c) => (c as HTMLElement).dataset["name"] === name);
  if (!(r instanceof HTMLElement)) {
    throw new Error(`no row for ${name}`);
  }
  return r;
}
const box = (name: string): HTMLInputElement =>
  row(name).querySelector<HTMLInputElement>(`input.${FB_CHECK}`)!;
const meta = (name: string): HTMLElement => row(name).querySelector<HTMLElement>(`.${FB_META}`)!;
const nameEl = (name: string): HTMLElement => row(name).querySelector<HTMLElement>(`.${FB_NAME}`)!;

/** The entry rows' names whose box is ticked, in list order. */
function checked(): string[] {
  return [...$.fbList.querySelectorAll<HTMLElement>("[data-name]")]
    .filter((r) => r.querySelector<HTMLInputElement>(`input.${FB_CHECK}`)?.checked === true)
    .map((r) => r.dataset["name"] ?? "");
}

const all = (): HTMLInputElement => $.fbSelectAll as HTMLInputElement;
const count = (): string => $.fbSelectCount.textContent ?? "";

function press(target: HTMLElement, mods: MouseEventInit = {}): void {
  target.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, ...mods }));
}

function keyA(target: EventTarget, mods: KeyboardEventInit): KeyboardEvent {
  const e = new KeyboardEvent("keydown", { key: "a", bubbles: true, cancelable: true, ...mods });
  target.dispatchEvent(e);
  return e;
}

/** Captured once at init: the config's mockReset clears the mocks' calls before each test. */
let escape = (): void => undefined;
/** The search bar's field, as files-search.ts builds it. */
const searchField = Object.assign(document.createElement("input"), {
  type: "search",
  className: "fb-search-field",
});
let filesChanged = (_dir: string): void => undefined;

beforeAll(() => {
  setWorkspaceRoot("/workspace");
  const page = document.createElement("div");
  page.className = "fb-page";
  page.append($.fbSelectAll, $.fbSelectCount, $.fbList, $.fbPath, searchField, $.fbDelete);
  document.body.append(page);
  configure({
    error: (n) => {
      errors.push(noticeWords(n));
    },
  });
  initFileBrowser();
  const onEscape = vi
    .mocked(onBus)
    .mock.calls.find((c) => (c[0] as string) === "escape")?.[1] as () => void;
  const onChanged = vi.mocked(onSSE).mock.calls.find((c) => c[0] === "files_changed")?.[1] as (
    chat: string,
    p: { dirs: string[] },
  ) => void;
  escape = onEscape;
  filesChanged = (dir) => {
    onChanged("", { dirs: [dir] });
  };
});

beforeEach(() => {
  errors.length = 0;
  h.refusals.clear();
  vi.mocked(getActiveTabKind).mockReturnValue("files");
  vi.mocked(openFile).mockClear();
  vi.mocked(confirm).mockClear();
});

describe("the header's select-all box", () => {
  it("selects every entry but the parent row, and its count says how many", async () => {
    await show(files(FILES));
    expect(count()).toBe("5 items");
    press(all());
    expect(checked()).toEqual(FILES);
    expect(all().checked).toBe(true);
    expect(all().indeterminate).toBe(false);
    expect(count()).toBe("5 of 5 selected");
    expect($.fbList.children[0]?.querySelector("input")).toBeNull();
    expect(($.fbDelete as HTMLButtonElement).disabled).toBe(false);
  });

  it("shows mixed while some are selected, and a press from mixed selects all, then none", async () => {
    await show(files(FILES));
    press(box("b.txt"));
    expect(all().indeterminate).toBe(true);
    expect(all().checked).toBe(false);
    expect(count()).toBe("1 of 5 selected");
    press(all());
    expect(checked()).toEqual(FILES);
    expect(all().indeterminate).toBe(false);
    press(all());
    expect(checked()).toEqual([]);
    expect(all().checked).toBe(false);
    expect(all().indeterminate).toBe(false);
    expect(count()).toBe("5 items");
  });

  it("reads checked once every row is ticked one by one", async () => {
    await show(files(["a.txt", "b.txt"]));
    press(box("a.txt"));
    press(box("b.txt"));
    expect(all().checked).toBe(true);
    expect(all().indeterminate).toBe(false);
  });

  it("names each row's box by its entry, and the header's by its scope with the count as its description", async () => {
    await show(files(FILES));
    expect(box("c.txt").getAttribute("aria-label")).toBe("Select c.txt");
    expect(all().getAttribute("aria-label")).toBe("Select all 5 items");
    await show(files(["a.txt"]));
    expect(all().getAttribute("aria-label")).toBe("Select all 1 item");
  });

  it("selects nothing when pressed before a move's listing lands", async () => {
    const dir = await show([{ name: "sub", isDir: true }, ...files(FILES)]);
    h.listings.set(`${dir}/sub`, files(["a.txt", "x.txt"]));
    press(nameEl("sub"));
    press(all());
    keyA(document.body, { ctrlKey: true });
    await tick();
    expect(count()).toBe("2 items");
    expect(checked()).toEqual([]);
  });

  it("is disabled in an empty folder", async () => {
    await show([]);
    expect(all().disabled).toBe(true);
    expect(count()).toBe("0 items");
  });
});

describe("range and toggle presses", () => {
  it("extends from the anchor to a shift-pressed checkbox", async () => {
    await show(files(FILES));
    press(box("b.txt"));
    press(box("d.txt"), { shiftKey: true });
    expect(checked()).toEqual(["b.txt", "c.txt", "d.txt"]);
  });

  it("toggles a row pressed beside its name and extends from it to a shift-pressed row", async () => {
    await show(files(FILES));
    press(meta("e.txt"));
    expect(checked()).toEqual(["e.txt"]);
    press(meta("c.txt"), { shiftKey: true });
    expect(checked()).toEqual(["c.txt", "d.txt", "e.txt"]);
    press(meta("e.txt"));
    expect(checked()).toEqual(["c.txt", "d.txt"]);
  });

  it("gives the range the pressed row's new state, so a shift press onto a ticked row clears", async () => {
    await show(files(FILES));
    press(all());
    press(meta("b.txt"));
    press(meta("d.txt"), { shiftKey: true });
    expect(checked()).toEqual(["a.txt", "e.txt"]);
    press(box("a.txt"));
    press(box("e.txt"), { shiftKey: true });
    expect(checked()).toEqual([]);
    press(box("c.txt"));
    press(box("a.txt"), { shiftKey: true });
    expect(checked()).toEqual(["a.txt", "b.txt", "c.txt"]);
  });

  it("selects the range after Escape or the header box cleared the selection", async () => {
    await show(files(FILES));
    press(box("a.txt"));
    escape();
    press(box("e.txt"), { shiftKey: true });
    expect(checked()).toEqual(FILES);
    escape();
    press(box("b.txt"));
    press(all());
    press(all());
    expect(checked()).toEqual([]);
    press(box("d.txt"), { shiftKey: true });
    expect(checked()).toEqual(["b.txt", "c.txt", "d.txt"]);
  });

  it("extends to a shift-pressed name from an anchor set on the row, without opening it", async () => {
    await show(files(FILES));
    press(meta("a.txt"));
    press(nameEl("c.txt"), { shiftKey: true });
    expect(checked()).toEqual(["a.txt", "b.txt", "c.txt"]);
    expect(openFile).not.toHaveBeenCalled();
  });

  it("keeps the browser's text selection off a shift-pressed row", async () => {
    await show(files(FILES));
    const down = new MouseEvent("mousedown", { bubbles: true, cancelable: true, shiftKey: true });
    meta("c.txt").dispatchEvent(down);
    expect(down.defaultPrevented).toBe(true);
  });

  it("toggles one row on a Ctrl- or Cmd-pressed name, and a plain press still opens it", async () => {
    const dir = await show(files(FILES));
    press(nameEl("b.txt"), { ctrlKey: true });
    press(nameEl("d.txt"), { metaKey: true });
    expect(checked()).toEqual(["b.txt", "d.txt"]);
    press(nameEl("b.txt"), { ctrlKey: true });
    expect(checked()).toEqual(["d.txt"]);
    expect(openFile).not.toHaveBeenCalled();
    press(nameEl("c.txt"));
    expect(vi.mocked(openFile).mock.calls.map((c) => c[0])).toEqual([`${dir}/c.txt`]);
    expect(checked()).toEqual(["d.txt"]);
  });
});

describe("Ctrl/Cmd+A", () => {
  it("selects all from a row's checkbox and takes the shortcut", async () => {
    await show(files(FILES));
    box("c.txt").focus();
    const e = keyA(box("c.txt"), { ctrlKey: true });
    expect(e.defaultPrevented).toBe(true);
    expect(checked()).toEqual(FILES);
    expect(count()).toBe("5 of 5 selected");
  });

  it("selects all with Cmd from the page body", async () => {
    await show(files(FILES));
    const e = keyA(document.body, { metaKey: true });
    expect(e.defaultPrevented).toBe(true);
    expect(checked()).toEqual(FILES);
  });

  it("leaves a text field's own Select All alone", async () => {
    await show(files(FILES));
    const area = document.createElement("textarea");
    const editable = document.createElement("div");
    editable.contentEditable = "true";
    $.fbList.parentElement!.append(area, editable);
    try {
      for (const target of [$.fbPath, searchField, area, editable]) {
        const e = keyA(target, { ctrlKey: true });
        expect(e.defaultPrevented).toBe(false);
      }
      expect(checked()).toEqual([]);
      expect(count()).toBe("5 items");
    } finally {
      area.remove();
      editable.remove();
    }
  });

  it("leaves the hidden listing alone while a search shows its results", async () => {
    await show(files(FILES));
    const hit = document.createElement("div");
    hit.tabIndex = 0;
    $.fbList.parentElement!.append(hit);
    $.fbList.classList.add("hidden");
    try {
      expect(keyA(hit, { ctrlKey: true }).defaultPrevented).toBe(false);
      expect(keyA(document.body, { metaKey: true }).defaultPrevented).toBe(false);
      expect(checked()).toEqual([]);
    } finally {
      $.fbList.classList.remove("hidden");
      hit.remove();
    }
    expect(keyA(document.body, { metaKey: true }).defaultPrevented).toBe(true);
  });

  it("refuses a chord with Shift or Alt, one an IME is composing, and one already taken", async () => {
    await show(files(FILES));
    for (const mods of [
      { ctrlKey: true, shiftKey: true },
      { metaKey: true, altKey: true },
      { ctrlKey: true, isComposing: true },
    ]) {
      expect(keyA(box("a.txt"), mods).defaultPrevented).toBe(false);
    }
    const taken = (e: Event): void => {
      e.preventDefault();
    };
    box("a.txt").addEventListener("keydown", taken);
    try {
      keyA(box("a.txt"), { ctrlKey: true });
    } finally {
      box("a.txt").removeEventListener("keydown", taken);
    }
    expect(checked()).toEqual([]);
    expect(count()).toBe("5 items");
    expect(keyA(box("a.txt"), { ctrlKey: true }).defaultPrevented).toBe(true);
  });

  it("does nothing once the browser is bound to no folder", async () => {
    await show(files(FILES));
    releaseFilesTab(shown);
    shown = "";
    expect(keyA(document.body, { ctrlKey: true }).defaultPrevented).toBe(false);
    await show(files(FILES));
    expect(keyA(document.body, { ctrlKey: true }).defaultPrevented).toBe(true);
  });

  it("does nothing from outside the browser or while another tab is shown", async () => {
    await show(files(FILES));
    const outside = document.createElement("button");
    document.body.append(outside);
    try {
      expect(keyA(outside, { ctrlKey: true }).defaultPrevented).toBe(false);
      vi.mocked(getActiveTabKind).mockReturnValue("chat");
      expect(keyA(box("a.txt"), { ctrlKey: true }).defaultPrevented).toBe(false);
      expect(checked()).toEqual([]);
      expect(count()).toBe("5 items");
    } finally {
      outside.remove();
    }
  });
});

describe("clearing and keeping the selection", () => {
  it("Escape clears a select-all, box and count included", async () => {
    await show(files(FILES));
    press(all());
    expect(checked()).toEqual(FILES);
    escape();
    expect(checked()).toEqual([]);
    expect(all().checked).toBe(false);
    expect(all().indeterminate).toBe(false);
    expect(count()).toBe("5 items");
  });

  it("clears when the browser moves to another folder", async () => {
    const dir = await show([{ name: "sub", isDir: true }, ...files(FILES)]);
    // A name both folders hold, so a kept selection would show in the new one.
    h.listings.set(`${dir}/sub`, files(["a.txt", "y.txt"]));
    press(all());
    expect(count()).toBe("6 of 6 selected");
    press(nameEl("sub"));
    await tick();
    expect(checked()).toEqual([]);
    expect(all().checked).toBe(false);
    expect(all().indeterminate).toBe(false);
    expect(count()).toBe("2 items");
  });

  it("survives a refresh for the entries that still exist", async () => {
    const dir = await show(files(["a.txt", "b.txt", "c.txt"]));
    press(box("a.txt"));
    press(box("b.txt"));
    h.listings.set(dir, files(["a.txt", "c.txt"]));
    filesChanged(dir);
    await tick();
    expect(checked()).toEqual(["a.txt"]);
    expect(count()).toBe("1 of 2 selected");
    vi.mocked(confirm).mockResolvedValueOnce(false);
    $.fbDelete.click();
    await tick();
    expect(vi.mocked(confirm).mock.calls.map((c) => c[0].title)).toEqual(["Delete a.txt?"]);
  });
});

describe("a bulk delete", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
        const body = typeof init?.body === "string" ? init.body : "{}";
        const { path } = JSON.parse(body) as { path?: string };
        const refusal = h.refusals.get(path ?? "");
        return Promise.resolve(
          refusal === undefined
            ? new Response("{}", { status: 200 })
            : new Response(JSON.stringify({ error: refusal.error }), { status: refusal.status }),
        );
      }),
    );
  });

  it("asks once, naming how many entries the select-all chose", async () => {
    await show(files(["a.txt", "b.txt", "c.txt"]));
    vi.mocked(confirm).mockResolvedValueOnce(false);
    press(all());
    $.fbDelete.click();
    await tick();
    expect(vi.mocked(confirm).mock.calls.map((c) => c[0].title)).toEqual(["Delete 3 items?"]);
  });

  it("keeps the selection made in another folder while a long delete ran", async () => {
    const dir = await show([{ name: "sub", isDir: true }, ...files(["a.txt", "b.txt"])]);
    h.listings.set(`${dir}/sub`, files(["x.txt", "y.txt"]));
    const pending: (() => void)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((r) => {
            pending.push(() => {
              r(new Response("{}", { status: 200 }));
            });
          }),
      ),
    );
    press(box("a.txt"));
    press(box("b.txt"));
    $.fbDelete.click();
    await vi.waitFor(() => {
      expect(pending).toHaveLength(2);
    });
    press(nameEl("sub"));
    await tick();
    press(box("x.txt"));
    for (const done of pending) {
      done();
    }
    await new Promise((r) => setTimeout(r, 300));
    expect(checked()).toEqual(["x.txt"]);
    expect(count()).toBe("1 of 2 selected");
  });

  it("keeps a tick made after a return to the folder while a long delete ran", async () => {
    const dir = await show([{ name: "sub", isDir: true }, ...files(["a.txt", "b.txt", "c.txt"])]);
    h.listings.set(`${dir}/sub`, files(["x.txt"]));
    const pending: (() => void)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((r) => {
            pending.push(() => {
              r(new Response("{}", { status: 200 }));
            });
          }),
      ),
    );
    press(box("b.txt"));
    press(box("c.txt"));
    $.fbDelete.click();
    await vi.waitFor(() => {
      expect(pending).toHaveLength(2);
    });
    press(nameEl("sub"));
    await tick();
    $.fbBack.click();
    await tick();
    press(box("a.txt"));
    for (const done of pending) {
      done();
    }
    await new Promise((r) => setTimeout(r, 300));
    expect(checked()).toEqual(["a.txt"]);
  });

  it("empties a folder but the entry that failed, which stays selected and is named", async () => {
    const dir = await show(files(["a.txt", "b.txt", "c.txt"]));
    h.refusals.set(`${dir}/b.txt`, { status: 403, error: "b.txt is written through its editor" });
    press(all());
    h.listings.set(dir, files(["b.txt"]));
    $.fbDelete.click();
    await vi.waitFor(() => {
      expect(errors).toHaveLength(1);
    });
    expect(errors[0]).toContain("b.txt is written through its editor");
    await vi.waitFor(() => {
      expect(count()).toBe("1 of 1 selected");
    });
    expect(checked()).toEqual(["b.txt"]);
  });
});
