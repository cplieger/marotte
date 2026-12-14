// File browser: navigate, create/delete/rename, upload by dialog or drop. The picker modal is files-picker.ts.

import { $ } from "./dom.js";
import { swapViews } from "./view-swap.js";
import { onBus, onSSE, BUS_FILES_REVEAL, BUS_KEYS_ESCAPE } from "./bus.js";
import {
  activateTab,
  filesTabForRoute,
  filesTabIdFor,
  getActiveTabKind,
  openTab,
  renameTab,
  setFilesRoute,
  openFilesView,
  toggleFilesView,
} from "./tabs.js";
import { openFileInBackground } from "./editor-openers.js";
import { openChange, openFileOrPage } from "./navigate.js";
import { fileDownloadURL } from "./utils-url.js";
import { onGitStatusChange, statusForPath, statusUnder } from "./git-status-store.js";
import { describeStatus } from "./git-types.js";
import { confirm as confirmDialog } from "./confirm.js";
import { fileIcon, FILE_ICONS, ICON_RENAME_UI } from "./icons.js";
import { isPreviewablePage } from "./preview-page.js";
import { openWebPreview } from "./web-open.js";
import { iconEl } from "./icon-el.js";
import { startInlineRename } from "./inline-rename.js";
import { attachPathsToChat, attachTarget } from "./chat.js";
import { initBrowserDragDrop } from "./files-browser-drop.js";
import { closeFilesSearch, initFilesSearch, resetFilesSearch } from "./files-search.js";
import { screenUploads } from "./upload-policy.js";
import { openFileDialog } from "./file-dialog.js";
import * as toast from "./toast.js";
import {
  type FileEntry,
  baseName,
  formatSize,
  formatDate,
  joinPath,
  parentPath,
  FB_ROOT,
  normalizeDirPath,
  errorNotice,
  FB_NOTICE,
  sortEntries,
  initEditablePath,
  FB_ROW,
  FB_NO_ENTER_ATTR,
  FB_ENTER_ROWS,
  FB_NAME,
  FB_NAME_LINK,
  FB_CHECK,
  FB_META,
} from "./files-shared.js";
import { fetchDir, type DirResult, type FetchDirOpts } from "./files-fetch.js";
import { fileRowsSkeleton, paintPlaceholder } from "./skeleton.js";
import { skeletonTiming } from "./legacy-ui/skeleton.js";
import { setOnUploadComplete } from "./files-picker.js";
import {
  CREATE_FILE_ERROR,
  CREATE_FOLDER_ERROR,
  createFile,
  createFolder,
  renameFile,
  deleteFilesBatch,
  upload,
  downloadFiles,
} from "./actions/files.js";
import { bindLoadingState, registerCleanup } from "./actions/index.js";
import { el } from "@cplieger/reactive";
import { enhanceSelectAll } from "@cplieger/ui/checkbox";
import { join as joinKey } from "@cplieger/keyenc";
import { KEY_ATTR, reconcile } from "./reconcile.js";
import { replaceRoute } from "./router.js";
import { buildPath } from "./route-path.js";
import { FileBrowserState } from "./files-state.js";

type FbEntry =
  { kind: "parent" } | { kind: "entry"; entry: FileEntry } | { kind: "error"; message: string };

const PARENT_KEY = "__parent__";

/** One holder for every browser: a switch must abort the outgoing tab's read, or it paints into the incoming listing. */
const browserFetchHolder: FetchDirOpts = { controllerHolder: { current: null } };
registerCleanup(() => browserFetchHolder.controllerHolder.current?.abort());

/** Keyed by the tab's normalised ref, so one folder has one key however spelled. */
const browserStates = new Map<string, FileBrowserState>();

/** The ref of the files tab the shared DOM is bound to, or "" when none is. */
let boundRef = "";

/** A detached state when nothing is bound, so callers need no null check; nothing binds to or renders from it. */
function cur(): FileBrowserState {
  return browserStates.get(boundRef) ?? new FileBrowserState();
}

/** The one creation site, so a tab ref enters the path space through `normalizeDirPath`. */
function stateFor(ref: string): FileBrowserState {
  const existing = browserStates.get(ref);
  if (existing !== undefined) {
    return existing;
  }
  const created = new FileBrowserState(normalizeDirPath(ref));
  browserStates.set(ref, created);
  return created;
}

/** Bind the shared DOM to one files tab without loading; the same browser skips the repaint. */
export function bindFilesTab(ref: string): void {
  if (boundRef !== ref) {
    const left = browserStates.get(boundRef);
    if (left !== undefined) {
      left.afterListing = null;
    }
    const st = stateFor(ref);
    boundRef = ref;
    // The label follows the published route, which a typed path has not reached yet.
    if (!st.pendingOpen) {
      renameTab(filesTabIdFor(ref), filesRowName(st.currentPath));
    }
    updateNavButtons();
    // From cached entries, so the switch paints instantly and the fetch corrects it.
    renderList({ transition: false });
  }
  // Restored on the same-tab path too: a hidden box keeps no offset.
  restoreListScroll();
}

