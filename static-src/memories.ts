// kiro-cli's own store: the list is refetched after every mutation, and addressed by id since titles repeat.

import { el } from "@cplieger/reactive";
import { join as joinKey } from "@cplieger/keyenc";
import { apiGetTypedOrError } from "./api-client.js";
import { asObject, decodeArray, optStr, reqNum, reqStr } from "./wire/validators.gen.js";
import { KEY_ATTR, reconcile } from "./reconcile.js";
import { entryDetail, entryList, entryRow } from "./entry-row.js";
import { iconEl } from "./icon-el.js";
import { ICON_EDIT, ICON_TRASH } from "./icons.js";
import { confirm as confirmDialog } from "./confirm.js";
import {
  deleteMemory,
  downloadMemoryExport,
  importMemories,
  previewMemoryImport,
  setMemorySync,
  updateMemory,
} from "./actions/memory.js";
import type { MemoryEdit } from "./actions/memory.js";
import { forceReflow } from "./dom.js";
import { onSSE } from "./bus.js";
import { engineRead, type EngineRead } from "./engine-read.js";
import { createModal } from "./legacy-ui/modal.js";
import { announce } from "./legacy-ui/announce.js";
import { makeCopyButton } from "./code-blocks.js";
import { openFileDialog } from "./file-dialog.js";
import * as toast from "./toast.js";
import { isSegment, seg } from "./path-segment.js";
import { holdFields, recheckUnsaved } from "./unsaved.js";

interface MemoryRecord {
  readonly id: string;
  readonly memoryType: string;
  readonly title: string;
  readonly summary: string;
  readonly content: string | undefined;
  readonly updatedMs: number | undefined;
  readonly scope: string;
  /** The cloud has not taken it yet (KAS's cloud_state `pending` on a synced store). */
  readonly cloudPending: boolean;
}

/** GET /api/memory/sync: KAS's sync state and the cloudMemory choice. */
interface MemorySync {
  readonly state: string;
  readonly reason: string;
  readonly pending: number;
  readonly account: boolean;
  /** The layer's name when a lock fixes the choice, "" otherwise. */
  readonly lockedBy: string;
}

interface MemoryList {
  readonly memories: MemoryRecord[];
  readonly cap: number;
}

type LoadState =
  | { readonly kind: "loading" }
  | { readonly kind: "ready" }
  | { readonly kind: "not_enabled"; readonly message: string }
  | { readonly kind: "failed" };

interface ImportLine {
  readonly line: number;
  readonly reason: string;
  readonly detail: string;
}

/** POST /api/memory/import's answer: counts for what landed or was already there, per line for what did not. */
interface ImportReport {
  readonly added: number;
  readonly duplicates: number;
  readonly skipped: ImportLine[];
  readonly failed: ImportLine[];
}

/** One line a preview would add or finds already saved; memoryType is "" on a duplicate. */
interface ImportPlanItem {
  readonly line: number;
  readonly title: string;
  readonly memoryType: string;
  readonly scope: string;
}

/** POST /api/memory/import-preview's answer: what importing the same text would do, per line, with nothing applied. */
interface ImportPlan {
  readonly added: ImportPlanItem[];
  readonly duplicates: ImportPlanItem[];
  readonly skipped: ImportLine[];
  readonly failed: ImportLine[];
}

/** How many memories exist and how many the filter shows, for the page's note. */
interface MemoryCounts {
  total: number;
  shown: number;
}

const UNSCOPED = "Unscoped";

/** KAS sends epoch seconds, epoch milliseconds or an ISO string depending on the field; anything else is no time. */
function timeMs(v: unknown): number | undefined {
  if (typeof v === "number" && Number.isFinite(v) && v > 0) {
    return v < 1e12 ? v * 1000 : v;
  }
  if (typeof v === "string") {
    const ms = Date.parse(v);
    return Number.isNaN(ms) ? undefined : ms;
  }
  return undefined;
}

function decodeRecord(v: unknown): MemoryRecord {
  const o = asObject(v);
  const scopes = Array.isArray(o["scopes"])
    ? (o["scopes"] as unknown[]).filter((s): s is string => typeof s === "string" && s !== "")
    : [];
  return {
    id: reqStr(o, "id"),
    memoryType: optStr(o, "memory_type") ?? "",
    title: optStr(o, "title") ?? "",
    summary: optStr(o, "summary") ?? "",
    content: optStr(o, "content"),
    updatedMs: timeMs(o["updated_at"]) ?? timeMs(o["created_at"]),
    scope: scopes[0] ?? UNSCOPED,
    cloudPending: o["cloud_state"] === "pending",
  };
}

