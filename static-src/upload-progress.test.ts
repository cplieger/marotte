// `uploadFiles`'s request and progress reporting. The container carries NO `role="progressbar"` (its children
// would be presentational, hiding Cancel), and the native <progress>'s value path has three states:
// determinate sets a value, indeterminate REMOVES it, a later tick restores it. `upload.ts` is
// excluded from coverage for its XHR shell; a fake XMLHttpRequest reaches every branch here.

import { vi, describe, it, expect, beforeEach, afterEach } from "vitest";

vi.mock("./actions/index.js", () => ({
  hasErrorString: (x: unknown): boolean =>
    typeof x === "object" && x !== null && typeof (x as { error?: unknown }).error === "string",
}));

// The registry reads the ids the shipped page declares; the test builds that row.
vi.mock("./dom.js", () => ({
  $: {
    get uploadProgress() {
      return document.getElementById("upload-progress");
    },
    get uploadProgressBar() {
      return document.getElementById("upload-progress-bar");
    },
    get uploadProgressLabel() {
      return document.getElementById("upload-progress-label");
    },
    get uploadProgressCancel() {
      return document.getElementById("upload-progress-cancel");
    },
  },
}));

import {
  _resetForTest as forgetServerEpoch,
  noteServerEpoch,
  setEpochChangeSink,
} from "./server-epoch.js";
import { uploadFiles } from "./upload.js";

type Listener = (e: Event) => void;

/** The one XHR every case drives. Only the surface `uploadFiles` touches. */
class FakeXHR {
  static last: FakeXHR | null = null;
  status = 200;
  responseText = "{}";
  readonly responseHeaders = new Map<string, string>();
  readonly upload = {
    listeners: new Map<string, Listener[]>(),
    addEventListener(type: string, fn: Listener) {
      const list = this.listeners.get(type) ?? [];
      list.push(fn);
      this.listeners.set(type, list);
    },
  };
  private readonly listeners = new Map<string, Listener[]>();
  sent = false;
  method = "";
  url = "";
  body: unknown = undefined;

  constructor() {
    FakeXHR.last = this;
  }

  open(method: string, url: string): void {
    this.method = method;
    this.url = url;
  }

  send(body?: unknown): void {
    this.sent = true;
    this.body = body;
  }

  abort(): void {
    this.fire("abort");
  }

  getResponseHeader(name: string): string | null {
    return this.responseHeaders.get(name.toLowerCase()) ?? null;
  }

  addEventListener(type: string, fn: Listener): void {
    const list = this.listeners.get(type) ?? [];
    list.push(fn);
    this.listeners.set(type, list);
  }

  fire(type: string): void {
    for (const fn of this.listeners.get(type) ?? []) {
      fn(new Event(type));
    }
  }

  progress(loaded: number, total: number, lengthComputable: boolean): void {
    for (const fn of this.upload.listeners.get("progress") ?? []) {
      fn(new ProgressEvent("progress", { loaded, total, lengthComputable }));
    }
  }
}

function mountRow(): { bar: HTMLProgressElement; row: HTMLElement; label: HTMLElement } {
  document.body.replaceChildren();
  const row = document.createElement("div");
  row.id = "upload-progress";
  row.className = "upload-progress upload-closed";
  const bar = document.createElement("progress");
  bar.id = "upload-progress-bar";
  bar.className = "upload-progress-bar";
  bar.max = 100;
  bar.value = 0;
  bar.setAttribute("aria-label", "Upload progress");
  const label = document.createElement("span");
  label.id = "upload-progress-label";
  label.className = "upload-progress-label";
  const cancel = document.createElement("button");
  cancel.type = "button";
  cancel.id = "upload-progress-cancel";
  cancel.className = "upload-progress-cancel hidden";
  row.append(bar, label, cancel);
  document.body.appendChild(row);
  return { bar, row, label };
}

function fileList(...names: string[]): FileList {
  const files = names.map((n) => new File(["x"], n));
  return {
    length: files.length,
    item: (i: number) => files[i] ?? null,
    ...Object.fromEntries(files.map((f, i) => [i, f])),
    [Symbol.iterator]: () => files[Symbol.iterator](),
  } as unknown as FileList;
}