/** Put the shared scroller at the bound browser's offset. */
function restoreListScroll(): void {
  const wrap = $.fbList.parentElement;
  if (wrap !== null) {
    wrap.scrollTop = cur().scrollTop;
  }
}

/** A moved-to folder's first answer: the list lands at the offset the move reset. */
function settleListScroll(st: FileBrowserState): void {
  if (st.scrollOwed) {
    st.scrollOwed = false;
    restoreListScroll();
  }
}

/** A box with no layout reads 0, so nothing records while hidden. */
function trackListScroll(): void {
  const wrap = $.fbList.parentElement;
  wrap?.addEventListener(
    "scroll",
    () => {
      if (boundRef !== "" && !cur().scrollOwed && wrap.getClientRects().length > 0) {
        cur().scrollTop = wrap.scrollTop;
      }
    },
    { passive: true },
  );
}

/** Bind and load — what a files tab's activation means. The factory's `refresh`. */
export function showFilesTab(ref: string): void {
  bindFilesTab(ref);
  loadDir();
}

/** Drop a closed tab's state, unbinding when it was on screen. Its folder goes with it: a plain open starts at FB_ROOT. */
export function releaseFilesTab(ref: string): void {
  browserStates.delete(ref);
  if (boundRef !== ref) {
    return;
  }
  // Or its late answer acts for a tab that is gone: a route write, a heal's refetch.
  browserFetchHolder.controllerHolder.current?.abort();
  boundRef = "";
  resetFilesSearch();
  // Rows kept while hidden would replay their entry animation together.
  $.fbList.replaceChildren();
}

/** Point one files tab at an outside directory (normalised), by ref so either order with the activation is correct. */
export function pointFilesTab(ref: string, dir: string): void {
  const target = normalizeDirPath(dir);
  stateFor(ref).pointTo(target);
  publishRoute(ref, target);
  if (boundRef === ref) {
    updateNavButtons();
    loadWithTransition();
  }
}

/** Twin of tab-materialize.ts's `filesTabName`; this is the rename issued as the tab navigates. */
function filesRowName(dir: string): string {
  return dir === FB_ROOT ? "Files" : (dir.split("/").pop() ?? dir);
}

export function initFileBrowser(): void {
  $.filesBtn.addEventListener("click", () => {
    void toggleFilesView(FB_ROOT);
  });
  $.fbBack.addEventListener("click", goBack);
  $.fbForward.addEventListener("click", goForward);
  $.fbNewFile.addEventListener("click", () => {
    newFile();
    $.fbNewFile.closest<HTMLDetailsElement>(".fb-new-menu")?.removeAttribute("open");
  });
  $.fbNewFolder.addEventListener("click", () => {
    newFolder();
    $.fbNewFolder.closest<HTMLDetailsElement>(".fb-new-menu")?.removeAttribute("open");
  });
  $.fbRename.replaceChildren(iconEl(ICON_RENAME_UI));
  $.fbRename.addEventListener("click", renameSelected);
  $.fbDelete.addEventListener("click", deleteSelected);
  $.fbDownload.addEventListener("click", downloadSelected);
  $.fbUpload.addEventListener("click", uploadViaDialog);
  $.fbAddToChat.addEventListener("click", addSelectedToChat);
  initSelectAll();

  initPathInput();
  trackListScroll();
  initBrowserDragDrop({
    getCurrentPath: () => cur().currentPath,
    getEntryMap: () => cur().entryMap,
    reload: loadDir,
  });
  initFilesSearch({
    // "" when unbound, which the bar refuses; the detached FB_ROOT would search the mounts root.
    getSearchPath: () => (boundRef === "" ? "" : cur().currentPath),
    // Show, never toggle: a Ctrl-F from another tab must bring the browser forward.
    activateBrowser: () => {
      void openFilesView(FB_ROOT);
    },
    // Close first: `#fb-list` is hidden while the bar is open.
    openFolder: (path) => {
      closeFilesSearch();
      navigate(path);
    },
  });

  // Disabled while any exclusive file operation is in flight (e.g. rename + delete).
  const fileOps = [
    "files.upload",
    "files.create_file",
    "files.create_folder",
    "files.rename",
    "files.delete",
  ] as const;
  bindLoadingState(fileOps, $.fbUpload, { preserveDisabled: true });
  bindLoadingState(fileOps, $.fbNewFile, { preserveDisabled: true });
  bindLoadingState(fileOps, $.fbNewFolder, { preserveDisabled: true });
  bindLoadingState(["files.download"], $.fbDownload, { preserveDisabled: true });
  bindLoadingState(fileOps, $.fbRename, { preserveDisabled: true });
  bindLoadingState(fileOps, $.fbDelete, { preserveDisabled: true });

  // Gated on the active tab: every Escape reaches this listener.
  onBus(BUS_KEYS_ESCAPE, () => {
    if (getActiveTabKind() !== "files") {
      return;
    }
    if (cur().selected.size > 0) {
      cur().deselectAll();
      updateActionButtons();
      updateRowHighlights();
    }
  });

  document.addEventListener("keydown", (e: KeyboardEvent) => {
    if (
      e.defaultPrevented ||
      e.isComposing ||
      e.key.toLowerCase() !== "a" ||
      !(e.ctrlKey || e.metaKey) ||
      e.altKey ||
      e.shiftKey ||
      boundRef === "" ||
      getActiveTabKind() !== "files" ||
      $.fbList.classList.contains("hidden") ||
      !takesSelectAll(e.target)
    ) {
      return;
    }
    e.preventDefault();
    cur().selectAll();
    updateActionButtons();
    updateRowHighlights();
  });

  // F2 renames a single selected item; keyed on the tab, as find-dispatch.ts does. A focused chat
  // tab row takes F2 for its own rename and prevents the default.
  document.addEventListener("keydown", (e: KeyboardEvent) => {
    if (e.key !== "F2" || e.defaultPrevented) {
      return;
    }
    if (getActiveTabKind() !== "files") {
      return;
    }
    if (cur().selected.size !== 1) {
      return;
    }
    e.preventDefault();
    renameSelected();
  });

  onBus(BUS_FILES_REVEAL, ({ path }) => {
    revealFile(path);
  });

  // A hidden browser re-lists when shown (showFilesTab), so only the shown one answers a change.
  onSSE("files_changed", (_chat, { dirs }) => {
    if (boundRef === "" || getActiveTabKind() !== "files") {
      return;
    }
    const shown = normalizeDirPath(cur().currentPath);
    if (dirs.some((d) => normalizeDirPath(d) === shown)) {
      loadDir();
    }
  });

  // Bound, not active, so a backgrounded browser picks up an upload; unbound would paint the detached state.
  setOnUploadComplete(() => {
    if (boundRef !== "") {
      loadDir();
    }
  });
}