function decodeMemorySync(v: unknown): MemorySync {
  const o = asObject(v);
  const status = asObject(o["status"]);
  const choice = asObject(o["choice"]);
  const lock = choice["lock"] === undefined ? undefined : asObject(choice["lock"]);
  return {
    state: reqStr(status, "state"),
    reason: optStr(status, "reason") ?? "",
    pending: typeof status["pending"] === "number" ? status["pending"] : 0,
    account: choice["account"] === true,
    lockedBy: lock === undefined ? "" : (optStr(lock, "name") ?? optStr(lock, "layer") ?? ""),
  };
}

/** The status line's words per state and reason, total over what the server decodes. */
const SYNC_WORDS: ReadonlyMap<string, string> = new Map([
  ["notStarted", "starting"],
  ["resolving", "starting"],
  ["off", "off"],
  ["unavailable/notSignedIn", "sign in to Kiro to sync"],
  ["unavailable/teamKey", "not available when kiro-cli runs on an API key"],
  ["unavailable/notEntitled", "not available for this account"],
  ["unavailable/identityUnknown", "waiting to confirm the account"],
  ["suspended/forbidden", "paused: the cloud refused this account"],
  ["suspended/backendSignal", "paused by the service"],
  ["syncing", "syncing"],
  ["synced", "synced"],
  ["failed/sync", "failed"],
  ["failed/storage", "failed: the local store could not be read"],
]);

function syncWords(s: MemorySync): string {
  const words =
    SYNC_WORDS.get(s.reason === "" ? s.state : `${s.state}/${s.reason}`) ?? "state unknown";
  const waiting = (s.state === "synced" || s.state === "failed") && s.pending > 0;
  return waiting ? `${words}, ${String(s.pending)} not uploaded yet` : words;
}

function decodeImportPrompt(v: unknown): string {
  return reqStr(asObject(v), "prompt");
}

function decodeImportLine(v: unknown): ImportLine {
  const o = asObject(v);
  return {
    line: reqNum(o, "line"),
    reason: reqStr(o, "reason"),
    detail: optStr(o, "detail") ?? "",
  };
}

function decodeImportReport(v: unknown): ImportReport {
  const o = asObject(v);
  return {
    added: reqNum(o, "added"),
    duplicates: reqNum(o, "duplicates"),
    skipped: decodeArray(o["skipped"], decodeImportLine),
    failed: decodeArray(o["failed"], decodeImportLine),
  };
}

function decodePlanItem(v: unknown): ImportPlanItem {
  const o = asObject(v);
  return {
    line: reqNum(o, "line"),
    title: reqStr(o, "title"),
    memoryType: optStr(o, "memoryType") ?? "",
    scope: reqStr(o, "scope"),
  };
}

function decodeImportPlan(v: unknown): ImportPlan {
  const o = asObject(v);
  return {
    added: decodeArray(o["added"], decodePlanItem),
    duplicates: decodeArray(o["duplicates"], decodePlanItem),
    skipped: decodeArray(o["skipped"], decodeImportLine),
    failed: decodeArray(o["failed"], decodeImportLine),
  };
}

/**
 * kiro-cli 3.9.0's TUI words for each reason its import sends. Only validation keeps KAS's detail, as the
 * TUI shows it; a reason added later shows KAS's detail, or the reason itself when there is none.
 */
const IMPORT_REASON_WORDS: ReadonlyMap<string, string> = new Map([
  ["duplicate_in_file", "repeated an earlier line"],
  ["quota", "not added, your memory is full"],
  ["secret_blocked", "looks like it contains a secret"],
  ["parse_error", "couldn't be read: not valid JSON"],
  ["unsupported_scope", "scope isn't Global or repo:…"],
  ["needs_repo_path", "project memory needs a repo: scope"],
]);

function importReasonText(l: ImportLine): string {
  if (l.reason === "validation") {
    return l.detail === "" ? "couldn't be read" : `couldn't be read: ${l.detail}`;
  }
  return IMPORT_REASON_WORDS.get(l.reason) ?? (l.detail === "" ? l.reason : l.detail);
}

function decodeMemoryList(v: unknown): MemoryList {
  const o = asObject(v);
  return { memories: decodeArray(o["memories"], decodeRecord), cap: reqNum(o, "cap") };
}

function decodeMemoryOne(v: unknown): MemoryRecord {
  return decodeRecord(asObject(v)["memory"]);
}

let memories: MemoryRecord[] = [];
let cap = 1000;
let state: LoadState = { kind: "loading" };
let filterText = "";
let container: HTMLElement | null = null;
/** Pruned to the ids the last list still holds. */
const selected = new Set<string>();
let openID: string | null = null;
let editing = false;
/** A change landed while the editor was open, so Cancel re-reads the body the editor still caches. */
let editStale = false;
/** Editing waits for `ready`, so a failed fetch never opens an editor over an empty body. */
type Detail =
  | { readonly kind: "loading" }
  | { readonly kind: "failed" }
  | { readonly kind: "ready"; readonly content: string };
