// The drop zone's overlay follows the drag: it shows on a `dragover`, survives the
// pointer crossing into a nested element, hides when the pointer leaves the
// container, a second after the last `dragover` or on a drop, which hands over
// its files. Real DragEvents with a real DataTransfer, so the event shape is the
// browser's own.
import { describe, it, expect, afterEach, beforeAll, beforeEach, vi } from "vitest";
import { installDropZone, refuseStrayFileDrops } from "./drop-zone.js";

const FILE = new File(["x"], "a.txt", { type: "text/plain" });

let container: HTMLDivElement;
let child: HTMLDivElement;
let overlay: HTMLDivElement;
let onDrop: ReturnType<typeof vi.fn<(files: FileList) => void>>;
let onDragLeave: ReturnType<typeof vi.fn<() => void>>;

function drag(
  type: string,
  target: HTMLElement,
  files: readonly File[] = [FILE],
  relatedTarget: Element | null = null,
): DragEvent {
  const dataTransfer = new DataTransfer();
  for (const f of files) {
    dataTransfer.items.add(f);
  }
  const e = new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer, relatedTarget });
  target.dispatchEvent(e);
  return e;
}

function shown(): boolean {
  return !overlay.classList.contains("hidden");
}

beforeEach(() => {
  vi.useFakeTimers();
  container = document.createElement("div");
  child = document.createElement("div");
  overlay = document.createElement("div");
  overlay.className = "hidden";
  container.append(child, overlay);
  document.body.replaceChildren(container);
  onDrop = vi.fn<(files: FileList) => void>();
  onDragLeave = vi.fn<() => void>();
  installDropZone({ container, overlay, onDrop, onDragLeave });
});

afterEach(() => {
  vi.useRealTimers();
});

describe("installDropZone", () => {
  it.each(["dragenter", "dragover"])("shows the overlay on the first %s", (first) => {
    expect.assertions(1);
    drag(first, container);
    expect(shown()).toBe(true);
  });

  it("keeps the overlay while the pointer crosses into a nested element", () => {
    expect.assertions(2);
    drag("dragover", container);
    drag("dragenter", child);
    drag("dragleave", container, [FILE], child);
    expect(shown()).toBe(true);
    expect(onDragLeave).not.toHaveBeenCalled();
  });

  it("hides the overlay and reports the leave at once when the pointer goes outside", () => {
    expect.assertions(4);
    for (const outside of [document.body, null]) {
      onDragLeave.mockClear();
      drag("dragover", child);
      drag("dragleave", child, [FILE], outside);
      expect(shown()).toBe(false);
      expect(onDragLeave).toHaveBeenCalledTimes(1);
    }
  });

  it("hides a second after the last dragover when an element replaced under the pointer reports no leave", () => {
    expect.assertions(3);
    drag("dragover", child);
    child.remove();
    vi.advanceTimersByTime(900);
    drag("dragover", container);
    vi.advanceTimersByTime(999);
    expect(shown()).toBe(true);
    vi.advanceTimersByTime(1);
    expect(shown()).toBe(false);
    expect(onDragLeave).toHaveBeenCalledTimes(1);
  });

  it("hides the overlay on a drop and hands over the dropped files", () => {
    expect.assertions(3);
    drag("dragenter", container);
    drag("drop", child);
    expect(shown()).toBe(false);
    expect(onDrop).toHaveBeenCalledTimes(1);
    expect(onDrop.mock.calls[0]?.[0][0]?.name).toBe("a.txt");
  });

  it("leaves a drag of text to the field under it", () => {
    expect.assertions(4);
    expect(drag("dragover", child, []).defaultPrevented).toBe(false);
    expect(shown()).toBe(false);
    expect(drag("drop", child, []).defaultPrevented).toBe(false);
    expect(onDrop).not.toHaveBeenCalled();
  });
});

describe("refuseStrayFileDrops", () => {
  let beside: HTMLDivElement;

  beforeAll(() => {
    refuseStrayFileDrops();
  });
  beforeEach(() => {
    beside = document.createElement("div");
    document.body.append(beside);
  });

  it.each(["dragover", "drop"])("refuses a %s of files that nothing handled", (type) => {
    expect.assertions(1);
    expect(drag(type, beside).defaultPrevented).toBe(true);
  });

  it("offers no drop there, and leaves the drop zone's own", () => {
    expect.assertions(2);
    const effect = vi.spyOn(DataTransfer.prototype, "dropEffect", "set");
    drag("dragover", beside);
    expect(effect).toHaveBeenLastCalledWith("none");
    drag("dragover", child);
    expect(effect).toHaveBeenLastCalledWith("copy");
    effect.mockRestore();
  });

  it("leaves a drag of text and a file input alone", () => {
    expect.assertions(2);
    expect(drag("drop", beside, []).defaultPrevented).toBe(false);
    const input = document.createElement("input");
    input.type = "file";
    beside.append(input);
    expect(drag("drop", input).defaultPrevented).toBe(false);
  });
});