/** The header box selects every entry, or none; the library draws its checked, mixed or empty state. */
function initSelectAll(): void {
  // Registered before enhanceSelectAll, so every box already matches when its pass runs and no row fires `change`.
  $.fbSelectAll.addEventListener("change", () => {
    if ($.fbSelectAll.checked) {
      cur().selectAll();
    } else {
      cur().deselectAll();
    }
    updateActionButtons();
    updateRowHighlights();
  });
  syncSelectAll = enhanceSelectAll($.fbSelectAll, () =>
    $.fbList.querySelectorAll<HTMLInputElement>(`input.${FB_CHECK}`),
  );
}

/** `enhanceSelectAll`'s resync, for the repaints that set the row boxes themselves. */
let syncSelectAll = (): void => undefined;

/** Ctrl/Cmd+A belongs to the listing from the body or the browser's own controls, never from a field that edits text. */
function takesSelectAll(target: EventTarget | null): boolean {
  if (target === document.body) {
    return true;
  }
  if (!(target instanceof HTMLElement) || target.closest(".fb-page") === null) {
    return false;
  }
  if (
    target.isContentEditable ||
    target instanceof HTMLTextAreaElement ||
    target instanceof HTMLSelectElement
  ) {
    return false;
  }
  return (
    !(target instanceof HTMLInputElement) || ["checkbox", "radio", "button"].includes(target.type)
  );
}

/** The files route's door (route-apply.ts): re-point the browser a route would, else open one; its listing selects the file. */
function revealFile(path: string): void {
  const dir = normalizeDirPath(parentPath(path));
  const name = baseName(path);
  const { id, ref } = filesTabForRoute(dir);
  if (id === "") {
    // The tab's first activation lists `dir` into this state.
    const st = stateFor(dir);
    st.pendingSelect = name;
    void openTab({ kind: "files", ref: dir }).then((outcome) => {
      if (outcome !== "opened") {
        st.pendingSelect = "";
      }
    });
    return;
  }
  pointFilesTab(ref, dir);
  // After the move, which clears it.
  stateFor(ref).pendingSelect = name;
  void activateTab(id);
}

function initPathInput(): void {
  $.fbPath.setAttribute("aria-label", "File browser path");
  initEditablePath($.fbPath, {
    onNavigate: navigateTyped,
    getCurrentPath: () => cur().currentPath,
  });
}

let gitWatched = false;

/** Starts on the first listing, not at boot: the store scans every worktree for its first subscriber. */
function watchGitStatus(): void {
  if (gitWatched) {
    return;
  }
  gitWatched = true;
  registerCleanup(onGitStatusChange(repaintRows));
}