const details = new Map<string, Detail>();
let onCounts: ((c: MemoryCounts) => void) | null = null;
/** Bumped per fetch, so a stale answer cannot overwrite a newer one. */
let generation = 0;
let wired = false;
let cloud: MemorySync | "loading" | "failed" = "loading";
let listRead: EngineRead | null = null;
let cloudRead: EngineRead | null = null;
let cloudGeneration = 0;

export function setMemoryCountsListener(fn: (c: MemoryCounts) => void): void {
  onCounts = fn;
}

function haystack(m: MemoryRecord): string {
  return [m.title, m.summary, m.memoryType, m.scope].join("\n").toLowerCase();
}

function visible(): MemoryRecord[] {
  return filterText === "" ? memories : memories.filter((m) => haystack(m).includes(filterText));
}

/** Render into the panel. An unchanged filter (a tab switch or refresh) refetches; a filter change only repaints. */
export function renderMemoriesPanel(panel: HTMLElement, filter = ""): void {
  container = panel;
  if (!wired) {
    wired = true;
    onSSE("memories_changed", onMemoriesChanged);
    listRead = engineRead(() => {
      void refresh();
    }, isShowing);
    cloudRead = engineRead(() => {
      void refreshCloud();
    }, isShowing);
    onSSE("memory_sync_changed", () => {
      if (isShowing()) {
        void refreshCloud();
      }
    });
  }
  const next = filter.trim().toLowerCase();
  const filterMoved = next !== filterText;
  filterText = next;
  paint();
  if (!filterMoved || state.kind === "loading") {
    void refresh();
    void refreshCloud();
  }
}

async function refreshCloud(): Promise<void> {
  const gen = ++cloudGeneration;
  const settle = cloudRead?.begin();
  const res = await apiGetTypedOrError("/api/memory/sync", decodeMemorySync);
  if (gen !== cloudGeneration) {
    return;
  }
  cloud = res.ok && res.data !== null ? res.data : "failed";
  syncHead();
  settle?.(cloud !== "failed");
}

function isShowing(): boolean {
  return container?.isConnected === true && !container.classList.contains("hidden");
}

/** A write kiro-cli applied, late or from another device. An open editor keeps its body, so typing is not lost. */
function onMemoriesChanged(): void {
  if (!isShowing()) {
    return;
  }
  if (editing) {
    editStale = true;
  } else {
    details.clear();
    if (openID !== null) {
      void loadContent(openID);
    }
  }
  void refresh();
}

async function refresh(): Promise<void> {
  const gen = ++generation;
  const settle = listRead?.begin();
  const res = await apiGetTypedOrError("/api/memory", decodeMemoryList);
  if (gen !== generation) {
    return;
  }
  if (res.ok && res.data !== null) {
    memories = res.data.memories;
    cap = res.data.cap;
    state = { kind: "ready" };
    const ids = new Set(memories.map((m) => m.id));
    for (const id of [...selected]) {
      if (!ids.has(id)) {
        selected.delete(id);
      }
    }
    if (openID !== null && !ids.has(openID)) {
      openID = null;
      editing = false;
    }
  } else if (res.status === 409) {
    state = { kind: "not_enabled", message: notEnabledText(res.body, res.error) };
  } else {
    state = { kind: "failed" };
  }
  paint();
  settle?.(state.kind !== "failed");
}

function notEnabledText(body: unknown, error: string): string {
  const o = typeof body === "object" && body !== null ? (body as Record<string, unknown>) : {};
  return o["code"] === "not_enabled" && error !== ""
    ? error
    : "Memory is not available for this account.";
}

function paint(): void {
  if (container === null) {
    return;
  }
  const rows = visible();
  onCounts?.({ total: memories.length, shown: rows.length });
  const head = headStrip();
  if (state.kind !== "ready") {
    container.replaceChildren(head, statusBody());
    return;
  }
  if (rows.length === 0) {
    container.replaceChildren(
      head,
      el(
        "div",
        { className: "list-empty" },
        memories.length === 0 ? "No memories yet." : "No memories match the filter.",
      ),
    );
    return;
  }
  // The reconcile reads keyed sections only.
  for (const child of [...container.children]) {
    if (child.getAttribute(KEY_ATTR) === null) {
      child.remove();
    }
  }
  reconcile(container, sections(rows), {
    key: (s: Section) => joinKey("scope", s.scope),
    mount: (s: Section) => {
      const node = el(
        "div",
        { className: "docs-section" },
        el("div", { className: "entry-section-label" }, s.scope),
        entryList(),
      );
      fillSection(node, s);
      return node;
    },
    update: fillSection,
  });
  container.prepend(head);
  const detail = container.querySelector<HTMLElement>(".entry-detail:not(.open)");
  if (detail !== null) {
    forceReflow(detail);
    detail.classList.add("open");
  }
}

