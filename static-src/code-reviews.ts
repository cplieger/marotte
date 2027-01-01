// Git > Reviews: every Kiro reviewer review on the connection, each opening to its findings. Each read reaches the
// review service, so the list reads on arriving at the tab, on Refresh and on a review change, never on a repaint.

import { effect, el } from "@cplieger/reactive";
import { join as joinKey } from "@cplieger/keyenc";
import { listCodeReviews, type CodeReviewSummary } from "./actions/code-review.js";
import { withAsyncFeedback } from "./async-button.js";
import { onSSE } from "./bus.js";
import {
  codeReviewHost,
  repaintReviewHosts,
  reviewCountsWords,
  reviewStatusWords,
} from "./code-review-card.js";
import { maybeEl } from "./dom.js";
import { engineRead } from "./engine-read.js";
import { entryDetail, entryList, entryRow } from "./entry-row.js";
import { iconEl } from "./icon-el.js";
import { ICON_REFRESH } from "./icons.js";
import { shownSettingsSignal } from "./persist.js";
import { reconcile } from "./reconcile.js";

type State =
  | { readonly kind: "loading" }
  | {
      readonly kind: "ready";
      readonly rows: readonly CodeReviewSummary[];
      readonly partial: boolean;
    }
  | { readonly kind: "failed" };

let state: State = { kind: "loading" };
let openID: string | null = null;
let generation = 0;

function mount(): HTMLElement | null {
  return maybeEl("git-reviews-mount");
}

function isShowing(): boolean {
  return mount()?.offsetParent != null;
}

const read = engineRead(() => {
  void refreshReviews();
}, isShowing);

/** Wire the tab's Refresh button and its refetch on a review change. Once, from the git view's init. */
export function initReviewsTab(): void {
  const refreshBtn = maybeEl<HTMLButtonElement>("git-refresh-reviews-btn");
  if (refreshBtn !== null) {
    refreshBtn.replaceChildren(iconEl(ICON_REFRESH));
    refreshBtn.addEventListener("click", () => {
      void withAsyncFeedback(refreshBtn, async () => {
        if (!(await refreshReviews())) {
          throw new Error("a read failed");
        }
      });
    });
  }
  onSSE("code_review_changed", () => {
    if (isShowing()) {
      void refreshReviews();
    }
  });
  effect(() => {
    paintOff();
  });
}

/** The line above the list while Kiro reviewer is off: kiro-cli lists earlier reviews all the same. */
function paintOff(): void {
  const off = shownSettingsSignal.value?.code_review_enabled === false;
  const root = mount();
  const note = root?.querySelector<HTMLElement>(":scope > .code-reviews-off") ?? null;
  if (!off) {
    note?.remove();
  } else if (root !== null && note === null) {
    const line = message(
      "Kiro reviewer is off. Turn it on in Settings, Agent capabilities, to have changes reviewed.",
    );
    line.classList.add("code-reviews-off");
    root.prepend(line);
  }
}

function title(r: CodeReviewSummary): string {
  const repo = r.repo === "" ? r.id : r.repo;
  return r.headRef === "" ? repo : `${repo} \u00b7 ${r.headRef}`;
}

/** Read the list and paint it; false when the read failed. */
export async function refreshReviews(): Promise<boolean> {
  const gen = ++generation;
  const settle = read.begin();
  const res = await listCodeReviews();
  if (gen !== generation) {
    return true;
  }
  switch (res.kind) {
    case "ready":
      state = { kind: "ready", rows: res.data.rows, partial: res.data.partial };
      if (openID !== null && !res.data.rows.some((r) => r.id === openID)) {
        openID = null;
      }
      break;
    case "failed":
      state = { kind: "failed" };
      break;
    default: {
      const exhaustive: never = res;
      return exhaustive;
    }
  }
  paint();
  // A list read follows Refresh, a reconnect or a change, any of which can follow a missed code_review_changed: the
  // open review reads again too.
  const root = mount();
  if (state.kind === "ready" && openID !== null && root !== null) {
    repaintReviewHosts(openID, [root]);
  }
  settle(state.kind !== "failed");
  return state.kind !== "failed";
}

function message(text: string, ...rest: HTMLElement[]): HTMLElement {
  return el("div", { className: "list-empty" }, text, ...rest);
}

function statusBody(): HTMLElement | null {
  switch (state.kind) {
    case "loading":
      return message("Loading code reviews\u2026");
    case "failed": {
      const retry = el("button", { type: "button", className: "btn-small" }, "Retry");
      retry.addEventListener("click", () => {
        state = { kind: "loading" };
        paint();
        void refreshReviews();
      });
      return message("Couldn't load code reviews. ", retry);
    }
    case "ready":
      return state.rows.length === 0 ? message("No code reviews yet.") : null;
    default: {
      const exhaustive: never = state;
      return exhaustive;
    }
  }
}

type ListEntry =
  | { readonly kind: "row"; readonly r: CodeReviewSummary }
  | { readonly kind: "detail"; readonly r: CodeReviewSummary };

function buildRow(r: CodeReviewSummary): HTMLElement {
  return entryRow({
    key: r.id,
    title: title(r),
    badges: [el("span", { className: "docs-badge" }, reviewStatusWords(r.status))],
    time: r.updatedMs === undefined ? undefined : { ms: r.updatedMs },
    sub: r.counts === null ? undefined : { kind: "line", text: reviewCountsWords(r.counts) },
    open: {
      name: title(r),
      onOpen: () => {
        openID = openID === r.id ? null : r.id;
        paint();
      },
    },
    data: { "data-review-id": r.id },
  });
}

function entryKey(e: ListEntry): string {
  const r = e.r;
  return e.kind === "detail"
    ? joinKey("detail", r.id)
    : joinKey("row", r.id, r.status, title(r), String(r.updatedMs ?? ""), JSON.stringify(r.counts));
}

function paint(): void {
  const root = mount();
  if (root === null) {
    return;
  }
  const status = statusBody();
  if (status !== null) {
    root.replaceChildren(status);
    paintOff();
    return;
  }
  const rows = state.kind === "ready" ? state.rows : [];
  let list = root.querySelector<HTMLElement>(":scope > .list-container");
  if (list === null) {
    list = entryList();
    root.replaceChildren(list);
    paintOff();
  }
  const entries: ListEntry[] = [];
  for (const r of rows) {
    entries.push({ kind: "row", r });
    if (r.id === openID) {
      entries.push({ kind: "detail", r });
    }
  }
  reconcile(list, entries, {
    key: entryKey,
    mount: (e: ListEntry) =>
      e.kind === "row" ? buildRow(e.r) : entryDetail(codeReviewHost(e.r.id)),
  });
  let note = root.querySelector<HTMLElement>(":scope > .code-reviews-partial");
  if (state.kind === "ready" && state.partial) {
    note ??= root.appendChild(el("div", { className: "list-empty code-reviews-partial" }));
    note.textContent = `Only the first ${String(rows.length)} reviews are listed; Kiro has more.`;
  } else {
    note?.remove();
  }
}
