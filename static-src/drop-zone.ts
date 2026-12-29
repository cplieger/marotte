import { announce } from "./legacy-ui/announce.js";

/** Options for installing a drop zone on a container element. */
interface DropZoneOptions {
  /** The element that receives drag events. */
  container: HTMLElement;
  /** The overlay element to show/hide (must have a "hidden" class toggle). */
  overlay: HTMLElement;
  /** Called on dragover (e.g. folder targeting); dropEffect is always "copy". */
  onDragOver?: (e: DragEvent) => void;
  /** Called when the drag has left the container or ended in a drop. */
  onDragLeave?: () => void;
  /** Called when files are dropped. Receives the FileList. */
  onDrop: (files: FileList) => void;
}

/** Browsers send `dragover` about every 350 ms while the pointer is over an element (HTML, drag-and-drop processing
 *  model), so a second without one is taken for a drag that left. */
const GONE_MS = 1000;

/** A drag of text belongs to the field it is dropped on. */
function dragsFiles(e: DragEvent): e is DragEvent & { readonly dataTransfer: DataTransfer } {
  return e.dataTransfer?.types.includes("Files") === true;
}

/**
 * Install drag-drop listeners with overlay feedback. The overlay follows `dragover` and not a count of enters and
 * leaves, because an element replaced under the pointer never reports its leave. Announces drop-target activation
 * through the shared announce() live region.
 */
export function installDropZone(opts: DropZoneOptions): void {
  let gone: ReturnType<typeof setTimeout> | undefined;

  const hide = (): void => {
    clearTimeout(gone);
    opts.overlay.classList.add("hidden");
    opts.onDragLeave?.();
  };
  const over = (e: DragEvent): void => {
    if (!dragsFiles(e)) {
      return;
    }
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
    if (opts.overlay.classList.contains("hidden")) {
      opts.overlay.classList.remove("hidden");
      announce("Drop target active, release to upload files", "assertive");
    }
    clearTimeout(gone);
    gone = setTimeout(hide, GONE_MS);
    opts.onDragOver?.(e);
  };

  opts.container.addEventListener("dragenter", over);
  opts.container.addEventListener("dragover", over);
  opts.container.addEventListener("dragleave", (e: DragEvent) => {
    // Null outside the window.
    if (!(e.relatedTarget instanceof Node && opts.container.contains(e.relatedTarget))) {
      hide();
    }
  });
  opts.container.addEventListener("drop", (e: DragEvent) => {
    if (!dragsFiles(e)) {
      return;
    }
    e.preventDefault();
    if (e.dataTransfer.files.length > 0) {
      opts.onDrop(e.dataTransfer.files);
    }
    hide();
  });
}

/** Refuse files dropped where nothing takes them: the browser would open the file in place of the page. A file input
 *  takes its own drop. */
export function refuseStrayFileDrops(): void {
  const refuse = (e: DragEvent): void => {
    if (
      e.defaultPrevented ||
      !dragsFiles(e) ||
      (e.target instanceof Element && e.target.matches('input[type="file"]'))
    ) {
      return;
    }
    e.preventDefault();
    e.dataTransfer.dropEffect = "none";
  };
  document.addEventListener("dragover", refuse);
  document.addEventListener("drop", refuse);
}