function statusBody(): HTMLElement {
  switch (state.kind) {
    case "loading":
      return el("div", { className: "list-empty" }, "Loading memories…");
    case "not_enabled":
      return el("div", { className: "list-empty" }, state.message);
    case "failed": {
      const retry = el("button", { type: "button", className: "btn-small" }, "Retry");
      retry.addEventListener("click", () => {
        state = { kind: "loading" };
        paint();
        void refresh();
      });
      return el(
        "div",
        { className: "list-empty memories-failed" },
        "Couldn't load memories. ",
        retry,
      );
    }
    case "ready":
      return el("div");
    default: {
      const exhaustive: never = state;
      return exhaustive;
    }
  }
}

/** Rebuilt each paint: it holds no reader state. */
function headStrip(): HTMLElement {
  const count = el(
    "span",
    { className: "memories-count" },
    `${memories.length.toLocaleString("en-US")} of ${cap.toLocaleString("en-US")}`,
  );
  const ready = state.kind === "ready";
  const delSel = el(
    "button",
    {
      type: "button",
      className: "btn-small memories-delete-selected",
      disabled: !ready || selected.size === 0,
    },
    selected.size === 0 ? "Delete selected" : `Delete selected (${String(selected.size)})`,
  );
  delSel.addEventListener("click", () => {
    void deleteMany([...selected]);
  });
  const delAll = el(
    "button",
    {
      type: "button",
      className: "btn-small memories-delete-all",
      disabled: !ready || memories.length === 0,
    },
    "Delete all",
  );
  delAll.addEventListener("click", () => {
    void deleteMany(
      memories.map((m) => m.id),
      true,
    );
  });
  return el(
    "div",
    { className: "memories-head" },
    cloudStrip(),
    el(
      "div",
      { className: "memories-head-row" },
      count,
      el("span", { className: "memories-head-actions" }, ...transferButtons(), delSel, delAll),
    ),
  );
}

function transferButtons(): HTMLElement[] {
  const imp = el("button", { type: "button", className: "btn-small" }, "Import");
  imp.addEventListener("click", importDialog);
  const exp = el("button", { type: "button", className: "btn-small" }, "Export");
  exp.addEventListener("click", () => {
    void downloadMemoryExport.dispatch({});
  });
  return [imp, exp];
}

/** The server's memoryImportMaxBytes, kiro-cli's own import limit, so an oversize file is never read. */
const IMPORT_MAX_BYTES = 10 * 1024 * 1024;

