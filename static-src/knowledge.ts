// The list is kiro-cli's own store, so this module refetches and never holds an authoritative copy. Progress is polled:
// knowledge_indexing frames name a per-agent store this endpoint cannot read (handlers/knowledge-indexing.ts shows them).

import { el } from "@cplieger/reactive";
import { inDoubt, saidOr } from "./actions/server-sentence.js";
import { join } from "@cplieger/keyenc";
import { byId, maybeEl } from "./dom.js";
import { buildAddForm, wireAddForm } from "./add-form.js";
import type { AddForm } from "./add-form.js";
import { reconcile } from "./reconcile.js";
import { showToast } from "./toast.js";
import { confirm as confirmDialog } from "./confirm.js";
import { apiGetTyped, CancellableSlot, type Decoder } from "./api-client.js";
import { loadSettings } from "./persist.js";
import { bindLoadingState, registerCleanup } from "./actions/index.js";
import { mayStillApply } from "./actions/still-applying.js";
import { onSSE } from "./bus.js";
import { engineRead } from "./engine-read.js";
import { paintIfChanged, sigChanged } from "./paint-sig.js";
import { readFailed } from "./read-failed.js";
import {
  addKnowledge,
  cancelKnowledgeIndexing,
  clearKnowledge,
  reindexKnowledge,
  removeKnowledge,
} from "./actions/knowledge.js";
import { ICON_CLOSE_UI, ICON_PLUS_UI, ICON_REFRESH, ICON_TRASH_UI } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { asObject, decodeArray, optBool, optStr, reqNum, reqStr } from "./wire/validators.gen.js";
import { holdFields, recheckUnsaved } from "./unsaved.js";

// Wire type and decoder, matching internal/hub/knowledge.go knowledgeContext.

interface KnowledgeContext {
  name: string;
  path?: string;
  items_display?: string;
  item_count: number;
  indexing?: boolean;
}

const P = "$.knowledge.context";

const decodeContext: Decoder<KnowledgeContext> = (v) => {
  const o = asObject(v, P);
  const out: KnowledgeContext = {
    name: reqStr(o, "name", P),
    item_count: reqNum(o, "item_count", P),
  };
  const p = optStr(o, "path", P);
  if (p !== undefined) {
    out.path = p;
  }
  const disp = optStr(o, "items_display", P);
  if (disp !== undefined) {
    out.items_display = disp;
  }
  const ix = optBool(o, "indexing", P);
  if (ix !== undefined) {
    out.indexing = ix;
  }
  return out;
};

const decodeList: Decoder<{ contexts: KnowledgeContext[] }> = (v) => {
  const o = asObject(v, "$.knowledge");
  return { contexts: decodeArray(o["contexts"], decodeContext, "$.knowledge.contexts") };
};

const POLL_MS = 1500;
/** Consecutive polls with no observable progress before giving up: a long index polls as long as it advances. */
const MAX_STALLED_POLLS = 30;

const listSlot = new CancellableSlot();
let pollTimer: ReturnType<typeof setTimeout> | null = null;
let stalledPolls = 0;
/** Progress signature from the previous tick, to tell advance from stall. */
let lastProgress = "";
const listRead = engineRead(
  () => {
    loadKnowledge();
  },
  () => (maybeEl("knowledge-list")?.offsetParent ?? null) !== null,
);

registerCleanup(() => {
  listSlot.abort();
  clearPoll();
});

function clearPoll(): void {
  if (pollTimer !== null) {
    clearTimeout(pollTimer);
    pollTimer = null;
  }
}

/**
 * During an add, `show` returns both the placeholder and the active operation under one name; the indexing entry wins.
 * KAS also lets a folder and a text entry share a name; among settled entries the folder wins.
 */