function loadDir(): void {
  watchGitStatus();
  const path = cur().currentPath;
  // A move or a Retry clears the error in state only; its notice would otherwise stay up, and block the placeholder,
  // until the next answer lands.
  if (cur().listError === "" && $.fbList.querySelector(`.${FB_NOTICE}`) !== null) {
    renderList({ transition: false });
  }
  // Only with nothing of this directory on screen and no answer yet, or a refetch would clear rows in use. The ".." row
  // is not this directory's, so the placeholder goes beside it.
  const skeleton =
    cur().entries.length === 0 && !cur().answered
      ? skeletonTiming(() =>
          paintPlaceholder($.fbList, fileRowsSkeleton, {
            content: `[${KEY_ATTR}]:not([${KEY_ATTR}="${PARENT_KEY}"])`,
            mount: "append",
          }),
        )
      : null;
  void fetchDir(path, browserFetchHolder).then((d) => {
    // Read before the cancel: the placeholder counts as content on screen.
    const onScreen = $.fbList.childElementCount > 0;
    skeleton?.cancel();
    // The first populate skips the fade: a list fade would cancel the still-running view-open fade.
    settle(path, d, onScreen);
  });
}

/** `path`'s answer, painted into the bound browser: any move or rebind loads again, which aborts this request. */
function settle(path: string, d: DirResult, transition: boolean): void {
  const st = cur();
  switch (d.kind) {
    case "stale":
      return;
    case "not-dir":
      st.pendingSelect = "";
      settleOnParent(path, st.pendingOpen);
      return;
    case "error":
      // Heal an unreachable origin to the mounts listing once.
      if (st.pendingRestore && path !== FB_ROOT) {
        st.pendingRestore = false;
        st.reset();
        setFilesRoute(boundRef, FB_ROOT);
        updateNavButtons();
        loadDir();
        return;
      }
      publishPending(path);
      st.pendingSelect = "";
      st.afterListing = null;
      st.entries = [];
      st.answered = false;
      st.entryMap.clear();
      st.dirWritable = false;
      st.listError = d.message;
      updateWriteButtons();
      renderList({ transition });
      settleListScroll(st);
      return;
    case "ok": {
      publishPending(path);
      st.pendingRestore = false;
      applyListing(d.files, d.writable);
      const reveal = st.entryMap.has(st.pendingSelect) ? st.pendingSelect : "";
      st.pendingSelect = "";
      if (reveal !== "") {
        st.deselectAll();
        st.selectEntry(reveal);
      }
      renderList({ transition });
      settleListScroll(st);
      if (reveal !== "") {
        focusRow(reveal);
      }
      const after = st.afterListing;
      st.afterListing = null;
      after?.();
      return;
    }
  }
}

function focusRow(name: string): void {
  const row = [...$.fbList.children].find((r) => (r as HTMLElement).dataset["name"] === name);
  row?.scrollIntoView({ block: "nearest" });
  row?.querySelector<HTMLElement>(`.${FB_CHECK}`)?.focus({ preventScroll: true });
}

function publishPending(path: string): void {
  if (cur().pendingOpen) {
    cur().pendingOpen = false;
    publishRoute(boundRef, path);
  }
}

function applyListing(files: FileEntry[], writable: boolean): void {
  cur().entries = files;
  cur().answered = true;
  cur().listError = "";
  cur().entryMap.clear();
  for (const e of files) {
    cur().entryMap.set(e.name, e);
  }
  cur().keepListed();
  cur().dirWritable = writable;
}

/**
 * `file` named a file: its folder takes its place in the trail and the route. Only the path field `open`s it;
 * every other door (a deep link, the boot restore) lands on the folder alone, since an unasked editor tab is a surprise.
 */
function settleOnParent(file: string, open: boolean): void {
  const dir = parentPath(file);
  cur().replaceCurrent(dir);
  // A deep link put the file in the address bar; its entry becomes the folder's rather than gaining one.
  if (location.pathname === buildPath({ kind: "files", path: file })) {
    replaceRoute({ kind: "files", path: dir });
  }
  publishRoute(boundRef, dir);
  updateNavButtons();
  if (open) {
    openFileOrPage(file);
  }
  loadDir();
}

/** The row's route, not `pushRoute`: the projection is the one URL writer. */
function publishRoute(ref: string, path: string): void {
  setFilesRoute(ref, path);
  renameTab(filesTabIdFor(ref), filesRowName(path));
}

/**
 * Every reader move ends here: the one place a reader's move retires `pendingRestore`, and where a shown error clears
 * even when the path is unchanged. `pointFilesTab` and `settleOnParent` bypass it.
 */
function readerMove(): void {
  cur().pendingRestore = false;
  cur().listError = "";
  updateNavButtons();
  loadWithTransition();
}