/** Reads KAS's prompt on each open; a pasted answer or an Export file imports without it. */
function importDialog(): void {
  let prompt = "";
  const promptBox = el(
    "textarea",
    { className: "memories-input memories-textarea", rows: 6 },
    "Loading prompt…",
  ) as HTMLTextAreaElement;
  promptBox.readOnly = true;
  const copy = makeCopyButton(() => prompt, "icon-btn");
  copy.disabled = true;
  void apiGetTypedOrError("/api/memory/import-prompt", decodeImportPrompt).then((res) => {
    prompt = res.ok && res.data !== null ? res.data : "";
    promptBox.value = prompt === "" ? "Couldn't load the prompt." : prompt;
    // Assigning .value puts the caret at the end, and Chromium scrolls the box to it.
    promptBox.setSelectionRange(0, 0);
    promptBox.scrollTop = 0;
    copy.disabled = prompt === "";
  });
  const paste = el("textarea", {
    className: "memories-input memories-textarea",
    rows: 8,
  }) as HTMLTextAreaElement;
  const choose = el("button", { type: "button", className: "btn-small" }, "Choose file");
  const submit = el(
    "button",
    { type: "button", className: "btn-small" },
    "Preview",
  ) as HTMLButtonElement;
  const close = el("button", { type: "button", className: "btn-small" }, "Close");
  // The .hidden class, not the attribute: .btn-small and .cp-batch-report set display, which beats [hidden].
  const report = el("div", { className: "cp-batch-report hidden", tabIndex: -1 });
  // One request at a time: submit stays disabled while busy.
  let busy = false;
  // The plan of the paste box's current text; submit imports only while one is held.
  let plan: ImportPlan | null = null;
  let previewShown = false;
  // Bumped by every edit and file pick, so a preview answer for older text is dropped.
  let previewGen = 0;
  let releasePaste = holdFields("memories to import", [paste]);
  const syncSubmit = (): void => {
    const adds = plan?.added.length ?? 0;
    submit.textContent = plan === null ? "Preview" : `Import ${formatCount(adds)}`;
    submit.classList.toggle("hidden", plan !== null && adds === 0);
    submit.disabled = busy || paste.value.trim() === "";
  };
  const dropPreview = (): void => {
    previewGen++;
    plan = null;
    if (previewShown) {
      previewShown = false;
      report.replaceChildren();
      report.classList.add("hidden");
    }
    syncSubmit();
  };
  syncSubmit();
  paste.addEventListener("input", dropPreview);
  choose.addEventListener("click", () => {
    openFileDialog(
      choose,
      (files) => {
        const file = files[0];
        if (file === undefined) {
          return;
        }
        if (file.size > IMPORT_MAX_BYTES) {
          toast.error("The import is over kiro-cli's 10 MiB limit.");
          return;
        }
        // Dropped at once, so Import never sends the old text while the file reads; a read overtaken by an edit
        // or a later pick is dropped too.
        dropPreview();
        const gen = previewGen;
        void file
          .text()
          .then((text) => {
            if (gen !== previewGen || !ctrl.isOpen) {
              return;
            }
            paste.value = text;
            recheckUnsaved();
            dropPreview();
          })
          .catch((err: unknown) => {
            console.error("memory import: reading the chosen file failed", err);
            toast.error("Couldn't read the chosen file.");
          });
      },
      { multiple: false },
    );
  });
  submit.addEventListener("click", () => {
    busy = true;
    syncSubmit();
    if (plan === null) {
      const gen = previewGen;
      void previewMemoryImport.dispatch({ content: paste.value }).then((res) => {
        busy = false;
        // isOpen is false from the moment the dialog starts closing, before onClose runs.
        if (gen === previewGen && ctrl.isOpen && res !== null) {
          plan = showImportPlan(report, res);
          previewShown = true;
        }
        syncSubmit();
      });
      return;
    }
    void importMemories.dispatch({ content: paste.value }).then((res) => {
      busy = false;
      if (res !== null) {
        plan = null;
        previewShown = false;
        // The imported text is the new baseline, so a second batch pasted into the dialog is held again.
        releasePaste();
        releasePaste = holdFields("memories to import", [paste]);
        showImportReport(report, res);
      }
      // On null the action reported it, and the plan stays to import again.
      syncSubmit();
    });
  });
  const content = el(
    "div",
    { className: "memories-import" },
    el("span", { id: "memories-import-title", className: "modal-title" }, "Import memories"),
    el(
      "p",
      { id: "memories-import-desc", className: "modal-subtitle" },
      "Give this prompt to the other assistant, then paste its answer below or choose the file it saved. A file from Export imports back too; memories already saved under the same title and scope are left as they are. Preview shows what would be added before anything is saved.",
    ),
    field("Prompt", promptBox),
    el("div", { className: "memories-detail-actions" }, copy),
    field("Its answer", paste),
    el("div", { className: "memories-detail-actions" }, choose, submit, close),
    report,
  );
  const ctrl = createModal(content, {
    initialFocus: paste,
    onClose: () => {
      releasePaste();
      ctrl.dispose();
    },
  });
  close.addEventListener("click", () => {
    ctrl.close();
  });
  ctrl.open();
}

function formatCount(v: number): string {
  return v.toLocaleString("en-US");
}

function lineRow(l: ImportLine, tone: string): HTMLElement {
  return el(
    "li",
    {},
    el("span", {}, `Line ${formatCount(l.line)}`),
    el("span", { className: "cp-state", "data-tone": tone }, importReasonText(l)),
  );
}

function planItemRow(it: ImportPlanItem, state: string, tone: string): HTMLElement {
  const where = [it.memoryType, it.scope].filter((s) => s !== "").join(", ");
  const title = it.title === "" ? "(untitled)" : it.title;
  return el(
    "li",
    {},
    el("span", {}, `Line ${formatCount(it.line)}`),
    el("span", {}, where === "" ? title : `${title} (${where})`),
    el("span", { className: "cp-state", "data-tone": tone }, state),
  );
}

/** Shows a preview's plan in the report; null when it could not be read, so nothing is offered to import. */
function showImportPlan(report: HTMLElement, res: unknown): ImportPlan | null {
  let p: ImportPlan;
  try {
    p = decodeImportPlan(res);
  } catch (err) {
    console.error("memory import: unreadable preview", err);
    const sentence = "The preview could not be read. Nothing was imported.";
    report.replaceChildren(el("p", {}, sentence));
    report.classList.remove("hidden");
    report.focus();
    announce(sentence);
    return null;
  }
  const summary = `Would add ${formatCount(p.added.length)}, ${formatCount(p.duplicates.length)} already saved.`;
  const rows = [
    ...p.added.map((it) => ({ line: it.line, li: planItemRow(it, "to add", "success") })),
    ...p.duplicates.map((it) => ({
      line: it.line,
      li: planItemRow(it, "already saved", "neutral"),
    })),
    ...p.skipped.map((l) => ({ line: l.line, li: lineRow(l, "warning") })),
    ...p.failed.map((l) => ({ line: l.line, li: lineRow(l, "danger") })),
  ].sort((a, b) => a.line - b.line);
  const parts: HTMLElement[] = [el("p", {}, summary)];
  if (rows.length > 0) {
    parts.push(el("ul", {}, ...rows.map((r) => r.li)));
  }
  report.replaceChildren(...parts);
  report.classList.remove("hidden");
  report.focus();
  const refused = p.skipped.length + p.failed.length;
  announce(
    refused === 0 ? summary : `${summary} ${formatCount(refused)} lines would not be imported.`,
  );
  return p;
}