function mergeByName(contexts: KnowledgeContext[]): KnowledgeContext[] {
  const byName = new Map<string, KnowledgeContext>();
  const hasPath = (c: KnowledgeContext): boolean => c.path !== undefined && c.path !== "";
  for (const c of contexts) {
    const prev = byName.get(c.name);
    if (
      prev === undefined ||
      (c.indexing === true && prev.indexing !== true) ||
      (c.indexing !== true && prev.indexing !== true && hasPath(c) && !hasPath(prev))
    ) {
      byName.set(c.name, c);
    }
  }
  return [...byName.values()];
}

/**
 * Items per indexing base, the only progress exposed. `keyenc.join` per component: a base name is free text, and a
 * separator in it could collapse two states and abandon a healthy index.
 */
function progressSignature(contexts: KnowledgeContext[]): string {
  return join(
    ...contexts
      .filter((c) => c.indexing === true)
      .map((c) => join(c.name, String(c.item_count), c.items_display ?? ""))
      .sort((a, b) => a.localeCompare(b)),
  );
}

/**
 * Fetch and render the knowledge list, rescheduling while any base indexes. `fromPoll` marks a poll tick; a user load
 * resets the stall budget.
 */
export function loadKnowledge(fromPoll = false): void {
  if (!fromPoll) {
    stalledPolls = 0;
    lastProgress = "";
  }
  clearPoll();
  const signal = listSlot.start();
  const settle = listRead.begin();
  let answered: boolean | null = null;
  void apiGetTyped("/api/knowledge", decodeList, signal)
    .then((d) => {
      if (signal.aborted) {
        return;
      }
      answered = d !== null;
      if (d === null) {
        renderError();
        return;
      }
      const merged = mergeByName(d.contexts);
      renderList(merged);
      if (!merged.some((c) => c.indexing === true)) {
        return;
      }
      const signature = progressSignature(merged);
      if (signature === lastProgress) {
        stalledPolls++;
      } else {
        // Advanced, so the budget resets.
        stalledPolls = 0;
        lastProgress = signature;
      }
      if (stalledPolls >= MAX_STALLED_POLLS) {
        // Nothing will move the row's last paint, so say the client gave up; re-activating the tab re-fires the load.
        renderList(merged, true);
        return;
      }
      pollTimer = setTimeout(() => {
        loadKnowledge(true);
      }, POLL_MS);
    })
    .finally(() => {
      settle(answered);
    });
  // The setting cannot change under a poll tick.
  if (!fromPoll) {
    void refreshHint();
  }
}

/**
 * The hint reads marotte's knowledge_enabled, which gates the agent's knowledge tool (kiro-cli's own flag drives its
 * TUI). Management works either way.
 */
async function refreshHint(): Promise<void> {
  const s = await loadSettings();
  if (s === null) {
    // Neither a failed nor a superseded read means "knowledge is off", so the hint stands.
    return;
  }
  byId<HTMLParagraphElement>("knowledge-hint").hidden = s.knowledge_enabled;
}

/** The bases the list last drew; null before the list loaded or after a failed load, so a confirm names no count. */
let listedCount: number | null = null;

function setListed(n: number | null): void {
  listedCount = n;
  byId<HTMLButtonElement>("knowledge-clear-btn").classList.toggle("hidden", (n ?? 0) === 0);
}

/** When the list was last read. */
let listedAt: number | null = null;

function renderError(): void {
  setListed(null);
  const container = byId<HTMLDivElement>("knowledge-list");
  const note = readFailed("knowledge bases", listedAt, () => {
    loadKnowledge();
  });
  if (listedAt === null) {
    container.replaceChildren(note);
    return;
  }
  container.querySelector(":scope > .read-failed")?.remove();
  container.prepend(note);
}

