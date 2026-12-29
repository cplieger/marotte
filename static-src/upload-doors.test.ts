// ---------------------------------------------------------------------------
// The upload doors OTHER than the composer's (files-drop.test.ts): the offending file is named
// before anything is sent, and a partly legal batch sends the legal part. The two DIALOG doors'
// wiring is files-picker.test.ts and files-tabs.test.ts, their dialog file-dialog.test.ts; they
// screen with screenUploads, driven here and in upload-policy.test.ts.
// ---------------------------------------------------------------------------
import { beforeEach, describe, expect, it, vi } from "vitest";

import { MAX_UPLOAD_FILES, MAX_UPLOAD_TOTAL_BYTES } from "./upload-policy.js";

const dispatch = vi.fn();
const attachPathsToChat = vi.fn();
/** Each read mints a new target, so a test can tell whether the attach used the gesture's read. */
const targetReads: { chatID: string; generation: number }[] = [];
function attachTarget(): { chatID: string; generation: number } {
  const target = { chatID: `c-${String(targetReads.length + 1)}`, generation: 0 };
  targetReads.push(target);
  return target;
}
const toastError = vi.fn();

vi.mock("./actions/files.js", () => ({
  upload: {
    get dispatch() {
      return dispatch;
    },
  },
  partialUploadOf: (): string[] => [],
}));
vi.mock("./chat.js", () => ({ attachPathsToChat, attachTarget }));
vi.mock("./toast.js", () => ({ error: toastError, success: vi.fn(), info: vi.fn() }));

/** A File of a given size without allocating the bytes. */
function sized(name: string, size: number): File {
  const f = new File(["x"], name, { type: "text/plain" });
  Object.defineProperty(f, "size", { value: size });
  return f;
}

function fileList(files: File[]): FileList {
  const dt = new DataTransfer();
  for (const f of files) {
    dt.items.add(f);
  }
  return dt.files;
}

interface UploadArgs {
  files: FileList;
  targetDir: string;
}

function lastArgs(): UploadArgs | undefined {
  return dispatch.mock.calls.at(-1)?.[0] as UploadArgs | undefined;
}

function names(files: FileList | undefined): string[] {
  return Array.from(files ?? [], (f) => f.name);
}

// --- Door: drag-drop into the file browser -------------------------------

vi.mock("./dom.js", () => ({
  $: {
    get fbList() {
      let list = document.getElementById("fb-list");
      if (list === null) {
        const wrap = document.createElement("div");
        wrap.id = "fb-list-wrap";
        list = document.createElement("div");
        list.id = "fb-list";
        wrap.appendChild(list);
        document.body.appendChild(wrap);
      }
      return list;
    },
    get fbDropOverlay() {
      let o = document.getElementById("fb-drop-overlay");
      if (o === null) {
        o = document.createElement("div");
        o.id = "fb-drop-overlay";
        document.body.appendChild(o);
      }
      return o;
    },
  },
}));

async function dropInBrowser(files: File[], currentPath = "/workspace"): Promise<void> {
  document.body.innerHTML = "";
  const { initBrowserDragDrop } = await import("./files-browser-drop.js");
  const { $ } = await import("./dom.js");
  const wrap = $.fbList.parentElement;
  initBrowserDragDrop({
    getCurrentPath: () => currentPath,
    getEntryMap: () => new Map(),
    reload: vi.fn(),
  });
  const event = new Event("drop", { bubbles: true, cancelable: true }) as DragEvent;
  Object.defineProperty(event, "dataTransfer", {
    value: { types: ["Files"], files: fileList(files) },
  });
  wrap?.dispatchEvent(event);
}