function showImportReport(report: HTMLElement, res: unknown): void {
  let r: ImportReport;
  try {
    r = decodeImportReport(res);
  } catch (err) {
    console.error("memory import: unreadable report", err);
    const sentence =
      "The import was sent, but its report could not be read. The list shows what landed.";
    report.replaceChildren(el("p", {}, sentence));
    report.classList.remove("hidden");
    report.focus();
    announce(sentence);
    return;
  }
  const summary = `Added ${formatCount(r.added)}, ${formatCount(r.duplicates)} already saved.`;
  const rows = [
    ...r.skipped.map((l) => ({ l, tone: "warning" })),
    ...r.failed.map((l) => ({ l, tone: "danger" })),
  ].sort((a, b) => a.l.line - b.l.line);
  const parts: HTMLElement[] = [el("p", {}, summary)];
  if (rows.length > 0) {
    parts.push(el("ul", {}, ...rows.map(({ l, tone }) => lineRow(l, tone))));
  }
  report.replaceChildren(...parts);
  report.classList.remove("hidden");
  report.focus();
  announce(
    rows.length === 0 ? summary : `${summary} ${formatCount(rows.length)} lines were not imported.`,
  );
}

/** The Cloud sync line and its switch for the account's choice, the one scope kiro-cli lets a client write. */
function cloudStrip(): HTMLElement {
  if (cloud === "loading" || cloud === "failed") {
    return el(
      "div",
      { className: "memories-cloud" },
      el(
        "span",
        { className: "memories-cloud-status" },
        cloud === "loading" ? "Cloud sync: loading…" : "Cloud sync: couldn't read its state",
      ),
    );
  }
  const s = cloud;
  const locked = s.lockedBy !== "";
  return el(
    "div",
    { className: "memories-cloud" },
    el("span", { className: "memories-cloud-status" }, `Cloud sync: ${syncWords(s)}`),
    cloudSwitch(s.account, locked),
    locked ? el("span", { className: "memories-cloud-hint" }, `Locked by ${s.lockedBy}`) : null,
  );
}

function cloudSwitch(on: boolean, disabled: boolean): HTMLElement {
  const box = el("input", {
    type: "checkbox",
    className: "memories-cloud-switch",
    disabled,
  }) as HTMLInputElement;
  box.checked = on;
  box.addEventListener("change", () => {
    box.disabled = true;
    void setMemorySync.dispatch({ on: box.checked }).finally(() => {
      void refreshCloud();
    });
  });
  return el(
    "label",
    { className: "memories-cloud-toggle" },
    box,
    "Sync my memories across devices",
  );
}

interface Section {
  readonly scope: string;
  readonly rows: MemoryRecord[];
}

/** Scopes alphabetically with Unscoped last; newest first inside a scope. */
function sections(rows: MemoryRecord[]): Section[] {
  const by = new Map<string, MemoryRecord[]>();
  for (const m of rows) {
    const list = by.get(m.scope) ?? [];
    list.push(m);
    by.set(m.scope, list);
  }
  const scopes = [...by.keys()].sort((a, b) =>
    a === UNSCOPED ? 1 : b === UNSCOPED ? -1 : a.localeCompare(b),
  );
  return scopes.map((scope) => ({
    scope,
    rows: (by.get(scope) ?? []).sort((a, b) => (b.updatedMs ?? 0) - (a.updatedMs ?? 0)),
  }));
}

type ListEntry =
  | { readonly kind: "row"; readonly m: MemoryRecord }
  | { readonly kind: "detail"; readonly m: MemoryRecord };

function fillSection(node: HTMLElement, s: Section): void {
  const list = node.querySelector<HTMLElement>(".list-container");
  if (list === null) {
    return;
  }
  const entries: ListEntry[] = [];
  for (const m of s.rows) {
    entries.push({ kind: "row", m });
    if (m.id === openID) {
      entries.push({ kind: "detail", m });
    }
  }
  reconcile(list, entries, {
    key: entryKey,
    mount: (e: ListEntry) => (e.kind === "row" ? buildRow(e.m) : buildDetail(e.m)),
    update: (node: HTMLElement, e: ListEntry) => {
      if (e.kind === "row") {
        syncRow(node, e.m);
      }
    },
  });
}