function publishDir(path: string): void {
  publishRoute(boundRef, path);
  readerMove();
}

function navigate(path: string): void {
  cur().navigate(path);
  publishDir(path);
}

/**
 * The path field's move publishes once the answer says what the path is, so a typed file never reaches the route.
 * An unchanged path reloads.
 */
function navigateTyped(path: string): void {
  if (cur().navigate(path)) {
    cur().pendingOpen = true;
  }
  readerMove();
}

function goBack(): void {
  if (!cur().goBack()) {
    return;
  }
  publishDir(cur().currentPath);
}

function goForward(): void {
  if (!cur().goForward()) {
    return;
  }
  publishDir(cur().currentPath);
}

/** The same path, so no move clears the error; clearing it here takes the notice down before the answer. */
function retryListing(): void {
  cur().listError = "";
  loadDir();
}

function loadWithTransition(): void {
  // Only starts the fetch; renderList fades the list when it lands. swapViews still cancels a previous transition.
  swapViews(() => {
    loadDir();
  });
}

function updateNavButtons(): void {
  $.fbBack.disabled = cur().historyIdx <= 0;
  $.fbForward.disabled = cur().historyIdx >= cur().history.length - 1;
  $.fbPath.value = cur().currentPath;
  $.fbPath.readOnly = true;
  updateToolbarContext();
}

function updateActionButtons(): void {
  const count = cur().selected.size;
  const single = count === 1;
  const any = count > 0;
  $.fbDownload.disabled = !any;
  $.fbRename.disabled = !single || !cur().dirWritable;
  $.fbDelete.disabled = !any || !cur().dirWritable;
  $.fbAddToChat.disabled = !any;
  updateWriteButtons();
}

/** Mobile toolbar priority: navigation while browsing, selection actions with a selection. */
function updateToolbarContext(): void {
  $.fbBack
    .closest<HTMLElement>(".view-toolbar-inner")
    ?.classList.toggle("has-selection", cur().selected.size > 0);
}

function updateWriteButtons(): void {
  $.fbNewFile.disabled = !cur().dirWritable;
  $.fbNewFolder.disabled = !cur().dirWritable;
  $.fbUpload.disabled = !cur().dirWritable;
  $.fbNewFile
    .closest<HTMLDetailsElement>(".fb-new-menu")
    ?.toggleAttribute("data-unavailable", !cur().dirWritable);
  updateToolbarContext();
}

function renderList(opts: { transition?: boolean } = {}): void {
  updateNavButtons();

  const swap = (): HTMLElement => {
    const sorted = sortEntries(cur().entries);
    cur().sortedNames = sorted.map((e) => e.name);

    const items: FbEntry[] = [];
    const listError = cur().listError;
    if (listError !== "") {
      // A notice is not a list item, so the list role goes with the rows.
      $.fbList.removeAttribute("role");
      items.push({ kind: "error", message: listError });
    } else {
      $.fbList.setAttribute("role", "list");
      if (cur().currentPath !== FB_ROOT) {
        items.push({ kind: "parent" });
      }
      for (const entry of sorted) {
        items.push({ kind: "entry", entry });
      }
    }

    // Decided when a row mounts, by its rank among the rows this pass mounts: a CSS
    // `:nth-child` cap would re-evaluate when a row above shifts a settled row across the
    // boundary, and that row would animate in again. The rank is computed here, front to
    // back, because reconcile mounts back to front.
    const present = new Set<string | null>();
    for (const row of $.fbList.children) {
      present.add(row.getAttribute(KEY_ATTR));
    }
    const mountRank = new Map<FbEntry, number>();
    for (const e of items) {
      if (!present.has(fbEntryKey(e))) {
        mountRank.set(e, mountRank.size);
      }
    }
    reconcile($.fbList, items, {
      key: fbEntryKey,
      mount: (e: FbEntry) => {
        const row = mountFbEntry(e);
        if ((mountRank.get(e) ?? 0) >= FB_ENTER_ROWS) {
          row.setAttribute(FB_NO_ENTER_ATTR, "");
        }
        return row;
      },
      update: (row: HTMLElement, e: FbEntry) => {
        if (e.kind !== "entry") {
          return;
        }
        // Metadata can change on refetch; selection is updateRowHighlights()'s.
        const meta = row.querySelector(`.${FB_META}`);
        if (meta !== null) {
          const parts: string[] = [];
          if (!e.entry.isDir) {
            parts.push(formatSize(e.entry.size));
          }
          parts.push(formatDate(e.entry.modTime));
          parts.push(e.entry.mode);
          meta.textContent = parts.join("   ·   ");
        }
      },
    });

    updateActionButtons();
    updateRowHighlights();
    return $.fbList;
  };

  // transition: false for in-place re-renders.
  if (opts.transition === false) {
    swap();
  } else {
    swapViews(swap);
  }
}