function renderList(items: KnowledgeContext[], stalled = false): void {
  setListed(items.length);
  listedAt = Date.now();
  const container = byId<HTMLDivElement>("knowledge-list");
  // Drop any prior non-keyed placeholder before reconcile.
  for (const child of [...container.children]) {
    if ((child as HTMLElement).getAttribute("data-reconcile-key") === null) {
      child.remove();
    }
  }
  if (items.length === 0) {
    container.replaceChildren();
    // Two concrete examples, one a named repository, so readers can tell what an entry looks like.
    container.appendChild(
      el(
        "div",
        { className: "list-empty" },
        "No knowledge bases yet. Add your own ",
        el("code", {}, "docs/"),
        " folder, or a documentation repository cloned into the workspace, such as ",
        el("code", {}, "refs/rust-book/src"),
        " from rust-lang/book.",
      ),
    );
    return;
  }
  reconcile(container, items, {
    key: (c: KnowledgeContext) => `kb:${c.name}`,
    mount: (c: KnowledgeContext) => mountRow(c, stalled),
    update: (row: HTMLElement, c: KnowledgeContext) => {
      fillRow(row, c, stalled);
    },
  });
}

function mountRow(c: KnowledgeContext, stalled: boolean): HTMLElement {
  const row = el("div", { className: "list-row knowledge-row" });
  fillRow(row, c, stalled);
  return row;
}

/**
 * Two guards, so a poll tick repaints only the progress readout and an indexing row's Stop keeps its identity and
 * focus. Guards owned by `paint-sig.ts`.
 */
function fillRow(row: HTMLElement, c: KnowledgeContext, stalled: boolean): void {
  const parts = c.indexing === true ? ["1"] : ["0", String(c.item_count), c.path ?? ""];
  if (sigChanged(row, parts)) {
    row.classList.toggle("knowledge-indexing", c.indexing === true);
    row.replaceChildren(...rowChildren(c));
  }
  const progress = row.querySelector(".knowledge-progress");
  if (progress !== null) {
    paintIfChanged(progress, [c.items_display ?? "", stalled ? "1" : "0"], () =>
      progressChildren(c.items_display, stalled),
    );
  }
}

function rowChildren(c: KnowledgeContext): HTMLElement[] {
  const name = el("span", { className: "list-row-name" }, c.name);
  if (c.indexing === true) {
    return [
      name,
      el("span", { className: "knowledge-progress" }),
      el("span", { className: "list-row-actions" }, cancelBtn(c.name)),
    ];
  }
  const count = `${String(c.item_count)} item${c.item_count === 1 ? "" : "s"}`;
  const source = c.path !== undefined && c.path !== "" ? c.path : undefined;
  const metaText = source === undefined ? count : `${count} · ${source}`;
  const meta = el("span", { className: "list-row-meta knowledge-meta" }, metaText);
  // kiro-cli's update is keyed on the source path, so a text entry has nothing to rebuild.
  const actions =
    source === undefined ? [removeBtn(c.name)] : [reindexBtn(c.name), removeBtn(c.name)];
  // The action cluster spaces the buttons' targets apart (18-pages.css).
  return [name, meta, el("span", { className: "list-row-actions" }, ...actions)];
}

/** The leading integer percentage ("42%", "42% · ETA 3s"); null for "Cancelled" or "Failed". */
function parsePct(display: string | undefined): number | null {
  const m = /^(\d+)%/.exec(display ?? "");
  return m ? Math.min(100, Number(m[1])) : null;
}

/**
 * <progress>, not <meter>: the row moves toward completion. `aria-label`, since one row per base would need minted
 * ids. The `pct !== null` guard is load-bearing: a valueless <progress> animates work that is not happening.
 */
function progressChildren(display: string | undefined, stalled: boolean): HTMLElement[] {
  if (stalled) {
    // No bar: nothing will advance it, and an indeterminate one would claim work the client stopped watching.
    return [
      el(
        "span",
        { className: "knowledge-progress-text" },
        "Indexing stalled. Reopen this tab to check again",
      ),
    ];
  }
  const out: HTMLElement[] = [];
  const pct = parsePct(display);
  if (pct !== null) {
    // Set on the typed element: `el` routes some names to a property and the rest to setAttribute.
    const bar = el("progress", {
      className: "knowledge-bar",
      "aria-label": "Indexing",
    }) as HTMLProgressElement;
    bar.max = 100;
    bar.value = pct;
    out.push(bar);
  }
  const text = display !== undefined && display !== "" ? `Indexing… ${display}` : "Indexing…";
  out.push(el("span", { className: "knowledge-progress-text" }, text));
  return out;
}

