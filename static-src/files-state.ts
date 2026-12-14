// File browser state, DOM-free.

import { FB_ROOT, type FileEntry } from "./files-shared.js";

export class FileBrowserState {
  currentPath: string;
  history: string[];
  historyIdx = 0;
  selected = new Set<string>();
  lastClickedName = "";
  entries: FileEntry[] = [];
  /** `entries` starts as `[]`, so an empty directory and an unread one look alike; the placeholder arms only for the latter. */
  answered = false;
  /** Why `currentPath`'s last listing failed, "" when it did not; the list renders it in place of the rows. */
  listError = "";
  entryMap = new Map<string, FileEntry>();
  dirWritable = true;
  sortedNames: string[] = [];
  /** Every files tab paints into one shared scroller, so the offset lives here; a directory change resets it. */
  scrollTop = 0;
  /** A move reset `scrollTop` and the shared scroller still stands where the folder left behind did: the folder's
   *  first answer puts it there, and the old listing's scrolls are not this folder's to record. */
  scrollOwed = false;
  /** Bumped by every move, a return to the same folder included, so a late answer can tell it was overtaken. */
  moves = 0;

  /**
   * True until the origin folder loads, so an unreachable origin falls back to the mounts listing once. Per browser:
   * N browsers share one fetch holder. A reader's own move retires it, or that folder's failure would heal to root.
   */
  pendingRestore = true;

  /**
   * The path field moved here and no answer has said what `currentPath` is yet: it is unpublished, and a file answer
   * opens it. Held here, not by the request, so a superseded request leaves it for the next load; any move clears it.
   */
  pendingOpen = false;

  /** A name to select when `currentPath`'s next listing lands, "" for none; the answer or any move clears it. */
  pendingSelect = "";

  /**
   * Run once after `currentPath`'s next listing renders, whichever request lists it (a create's rename or retry must
   * read a listing taken after the create); a failed listing, any move or another browser's binding drops it.
   */
  afterListing: (() => void) | null = null;

  /** A browser opened at `at` with both nav buttons disabled (`navigate` would push and enable Back). */
  constructor(at: string = FB_ROOT) {
    this.currentPath = at;
    this.history = [at];
  }

  /** Push `path` onto the trail; false (and nothing changes) when it is already the current folder. */
  navigate(path: string): boolean {
    if (path === this.currentPath) {
      return false;
    }
    this.history.length = this.historyIdx + 1;
    this.history.push(path);
    this.historyIdx = this.history.length - 1;
    this.enter(path);
    return true;
  }

  goBack(): boolean {
    if (this.historyIdx <= 0) {
      return false;
    }
    this.historyIdx--;
    this.enter(this.history[this.historyIdx]!); // eslint-disable-line @typescript-eslint/no-non-null-assertion
    return true;
  }

  goForward(): boolean {
    if (this.historyIdx >= this.history.length - 1) {
      return false;
    }
    this.historyIdx++;
    this.enter(this.history[this.historyIdx]!); // eslint-disable-line @typescript-eslint/no-non-null-assertion
    return true;
  }

  /**
   * Swap the current trail entry for `path` without pushing, collapsing onto an equal predecessor so the trail never
   * holds one folder twice in a row.
   */
  replaceCurrent(path: string): void {
    if (this.historyIdx > 0 && this.history[this.historyIdx - 1] === path) {
      this.history.length = this.historyIdx;
      this.historyIdx--;
    } else {
      this.history[this.historyIdx] = path;
    }
    this.enter(path);
  }

  /**
   * Point at a directory from outside the trail (history entry, deep link). Adjacent-first: while active, the document
   * trail and this trail are one, so a move onto a neighbour steps rather than pushes.
   */
  pointTo(dir: string): void {
    if (dir === this.currentPath) {
      this.pendingOpen = false;
      return;
    }
    if (this.history[this.historyIdx - 1] === dir) {
      this.goBack();
      return;
    }
    if (this.history[this.historyIdx + 1] === dir) {
      this.goForward();
      return;
    }
    this.navigate(dir);
  }

  /** Back to the mounts listing, not the origin: the auto-heal is the one caller, and healing to an unreachable origin loops. */
  reset(): void {
    this.history.length = 0;
    this.history.push(FB_ROOT);
    this.historyIdx = 0;
    this.enter(FB_ROOT);
    this.entries = [];
    this.entryMap.clear();
    this.dirWritable = true;
    this.sortedNames = [];
  }

  selectEntry(name: string): void {
    this.selected.add(name);
    this.lastClickedName = name;
  }

  deselectEntry(name: string): void {
    this.selected.delete(name);
    this.lastClickedName = name;
  }

  toggleEntry(name: string): void {
    if (this.selected.has(name)) {
      this.deselectEntry(name);
    } else {
      this.selectEntry(name);
    }
  }

  /**
   * Give every row from the anchor to `name` the state a plain press gives `name`, so a range onto a ticked row
   * clears, and anchor on `name`; with no anchor in `sortedNames`, toggle `name`.
   */
  extendTo(name: string): void {
    const a = this.sortedNames.indexOf(this.lastClickedName);
    const b = this.sortedNames.indexOf(name);
    if (a === -1 || b === -1) {
      this.toggleEntry(name);
      return;
    }
    const on = !this.selected.has(name);
    for (const n of this.sortedNames.slice(Math.min(a, b), Math.max(a, b) + 1)) {
      if (on) {
        this.selected.add(n);
      } else {
        this.selected.delete(n);
      }
    }
    this.lastClickedName = name;
  }

  /** Every entry of the shown listing; the anchor stays. Before a move's listing lands, `sortedNames` is the old folder's. */
  selectAll(): void {
    if (!this.answered) {
      return;
    }
    for (const n of this.sortedNames) {
      this.selected.add(n);
    }
  }

  deselectAll(): void {
    this.selected.clear();
  }

  /** Drop the selected names a fresh listing no longer holds, so the selection survives a refresh. */
  keepListed(): void {
    for (const n of this.selected) {
      if (!this.entryMap.has(n)) {
        this.selected.delete(n);
      }
    }
  }

  /** What every move onto a folder resets; the listing state (`entries`) stays until the new answer lands. */
  private enter(path: string): void {
    this.moves++;
    this.currentPath = path;
    this.answered = false;
    this.listError = "";
    this.pendingOpen = false;
    this.pendingSelect = "";
    this.afterListing = null;
    this.scrollTop = 0;
    this.scrollOwed = true;
    this.selected.clear();
    this.lastClickedName = "";
  }
}