/** Keyed by path and message, so a reload that fails the same way keeps its node and any other failure remounts. */
function fbEntryKey(e: FbEntry): string {
  switch (e.kind) {
    case "parent":
      return PARENT_KEY;
    case "entry":
      return `entry:${e.entry.name}`;
    case "error":
      return joinKey("error", cur().currentPath, e.message);
  }
}

function mountFbEntry(e: FbEntry): HTMLElement {
  switch (e.kind) {
    case "parent":
      return parentRow();
    case "entry":
      return entryRow(e.entry);
    case "error":
      return errorNotice(e.message, cur().currentPath, retryListing, () => {
        navigate(FB_ROOT);
      });
  }
}

/** Middle-click opens in the background; no engine emits `click` for it. The `mousedown` companion cancels autoscroll. */
function wireBackgroundOpen(row: HTMLElement, open: () => void): void {
  row.addEventListener("auxclick", (e: MouseEvent) => {
    if (e.button !== 1) {
      return;
    }
    if ((e.target as HTMLElement).closest(`.${FB_CHECK}, .fb-git-letter`) !== null) {
      return;
    }
    e.preventDefault();
    open();
  });
  row.addEventListener("mousedown", (e: MouseEvent) => {
    if (e.button === 1) {
      e.preventDefault();
    }
  });
}

function parentRow(): HTMLDivElement {
  const checkSpan = el("span", { className: FB_CHECK });

  const icon = el("span", { className: "fb-icon" }, iconEl(FILE_ICONS["folder"] ?? ""));

  const nameSpan = el("span", { className: `${FB_NAME} ${FB_NAME_LINK}` }, "..");
  nameSpan.addEventListener("click", () => {
    navigate(parentPath(cur().currentPath));
  });

  const metaSpan = el("span", { className: FB_META });

  const row = el(
    "div",
    { className: FB_ROW, role: "listitem" },
    checkSpan,
    icon,
    nameSpan,
    metaSpan,
  ) as HTMLDivElement;
  // The same pair on "..", without checkbox or badge.
  wireBackgroundOpen(row, () => {
    void openTab({
      kind: "files",
      ref: parentPath(cur().currentPath),
      activate: false,
    });
  });
  return row;
}

/** A file's own status, or a directory's worst beneath it, in the existing `git-st-<letter>` colours. */
function statusBadge(absPath: string, isDir: boolean): HTMLElement | null {
  const letter = isDir ? statusUnder(absPath) : statusForPath(absPath);
  if (letter === "") {
    return null;
  }
  const label = describeStatus(letter);
  const badge = el("span", {
    className: `fb-git-letter git-st-${letter.toLowerCase()}`,
    "data-tooltip": isDir ? `Contains changes: ${label}` : label,
    "aria-label": isDir ? `Contains changes: ${label}` : `Git status: ${label}`,
  });
  badge.textContent = letter;
  if (!isDir) {
    badge.classList.add("fb-git-clickable");
    badge.setAttribute("role", "button");
    badge.addEventListener("click", (e: MouseEvent) => {
      e.stopPropagation();
      openChange(absPath);
    });
  }
  return badge;
}

function entryRow(entry: FileEntry): HTMLDivElement {
  const check = el("input", {
    type: "checkbox",
    className: FB_CHECK,
    checked: cur().selected.has(entry.name),
    "aria-label": `Select ${entry.name}`,
  }) as HTMLInputElement;
  check.addEventListener("change", () => {
    if (check.checked) {
      cur().selectEntry(entry.name);
    } else {
      cur().deselectEntry(entry.name);
    }
    updateActionButtons();
    updateRowHighlights();
  });

  const icon = el("span", { className: "fb-icon" }, iconEl(fileIcon(entry.name, entry.isDir)));

  const name = el("span", { className: `${FB_NAME} ${FB_NAME_LINK}` }, entry.name);
  name.addEventListener("click", (e: MouseEvent) => {
    if (e.shiftKey || e.ctrlKey || e.metaKey) {
      pickRow(entry.name, e);
      return;
    }
    if (entry.isDir) {
      navigate(joinPath(cur().currentPath, entry.name));
    } else {
      openFileOrPage(joinPath(cur().currentPath, entry.name));
    }
  });

  const parts: string[] = [];
  if (!entry.isDir) {
    parts.push(formatSize(entry.size));
  }
  parts.push(formatDate(entry.modTime));
  parts.push(entry.mode);
  const meta = el("span", { className: FB_META }, parts.join("   ·   "));

  const abs = joinPath(cur().currentPath, entry.name);
  const badge = statusBadge(abs, entry.isDir);

  const row = el(
    "div",
    {
      className: FB_ROW,
      role: "listitem",
      "data-name": entry.name,
      "data-is-dir": String(entry.isDir),
      "data-path": abs,
    },
    check,
    icon,
    name,
    ...(badge !== null ? [badge] : []),
    meta,
  ) as HTMLDivElement;

  wireRowSelect(row, check, entry);
  wireBackgroundOpen(row, () => {
    if (entry.isDir) {
      void openTab({ kind: "files", ref: normalizeDirPath(abs), activate: false });
    } else if (isPreviewablePage(abs)) {
      openWebPreview(abs, { activate: false });
    } else {
      openFileInBackground(abs);
    }
  });

  return row;
}

