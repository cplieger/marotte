// The composer's upload target and pre-flight: the arguments initChatAttach hands the upload action.
import { beforeEach, describe, expect, it, vi } from "vitest";

import { MAX_UPLOAD_FILES, MAX_UPLOAD_TOTAL_BYTES, UPLOADS_DIR } from "./upload-policy.js";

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
  partialUploadOf: (cause: unknown): string[] => {
    if (typeof cause !== "object" || cause === null || !("uploaded" in cause)) {
      return [];
    }
    const { uploaded } = cause;
    return Array.isArray(uploaded) ? (uploaded as string[]) : [];
  },
}));
vi.mock("./chat.js", () => ({ attachPathsToChat, attachTarget }));
vi.mock("./toast.js", () => ({ error: toastError, success: vi.fn(), info: vi.fn() }));

function mountComposer(): HTMLDivElement {
  document.body.innerHTML = `
    <div id="chat-view"></div>
    <textarea id="prompt-input"></textarea>
  `;
  return document.getElementById("chat-view") as HTMLDivElement;
}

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

async function drop(files: File[]): Promise<{ files: FileList; targetDir: string } | undefined> {
  const chatView = mountComposer();
  const { initChatAttach } = await import("./files-drop.js");
  initChatAttach();
  const event = new Event("drop", { bubbles: true, cancelable: true }) as DragEvent;
  Object.defineProperty(event, "dataTransfer", {
    value: { types: ["Files"], files: fileList(files) },
  });
  chatView.dispatchEvent(event);
  return dispatch.mock.calls.at(-1)?.[0] as { files: FileList; targetDir: string } | undefined;
}

describe("the composer's upload target", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  // The server cleans "." to "/", which is inside no granted mount, so a "." target answered 403.
  it("is the uploads folder, never the root-collapsing '.'", async () => {
    const args = await drop([sized("a.txt", 10)]);
    expect(args?.targetDir).toBe(UPLOADS_DIR);
    expect(args?.targetDir).not.toBe(".");
    expect(args?.targetDir).not.toBe("");
    expect(args?.targetDir).not.toBe("/");
  });

  it("attaches every path the upload returned", async () => {
    await drop([sized("a.txt", 10)]);
    const opts = dispatch.mock.calls.at(-1)?.[1] as {
      onSuccess: (paths: string[]) => void;
    };
    const gesture = targetReads.at(-1);
    opts.onSuccess([`${UPLOADS_DIR}/a.txt`, `${UPLOADS_DIR}/b.txt`]);
    // One call for the batch, or a drop onto an empty workspace creates a chat per file.
    expect(attachPathsToChat).toHaveBeenCalledTimes(1);
    // The target read at the drop, not one read when the upload answered.
    expect(attachPathsToChat).toHaveBeenCalledWith(
      [`${UPLOADS_DIR}/a.txt`, `${UPLOADS_DIR}/b.txt`],
      gesture,
    );
    expect(targetReads.at(-1)).toBe(gesture);
  });

  // A partially failed batch is not rolled back, so what landed is attached.
  it("attaches the partial batch when the upload failed partway", async () => {
    await drop([sized("a.txt", 10)]);
    const opts = dispatch.mock.calls.at(-1)?.[1] as {
      onError: (err: { message: string; cause?: unknown }) => void;
    };
    const gesture = targetReads.at(-1);
    opts.onError({
      message: "1 of 2 uploaded, then big.zip failed: upload too large",
      cause: { uploaded: [`${UPLOADS_DIR}/a.txt`] },
    });
    expect(attachPathsToChat).toHaveBeenCalledWith([`${UPLOADS_DIR}/a.txt`], gesture);
    expect(targetReads.at(-1)).toBe(gesture);
  });

  it("attaches nothing when the failure carries no partial batch", async () => {
    await drop([sized("a.txt", 10)]);
    const opts = dispatch.mock.calls.at(-1)?.[1] as {
      onError: (err: { message: string; cause?: unknown }) => void;
    };
    const gesture = targetReads.at(-1);
    opts.onError({ message: "Upload failed" });
    expect(attachPathsToChat).toHaveBeenCalledWith([], gesture);
  });
});

describe("the composer's upload pre-flight", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("sends only the files under the limit and says what it skipped", async () => {
    const args = await drop([
      sized("ok.txt", 10),
      sized("big.zip", MAX_UPLOAD_TOTAL_BYTES + 1),
      sized("also-ok.txt", 20),
    ]);
    expect(Array.from(args?.files ?? [], (f) => f.name)).toEqual(["ok.txt", "also-ok.txt"]);
    expect(toastError).toHaveBeenCalledWith(expect.stringContaining("big.zip"));
  });

  it("does not dispatch at all when every file is refused", async () => {
    await drop([sized("big.zip", MAX_UPLOAD_TOTAL_BYTES + 1)]);
    expect(dispatch).not.toHaveBeenCalled();
    expect(toastError).toHaveBeenCalledOnce();
  });

  // The server limit is on the multipart request, not each file. Sized from the const.
  it("drops the file that would take the request over the total", async () => {
    const each = Math.floor(MAX_UPLOAD_TOTAL_BYTES * 0.6);
    const args = await drop([sized("a.bin", each), sized("b.bin", each)]);
    expect(Array.from(args?.files ?? [], (f) => f.name)).toEqual(["a.bin"]);
    expect(toastError).toHaveBeenCalledWith(expect.stringContaining("b.bin"));
  });

  it("stays silent on the common path", async () => {
    await drop([sized("a.txt", 1), sized("b.txt", 2)]);
    expect(toastError).not.toHaveBeenCalled();
    expect(dispatch).toHaveBeenCalledOnce();
  });

  it("caps a dropped folder rather than opening a long opaque upload", async () => {
    const many = Array.from({ length: MAX_UPLOAD_FILES + 5 }, (_, i) =>
      sized(`f${String(i)}.txt`, 1),
    );
    const args = await drop(many);
    expect(args?.files.length).toBe(MAX_UPLOAD_FILES);
    expect(toastError).toHaveBeenCalledOnce();
  });
});