function cancelBtn(name: string): HTMLElement {
  const btn = el("button", {
    type: "button",
    className: "list-row-btn knowledge-cancel",
    "data-tooltip": "Stop indexing",
    "aria-label": `Stop indexing knowledge base ${name}`,
  }) as HTMLButtonElement;
  btn.replaceChildren(iconEl(ICON_CLOSE_UI));
  btn.addEventListener("click", (e) => {
    e.stopPropagation();
    void onCancel(name);
  });
  return btn;
}

/** No confirm: stopping keeps the base. The refetch runs whatever the answer: a refusal usually means it finished. */
async function onCancel(name: string): Promise<void> {
  await cancelKnowledgeIndexing.dispatch({ name }).outcome;
  loadKnowledge();
}

function reindexBtn(name: string): HTMLElement {
  const btn = el("button", {
    type: "button",
    className: "list-row-btn knowledge-reindex",
    "data-tooltip": "Re-index",
    "aria-label": `Re-index knowledge base ${name}`,
  }) as HTMLButtonElement;
  btn.replaceChildren(iconEl(ICON_REFRESH));
  btn.addEventListener("click", (e) => {
    e.stopPropagation();
    onReindex(name);
  });
  return btn;
}

/**
 * No confirm: only the index is rebuilt. kiro-cli's `update` starts the build and returns, so the refetch finds the
 * indexing row and restarts the poll.
 */
function onReindex(name: string): void {
  void reindexKnowledge.dispatch(
    { name },
    {
      onSuccess: () => {
        showToast(`Re-indexing "${name}" in the background…`, "success");
        loadKnowledge();
      },
    },
  );
}

function removeBtn(name: string): HTMLElement {
  const btn = el("button", {
    type: "button",
    className: "list-row-btn knowledge-remove",
    "data-tooltip": "Remove",
    "aria-label": `Remove knowledge base ${name}`,
  }) as HTMLButtonElement;
  btn.replaceChildren(iconEl(ICON_TRASH_UI));
  btn.addEventListener("click", (e) => {
    e.stopPropagation();
    void confirmRemoveKnowledge(name);
  });
  return btn;
}

/** The row's Remove, and `/knowledge remove`: true once the confirmed removal landed. */
export async function confirmRemoveKnowledge(name: string): Promise<boolean> {
  const ok = await confirmDialog({
    title: `Remove knowledge base "${name}"?`,
    body: "The indexed data is deleted and the agent loses access to it.",
    confirmLabel: "Remove",
    variant: "destructive",
  });
  if (!ok) {
    return false;
  }
  return refetchOnSuccess((opts) => removeKnowledge.dispatch({ name }, opts));
}

/** Runs dispatch with callbacks that refetch the list once it landed; true once it settled having landed. */
function refetchOnSuccess(
  dispatch: (opts: { onSuccess: () => void; onSettled: () => void }) => unknown,
): Promise<boolean> {
  return new Promise((resolve) => {
    let landed = false;
    dispatch({
      onSuccess: () => {
        landed = true;
        loadKnowledge();
      },
      onSettled: () => {
        resolve(landed);
      },
    });
  });
}