describe("the file browser's drop door", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.resetModules();
  });

  it("names the over-cap file and sends the rest", async () => {
    await dropInBrowser([
      sized("ok.txt", 10),
      sized("big.zip", MAX_UPLOAD_TOTAL_BYTES + 1),
      sized("also-ok.txt", 20),
    ]);
    expect(names(lastArgs()?.files)).toEqual(["ok.txt", "also-ok.txt"]);
    expect(toastError).toHaveBeenCalledWith(expect.stringContaining("big.zip"));
  });

  it("sends nothing when every file is refused", async () => {
    await dropInBrowser([sized("big.zip", MAX_UPLOAD_TOTAL_BYTES + 1)]);
    expect(dispatch).not.toHaveBeenCalled();
    expect(toastError).toHaveBeenCalledOnce();
  });

  // Sized from the const rather than a literal, so raising the cap cannot turn
  // this into a batch that fits and stop exercising the total.
  it("refuses the file that would take the request over the total", async () => {
    const each = Math.floor(MAX_UPLOAD_TOTAL_BYTES * 0.6);
    await dropInBrowser([sized("a.bin", each), sized("b.bin", each)]);
    expect(names(lastArgs()?.files)).toEqual(["a.bin"]);
    expect(toastError).toHaveBeenCalledWith(expect.stringContaining("b.bin"));
  });

  it("caps a dropped folder", async () => {
    const many = Array.from({ length: MAX_UPLOAD_FILES + 5 }, (_, i) =>
      sized(`f${String(i)}.txt`, 1),
    );
    await dropInBrowser(many);
    expect(lastArgs()?.files.length).toBe(MAX_UPLOAD_FILES);
    expect(toastError).toHaveBeenCalledOnce();
  });

  // The screening must not disturb what this door is FOR: uploading where the
  // user is looking, which is the composer door's one real difference.
  it("stays silent on the common path and keeps uploading to the current dir", async () => {
    await dropInBrowser([sized("a.txt", 1)], "/workspace/sub");
    expect(toastError).not.toHaveBeenCalled();
    expect(dispatch).toHaveBeenCalledOnce();
    expect(lastArgs()?.targetDir).toBe("/workspace/sub");
    expect(names(lastArgs()?.files)).toEqual(["a.txt"]);
  });

  it("attaches to the chat read at the drop, not one read when the upload answers", async () => {
    await dropInBrowser([sized("a.txt", 1)]);
    const gesture = targetReads.at(-1);
    const opts = dispatch.mock.calls.at(-1)?.[1] as { onSuccess: (paths: string[]) => void };
    opts.onSuccess(["/workspace/a.txt"]);
    expect(attachPathsToChat).toHaveBeenCalledWith(["/workspace/a.txt"], gesture);
    expect(targetReads.at(-1)).toBe(gesture);
  });
});

// --- The screening step every door shares ---------------------------------
//
// Here rather than in the node-only upload-policy.test.ts: rebuilding a FileList needs a DOM.

describe("screenUploads", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.resetModules();
  });

  it("passes a clean batch through UNCHANGED, allocating no copy", async () => {
    const { screenUploads } = await import("./upload-policy.js");
    const input = fileList([sized("a.txt", 1), sized("b.txt", 2)]);
    const out = screenUploads(input);
    expect(out.skipped).toBe("");
    // Identity, not equality: the common path must not build a DataTransfer per
    // drop to arrive at the same list.
    expect(out.files).toBe(input);
  });

  it("returns null files and a message when everything is refused", async () => {
    const { screenUploads } = await import("./upload-policy.js");
    const out = screenUploads(fileList([sized("big.zip", MAX_UPLOAD_TOTAL_BYTES + 1)]));
    expect(out.files).toBeNull();
    expect(out.skipped).toContain("big.zip");
  });

  it("shortens a mixed batch and names the first refusal", async () => {
    const { screenUploads } = await import("./upload-policy.js");
    const out = screenUploads(
      fileList([sized("ok.txt", 5), sized("big.zip", MAX_UPLOAD_TOTAL_BYTES + 1)]),
    );
    expect(names(out.files ?? undefined)).toEqual(["ok.txt"]);
    expect(out.skipped).toContain("big.zip");
  });

  it("preserves input order in a shortened batch", async () => {
    const { screenUploads } = await import("./upload-policy.js");
    const out = screenUploads(
      fileList([
        sized("1.txt", 1),
        sized("big.zip", MAX_UPLOAD_TOTAL_BYTES + 1),
        sized("2.txt", 1),
        sized("3.txt", 1),
      ]),
    );
    expect(names(out.files ?? undefined)).toEqual(["1.txt", "2.txt", "3.txt"]);
  });

  it("reports an empty gesture as nothing to send and nothing to say", async () => {
    const { screenUploads } = await import("./upload-policy.js");
    const out = screenUploads(fileList([]));
    expect(out.files).toBeNull();
    expect(out.skipped).toBe("");
  });
});