function pickRow(name: string, e: MouseEvent): void {
  if (e.shiftKey) {
    cur().extendTo(name);
  } else {
    cur().toggleEntry(name);
  }
  updateActionButtons();
  updateRowHighlights();
}

/**
 * A press on the row beside its name picks it, and a shifted press on its box extends; the name's own presses are
 * its listener's, and a plain one on the box toggles through its `change`.
 */
function wireRowSelect(row: HTMLElement, check: HTMLInputElement, entry: FileEntry): void {
  row.addEventListener("click", (e: MouseEvent) => {
    const t = e.target as Element;
    // The name covers a rename's field and its pending label too.
    if (t.closest(`.${FB_NAME}, .fb-name-edit`) !== null || (t === check && !e.shiftKey)) {
      return;
    }
    // The box's native toggle is not cancelled: a cancelled activation restores its old state after this repaint.
    pickRow(entry.name, e);
  });
  // Shift's press would otherwise select the page's text up to the last one.
  row.addEventListener("mousedown", (e: MouseEvent) => {
    if (e.shiftKey && (e.target as Element).closest(".fb-name-edit") === null) {
      e.preventDefault();
    }
  });
}

/** In place: the poll must not blow away selection or scroll. */
function repaintRows(): void {
  for (const row of $.fbList.querySelectorAll<HTMLElement>(`.${FB_ROW}[data-path]`)) {
    const abs = row.dataset["path"] ?? "";
    const isDir = row.dataset["isDir"] === "true";
    row.querySelector(".fb-git-letter")?.remove();
    const badge = statusBadge(abs, isDir);
    if (badge !== null) {
      row.insertBefore(badge, row.querySelector(`.${FB_META}`));
    }
  }
}

/** @internal Test seam: the poll's repaint callback, without the poll. */
// deadset:ignore DS1102 -- test seam: repaints the rendered file rows from the current git-status projection
export function _repaintRowsForTest(): void {
  repaintRows();
}

function updateRowHighlights(): void {
  for (const row of [...$.fbList.children]) {
    const node = row as HTMLDivElement;
    const name = node.dataset["name"];
    if (name === undefined) {
      continue;
    }
    node.classList.toggle("fb-row-selected", cur().selected.has(name));
    const check = node.querySelector<HTMLInputElement>(`.${FB_CHECK}`);
    if (check !== null) {
      check.checked = cur().selected.has(name);
    }
  }
  updateSelectCount();
}

/** The header's count and box, over the listing's entries (".." is not one). */
function updateSelectCount(): void {
  const total = cur().sortedNames.length;
  const n = cur().selected.size;
  $.fbSelectCount.textContent =
    n > 0
      ? `${String(n)} of ${String(total)} selected`
      : `${String(total)} ${total === 1 ? "item" : "items"}`;
  $.fbSelectAll.disabled = total === 0;
  $.fbSelectAll.setAttribute(
    "aria-label",
    `Select all ${String(total)} ${total === 1 ? "item" : "items"}`,
  );
  syncSelectAll();
}

function newFile(): void {
  createEntry("touch", "new file");
}
function newFolder(): void {
  createEntry("mkdir", "new folder");
}

/** `base`, or `base 2`, `base 3` and so on: the first name the listing does not hold. */
function freeName(base: string): string {
  if (!cur().entryMap.has(base)) {
    return base;
  }
  for (let n = 2; ; n++) {
    const name = `${base} ${String(n)}`;
    if (!cur().entryMap.has(name)) {
      return name;
    }
  }
}

/** Creates tried before giving up: each "taken" means another writer took the name since the
 *  listing, which the reload before the next try shows. */
const CREATE_TRIES = 3;

function createEntry(action: "touch" | "mkdir", base: string): void {
  const actionFn = action === "mkdir" ? createFolder : createFile;
  const st = cur();
  const dir = st.currentPath;
  const attempt = (triesLeft: number): void => {
    const name = freeName(base);
    void actionFn.dispatch(
      { dir, name },
      {
        onSuccess: (outcome) => {
          // A browser now showing another folder, or another browser, holds no row and no free name of dir's.
          if (cur() !== st || st.currentPath !== dir) {
            return;
          }
          st.afterListing = () => {
            if (outcome === "created") {
              startRowRename(name);
            } else if (triesLeft > 1) {
              attempt(triesLeft - 1);
            } else {
              const label = action === "mkdir" ? CREATE_FOLDER_ERROR : CREATE_FILE_ERROR;
              toast.error(`${label}: ${name} already exists`);
            }
          };
          loadDir();
        },
        // A failure can still have created the entry (a retry finding its first attempt running).
        onError: () => {
          if (cur() === st && st.currentPath === dir) {
            loadDir();
          }
        },
      },
    );
  };
  attempt(CREATE_TRIES);
}