function buildKnowledgeForm(): HTMLFormElement {
  const pathInput = el("input", {
    type: "text",
    id: "knowledge-add-path",
    className: "rf-mono",
    autocomplete: "off",
    placeholder: "docs or /abs/path…",
  }) as HTMLInputElement;
  const nameInput = el("input", {
    type: "text",
    id: "knowledge-add-name",
    autocomplete: "off",
  }) as HTMLInputElement;
  const form = buildAddForm({
    fields: [
      { label: "Directory", control: pathInput, size: "grow" },
      { label: "Name", control: nameInput, optional: true },
    ],
    label: "Add knowledge base",
    ariaLabel: "Add a knowledge base",
    id: "knowledge-add-form",
    errorId: "knowledge-add-error",
  });
  form.hidden = true;
  holdFields("a knowledge base to add", [pathInput, nameInput]);
  const row = wireAddForm(form, {
    onSubmit: () => onAdd(pathInput, nameInput, row),
  });
  registerCleanup(
    bindLoadingState("knowledge.add", row.button, { disabledFn: () => row.blocked() }),
  );
  return form;
}

async function onAdd(
  pathInput: HTMLInputElement,
  nameInput: HTMLInputElement,
  row: AddForm,
): Promise<void> {
  row.setError(null);
  const path = pathInput.value.trim();
  const name = nameInput.value.trim();
  // `error: false` keeps this off the toasts, so the row's error line is the only surface for the server's message,
  // carried only by the typed outcome.
  const out = await addKnowledge.dispatch({ path, name }).outcome;
  const label = name !== "" ? name : path;
  if (out.status !== "success") {
    row.setError(
      out.status !== "error"
        ? out.status === "cancelled" && out.mayHaveRun === true
          ? inDoubt(out, "The add was cancelled.")
          : "The add was cancelled before it ran."
        : mayStillApply(out.error)
          ? `Still adding "${label}"; the list updates when it lands`
          : saidOr(out.error, `Could not add "${label}"`),
      pathInput,
    );
    pathInput.focus();
    return;
  }
  showToast(`Indexing "${label}" in the background…`, "success");
  pathInput.value = "";
  nameInput.value = "";
  recheckUnsaved();
  hideAddForm();
  loadKnowledge();
}

function showAddForm(): void {
  byId<HTMLFormElement>("knowledge-add-form").hidden = false;
  byId<HTMLInputElement>("knowledge-add-path").focus();
}

function hideAddForm(): void {
  byId<HTMLFormElement>("knowledge-add-form").hidden = true;
}

export function initKnowledge(): void {
  const addBtn = byId<HTMLButtonElement>("knowledge-add-btn");
  addBtn.replaceChildren(iconEl(ICON_PLUS_UI));

  const form = buildKnowledgeForm();
  byId<HTMLDivElement>("knowledge-list").before(form);

  addBtn.addEventListener("click", () => {
    if (byId<HTMLFormElement>("knowledge-add-form").hidden) {
      showAddForm();
    } else {
      hideAddForm();
    }
  });

  const clearBtn = byId<HTMLButtonElement>("knowledge-clear-btn");
  clearBtn.replaceChildren(iconEl(ICON_TRASH_UI));
  clearBtn.addEventListener("click", () => {
    void confirmClearKnowledge();
  });

  // A change kiro-cli applied after its request stopped waiting, or one from another device.
  registerCleanup(
    onSSE("knowledge_changed", () => {
      loadKnowledge();
    }),
  );
}

/** The toolbar's Remove all, and `/knowledge clear`: true once the confirmed clear landed. The list is kiro-cli's own,
 *  so clearing it clears it for the TUI on this machine too; the confirm says so. */
export async function confirmClearKnowledge(): Promise<boolean> {
  const n = listedCount;
  const ok = await confirmDialog({
    title:
      n === null
        ? "Remove all knowledge bases?"
        : `Remove all ${String(n)} knowledge base${n === 1 ? "" : "s"}?`,
    body: "kiro-cli on this machine uses the same list.",
    confirmLabel: "Remove all",
    variant: "destructive",
  });
  if (!ok) {
    return false;
  }
  return refetchOnSuccess((opts) => clearKnowledge.dispatch(undefined, opts));
}