/**
 * The key carries what a node renders, so a changed record or a view/edit switch remounts and an unchanged one keeps
 * its focus.
 */
function entryKey(e: ListEntry): string {
  const m = e.m;
  return e.kind === "row"
    ? joinKey(
        "row",
        m.id,
        m.title,
        m.summary,
        m.memoryType,
        String(m.updatedMs ?? ""),
        String(m.cloudPending),
      )
    : detailKey(m);
}

/** An open editor's key ignores the record, so a refetch never replaces what is being typed. */
function detailKey(m: MemoryRecord): string {
  const d = details.get(m.id) ?? { kind: "loading" };
  const shown = d.kind === "ready" && !editing ? viewText(m, d.content) : "";
  return joinKey("detail", m.id, String(editing), d.kind, shown);
}

function syncRow(row: HTMLElement, m: MemoryRecord): void {
  const box = row.querySelector<HTMLInputElement>(".memories-select");
  if (box !== null) {
    box.checked = selected.has(m.id);
  }
  row.querySelector(".entry-open")?.setAttribute("aria-expanded", String(m.id === openID));
}

function displayTitle(m: MemoryRecord): string {
  return m.title === "" ? "(untitled)" : m.title;
}

function buildRow(m: MemoryRecord): HTMLElement {
  const box = el("input", {
    type: "checkbox",
    className: "memories-select",
    "aria-label": `Select ${displayTitle(m)}`,
  }) as HTMLInputElement;
  box.checked = selected.has(m.id);
  box.addEventListener("change", () => {
    if (box.checked) {
      selected.add(m.id);
    } else {
      selected.delete(m.id);
    }
    syncHead();
  });
  const edit = el(
    "button",
    {
      type: "button",
      className: "icon-btn list-row-btn",
      "aria-label": `Edit ${displayTitle(m)}`,
      "data-tooltip": "Edit",
    },
    iconEl(ICON_EDIT),
  );
  edit.addEventListener("click", () => {
    openDetail(m.id, true);
  });
  const del = el(
    "button",
    {
      type: "button",
      className: "icon-btn list-row-btn entry-delete",
      "aria-label": `Delete ${displayTitle(m)}`,
      "data-tooltip": "Delete",
    },
    iconEl(ICON_TRASH),
  );
  del.addEventListener("click", () => {
    void deleteOne(m);
  });
  const row = entryRow({
    key: m.id,
    title: displayTitle(m),
    lead: el("span", { className: "memories-lead" }, box),
    badges: rowBadges(m),
    time: m.updatedMs === undefined ? undefined : { ms: m.updatedMs },
    sub: { kind: "clamp", text: m.summary },
    actions: [edit, del],
    open: {
      name: displayTitle(m),
      onOpen: () => {
        openDetail(m.id, false);
      },
    },
    data: { "data-memory-id": m.id },
  });
  syncRow(row, m);
  return row;
}

function rowBadges(m: MemoryRecord): HTMLElement[] | undefined {
  const out: HTMLElement[] = [];
  if (m.memoryType !== "") {
    out.push(el("span", { className: "docs-badge" }, m.memoryType));
  }
  if (m.cloudPending) {
    out.push(el("span", { className: "docs-badge memories-pending" }, "Not synced"));
  }
  return out.length === 0 ? undefined : out;
}

/** Repaints the head alone, so ticking a box keeps focus on it. */
function syncHead(): void {
  const old = container?.querySelector(":scope > .memories-head");
  old?.replaceWith(headStrip());
}

function openDetail(id: string, edit: boolean): void {
  if (openID === id && editing === edit) {
    openID = null;
    editing = false;
  } else {
    openID = id;
    editing = edit;
    if (!details.has(id)) {
      void loadContent(id);
    }
  }
  paint();
}

async function loadContent(id: string): Promise<void> {
  if (!isSegment(id)) {
    details.set(id, { kind: "failed" });
    paint();
    return;
  }
  details.set(id, { kind: "loading" });
  const res = await apiGetTypedOrError(`/api/memory/${seg(id)}`, decodeMemoryOne);
  if (details.get(id)?.kind !== "loading") {
    return; // Deleted or re-requested meanwhile.
  }
  details.set(
    id,
    res.ok && res.data !== null
      ? { kind: "ready", content: res.data.content ?? "" }
      : { kind: "failed" },
  );
  paint();
}

function buildDetail(m: MemoryRecord): HTMLElement {
  const d = details.get(m.id) ?? { kind: "loading" };
  switch (d.kind) {
    case "loading":
      return entryDetail(el("div", { className: "memories-detail" }, "Loading…"));
    case "failed": {
      const retry = el("button", { type: "button", className: "btn-small" }, "Retry");
      retry.addEventListener("click", () => {
        void loadContent(m.id);
        paint();
      });
      return entryDetail(
        el(
          "div",
          { className: "memories-detail memories-failed" },
          "Couldn't load this memory. ",
          retry,
        ),
      );
    }
    case "ready":
      return entryDetail(editing ? editForm(m, d.content) : viewBody(m, d.content));
    default: {
      const exhaustive: never = d;
      return exhaustive;
    }
  }
}