function addSelectedToChat(): void {
  if (cur().selected.size === 0) {
    return;
  }
  // Directories attach as plain paths too. Detached.
  void attachPathsToChat([...cur().selected].map((name) => joinPath(cur().currentPath, name)));
}

function renameSelected(): void {
  if (cur().selected.size !== 1) {
    return;
  }
  startRowRename([...cur().selected][0]!); // eslint-disable-line @typescript-eslint/no-non-null-assertion
}

function startRowRename(targetName: string): void {
  const row = [...$.fbList.children].find(
    (child) => (child as HTMLDivElement).dataset["name"] === targetName,
  ) as HTMLDivElement | undefined;
  // An inert row has a rename in flight (commit marks it); a second input would take the pending label as its original.
  if (row === undefined || row.inert) {
    return;
  }

  const nameEl = row.querySelector(`.${FB_NAME}`)!; // eslint-disable-line @typescript-eslint/no-non-null-assertion
  const original = nameEl.textContent ?? ""; // eslint-disable-line @typescript-eslint/no-unnecessary-condition

  startInlineRename({
    target: nameEl,
    original,
    className: "fb-name-edit",
    // The row's own name element goes back only under its own name: its click handler opens that name.
    restore: (field) => {
      field.replaceWith(nameEl);
    },
    commit: (newName, field) => {
      const pending = el("span", { className: FB_NAME }, newName);
      field.replaceWith(pending);
      // Until the reload rebuilds it, every handler on the row still names the original.
      row.inert = true;

      void renameFile.dispatch(
        { dir: cur().currentPath, original, newName },
        {
          onSuccess: () => {
            // Reload to rebuild rows with handlers and the post-rename sort.
            cur().deselectAll();
            updateActionButtons();
            loadDir();
          },
          onError: () => {
            row.inert = false;
            pending.replaceWith(nameEl);
          },
        },
      );
    },
  });
}

function deleteSelected(): void {
  if (cur().selected.size === 0) {
    return;
  }
  const names = [...cur().selected];
  const label = names.length === 1 ? names[0]! : `${String(names.length)} items`; // eslint-disable-line @typescript-eslint/no-non-null-assertion
  const st = cur();
  const capturedDir = st.currentPath;
  const move = st.moves;
  void (async () => {
    const ok = await confirmDialog({
      title: `Delete ${label}?`,
      body: "This cannot be undone.",
      confirmLabel: "Delete",
      variant: "destructive",
    });
    if (!ok) {
      return;
    }
    void deleteFilesBatch.dispatch(
      { dir: capturedDir, names, listEl: $.fbList },
      {
        onSuccess: () => {
          // A long batch can end after a move, even one back here, whose own selection is not this delete's.
          if (cur() === st && st.moves === move) {
            st.deselectAll();
            updateActionButtons();
          }
          setTimeout(loadDir, 200);
        },
        onError: () => {
          loadDir();
        },
      },
    );
  })();
}

function downloadSelected(): void {
  if (cur().selected.size === 0) {
    return;
  }
  const names = [...cur().selected];
  // Single file: the GET endpoint. The anchor click is idempotent, so no double-click guard.
  const singleName = names.length === 1 ? names[0] : undefined;
  if (singleName !== undefined && cur().entryMap.get(singleName)?.isDir !== true) {
    // Safe only because the server answers `Content-Disposition: attachment`: a navigated `.svg` is script-capable.
    const a = el("a", {
      href: fileDownloadURL(joinPath(cur().currentPath, singleName)),
      download: singleName,
      rel: "noopener",
    });
    document.body.appendChild(a);
    a.click();
    a.remove();
    return;
  }
  const paths = names.map((n) => joinPath(cur().currentPath, n));
  void downloadFiles.dispatch({ paths });
}

function uploadViaDialog(): void {
  openFileDialog($.fbUpload, (files) => {
    // Screened: the OS picker hides the limit, and multi-select reaches the total cap without a large file.
    const screened = screenUploads(files);
    if (screened.skipped !== "") {
      toast.error(screened.skipped);
    }
    if (screened.files === null) {
      return;
    }
    const target = attachTarget();
    void upload.dispatch(
      { files: screened.files, targetDir: cur().currentPath },
      {
        onSuccess: (paths) => {
          loadDir();
          // Detached.
          void attachPathsToChat(paths, target);
        },
      },
    );
  });
}