function start(...names: string[]): {
  bar: HTMLProgressElement;
  row: HTMLElement;
  label: HTMLElement;
  xhr: FakeXHR;
} {
  const parts = mountRow();
  uploadFiles({ files: fileList(...names), targetDir: "/uploads" });
  const xhr = FakeXHR.last;
  expect(xhr, "uploadFiles created an XHR").not.toBeNull();
  if (xhr === null) {
    throw new Error("no xhr");
  }
  return { ...parts, xhr };
}

beforeEach(() => {
  FakeXHR.last = null;
  vi.stubGlobal("XMLHttpRequest", FakeXHR);
});

afterEach(() => {
  document.body.replaceChildren();
  forgetServerEpoch();
});

describe("the container is a plain layout div", () => {
  it("claims no progressbar role, so the Cancel button stays in the a11y tree", () => {
    const { row } = start("a.png");
    // Every one of these was set on the container before the conversion, and
    // `role="progressbar"` is what made its children presentational.
    expect(row.getAttribute("role")).toBeNull();
    expect(row.getAttribute("aria-valuemin")).toBeNull();
    expect(row.getAttribute("aria-valuemax")).toBeNull();
    expect(row.getAttribute("aria-valuenow")).toBeNull();
    expect(row.getAttribute("aria-label")).toBeNull();
    // The button it contains is a real button again, not a presentational span.
    const cancel = row.querySelector("#upload-progress-cancel");
    expect(cancel).not.toBeNull();
    expect(cancel?.classList.contains("hidden")).toBe(false);
  });

  it("names the bar itself with the file count the container's label carried", () => {
    const { bar } = start("a.png", "b.png", "c.png");
    expect(bar.getAttribute("aria-label")).toBe("Uploading 3 file(s)");
  });

  it("opens the row and starts the bar at zero", () => {
    const { bar, row, label } = start("a.png");
    expect(row.classList.contains("upload-closed")).toBe(false);
    expect(bar.value).toBe(0);
    expect(label.textContent).toBe("Uploading 1 file(s)…");
  });
});

describe("the progress path", () => {
  it("assigns the percentage on a determinate tick", () => {
    const { bar, label, xhr } = start("a.png");
    xhr.progress(42, 100, true);
    expect(bar.value).toBe(42);
    expect(bar.position).toBeCloseTo(0.42, 5);
    expect(label.textContent).toBe("Uploading… 42%");
  });

  it("goes indeterminate when the total is unknown, then recovers", () => {
    const { bar, label, xhr } = start("a.png");
    xhr.progress(30, 100, true);
    expect(bar.hasAttribute("value")).toBe(true);

    xhr.progress(60, 0, false);
    // Not "value 0": a valueless <progress> is the native indeterminate rendering.
    expect(bar.hasAttribute("value")).toBe(false);
    expect(bar.position).toBe(-1);
    expect(label.textContent).toBe("Uploading…");

    xhr.progress(80, 100, true);
    expect(bar.value).toBe(80);
    expect(bar.position).toBeCloseTo(0.8, 5);
  });

  it("fills the bar on a successful load", () => {
    const { bar, label, xhr } = start("a.png");
    xhr.progress(42, 100, true);
    xhr.status = 200;
    xhr.responseText = '{"uploaded":["a.png"]}';
    xhr.fire("load");
    expect(bar.value).toBe(100);
    expect(label.textContent).toBe("Upload complete");
  });
});