function viewText(m: MemoryRecord, content: string): string {
  return content === "" ? m.summary : content;
}

function viewBody(m: MemoryRecord, content: string): HTMLElement {
  const edit = el("button", { type: "button", className: "btn-small" }, "Edit");
  edit.addEventListener("click", () => {
    openDetail(m.id, true);
  });
  return el(
    "div",
    { className: "memories-detail" },
    el("div", { className: "memories-content" }, viewText(m, content)),
    el("div", { className: "memories-detail-actions" }, edit),
  );
}

function field(label: string, control: HTMLElement): HTMLElement {
  return el("label", { className: "memories-label memories-field" }, label, control);
}

function editForm(m: MemoryRecord, content: string): HTMLElement {
  const title = el("input", {
    type: "text",
    className: "memories-input",
    value: m.title,
  }) as HTMLInputElement;
  const summary = el("input", {
    type: "text",
    className: "memories-input",
    value: m.summary,
  }) as HTMLInputElement;
  const body = el("textarea", { className: "memories-input memories-textarea", rows: 8 });
  (body as HTMLTextAreaElement).value = content;
  const save = el("button", { type: "submit", className: "btn-small" }, "Save");
  const cancel = el("button", { type: "button", className: "btn-small" }, "Cancel");
  cancel.addEventListener("click", () => {
    editing = false;
    if (editStale) {
      editStale = false;
      void loadContent(m.id);
    }
    paint();
  });
  const form = el(
    "form",
    { className: "memories-detail memories-form" },
    field("Title", title),
    field("Summary", summary),
    field("Content", body),
    el("div", { className: "memories-detail-actions" }, save, cancel),
  );
  holdFields(`edits to the memory "${m.title}"`, [title, summary, body as HTMLTextAreaElement]);
  form.addEventListener("submit", (e: Event) => {
    e.preventDefault();
    const edit: MemoryEdit = {};
    if (title.value !== m.title) {
      edit.title = title.value;
    }
    if (summary.value !== m.summary) {
      edit.summary = summary.value;
    }
    const nextContent = (body as HTMLTextAreaElement).value;
    if (nextContent !== content) {
      edit.content = nextContent;
    }
    void saveEdit(m.id, edit);
  });
  return form;
}

async function saveEdit(id: string, edit: MemoryEdit): Promise<void> {
  if (Object.keys(edit).length === 0) {
    editing = false;
    paint();
    return;
  }
  const res = await updateMemory.dispatch({ id, edit });
  if (res === null) {
    return; // The action reported it; the form keeps what was typed.
  }
  details.delete(id);
  editing = false;
  editStale = false;
  await refresh();
  if (openID === id) {
    void loadContent(id);
  }
}

async function deleteOne(m: MemoryRecord): Promise<void> {
  const ok = await confirmDialog({
    title: `Delete the memory "${displayTitle(m)}"?`,
    body: "This cannot be undone.",
    confirmLabel: "Delete",
    variant: "destructive",
  });
  if (!ok) {
    return;
  }
  const res = await deleteMemory.dispatch({ id: m.id });
  if (res === null) {
    return;
  }
  selected.delete(m.id);
  details.delete(m.id);
  await refresh();
}

/** One request each; a failure stops the run and the refetch shows what is left. */
async function deleteMany(ids: string[], all = false): Promise<void> {
  if (ids.length === 0) {
    return;
  }
  const n = ids.length.toLocaleString("en-US");
  const noun = ids.length === 1 ? "memory" : "memories";
  const ok = await confirmDialog({
    title: all ? `Delete all ${n} ${noun}?` : `Delete ${n} selected ${noun}?`,
    body: all
      ? "The agent will forget everything it saved. This cannot be undone."
      : "This cannot be undone.",
    confirmLabel: all ? "Delete all" : "Delete",
    variant: "destructive",
  });
  if (!ok) {
    return;
  }
  for (const id of ids) {
    const res = await deleteMemory.dispatch({ id });
    if (res === null) {
      break;
    }
    selected.delete(id);
    details.delete(id);
  }
  await refresh();
}

/** Test seam: forget module state between cases. */
// deadset:ignore DS1102 -- test seam: resets the memory list, filter, selection and editor state
export function _resetMemoriesForTest(): void {
  memories = [];
  cap = 1000;
  state = { kind: "loading" };
  filterText = "";
  container = null;
  selected.clear();
  openID = null;
  editing = false;
  editStale = false;
  details.clear();
  onCounts = null;
  generation++;
  cloud = "loading";
  cloudGeneration++;
}