describe("the failure paths write the label and nothing else", () => {
  // They never touched the bar before the conversion either; pinned so a later
  // edit does not "helpfully" zero it, which would report a fresh upload rather
  // than a stopped one.
  const cases = [
    { name: "a transport error", drive: (x: FakeXHR) => x.fire("error"), label: "Upload failed" },
    { name: "a cancel", drive: (x: FakeXHR) => x.abort(), label: "Upload cancelled" },
  ] as const;

  for (const c of cases) {
    it(`leaves the bar where it was on ${c.name}`, () => {
      const { bar, label, xhr } = start("a.png");
      xhr.progress(42, 100, true);
      c.drive(xhr);
      expect(label.textContent).toBe(c.label);
      expect(bar.value).toBe(42);
    });
  }

  it("reports a server rejection in the label and leaves the bar alone", () => {
    const { bar, label, xhr } = start("a.png");
    xhr.progress(42, 100, true);
    xhr.status = 413;
    xhr.responseText = '{"error":"upload too large"}';
    xhr.fire("load");
    expect(label.textContent).toBe("upload too large");
    expect(bar.value).toBe(42);
  });
});

describe("the request", () => {
  // A ReadableStream body (File.stream(), fetch `duplex: "half"`) is not one WebKit sends.
  it("POSTs a FormData whose parts are the File objects, never a stream", () => {
    const { xhr } = start("a.png", "b.txt");
    expect(xhr.method).toBe("POST");
    expect(xhr.url).toBe("/api/file/upload");
    expect(xhr.body).toBeInstanceOf(FormData);
    const form = xhr.body as FormData;
    expect(form.get("dir")).toBe("/uploads");
    const parts = form.getAll("files");
    expect(parts.every((p) => p instanceof File)).toBe(true);
    expect(parts.map((p) => (p instanceof File ? p.name : p))).toEqual(["a.png", "b.txt"]);
  });
});

describe("the answer's process", () => {
  it("is noted, and the upload still completes with the server's names", () => {
    let changes = 0;
    setEpochChangeSink(() => {
      changes++;
    });
    noteServerEpoch("0123456789abcdef");
    const done = vi.fn();
    mountRow();
    uploadFiles({ files: fileList("a.png"), targetDir: "/uploads", onComplete: done });
    const xhr = FakeXHR.last;
    if (xhr === null) {
      throw new Error("no xhr");
    }
    xhr.responseHeaders.set("marotte-epoch", "fedcba9876543210");
    xhr.responseText = '{"uploaded":["a-1.png"]}';
    xhr.fire("load");

    expect(changes).toBe(1);
    expect(done).toHaveBeenCalledWith(["/uploads/a-1.png"]);
  });
});

describe("an upload whose bytes stop moving", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function upload(): { onError: ReturnType<typeof vi.fn>; label: HTMLElement; xhr: FakeXHR } {
    const { label } = mountRow();
    const onError = vi.fn();
    uploadFiles({ files: fileList("a.png"), targetDir: "/uploads", onError });
    const xhr = FakeXHR.last;
    if (xhr === null) {
      throw new Error("no xhr");
    }
    return { onError, label, xhr };
  }

  it("is given up as timed out after 90 seconds of silence, counted from the last progress", () => {
    const { onError, label, xhr } = upload();
    // Ten minutes of a slow line that still moves.
    for (let i = 1; i <= 10; i++) {
      vi.advanceTimersByTime(60_000);
      xhr.progress(i, 100, true);
    }
    vi.advanceTimersByTime(89_999);
    expect(onError).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onError).toHaveBeenCalledExactlyOnceWith("Upload timed out", []);
    expect(label.textContent).toBe("Upload timed out");
  });

  it("waits for the server without a limit once every byte is sent", () => {
    const { onError, xhr } = upload();
    xhr.progress(100, 100, true);
    for (const sent of xhr.upload.listeners.get("load") ?? []) {
      sent(new ProgressEvent("load"));
    }
    vi.advanceTimersByTime(600_000);
    expect(onError).not.toHaveBeenCalled();
  });

  it("is given up when no byte ever moved, and never once the server answered", () => {
    const silent = upload();
    vi.advanceTimersByTime(90_000);
    expect(silent.onError).toHaveBeenCalledExactlyOnceWith("Upload timed out", []);

    const answered = upload();
    const abort = vi.spyOn(answered.xhr, "abort");
    answered.xhr.fire("load");
    vi.advanceTimersByTime(90_000);
    expect(abort).not.toHaveBeenCalled();
  });
});
