// The review card a Kiro reviewer review draws on its code_review tool call, on its wake notice and in the Code reviews
// list: status, counts and each open finding as a file:line comment that opens the file there. The composer's review
// tracker draws findings through the same findingNode.

import { el } from "@cplieger/reactive";
import {
  getCodeReview,
  type CodeReview,
  type CodeReviewCounts,
  type CodeReviewFinding,
} from "./actions/code-review.js";
import { onSSE } from "./bus.js";
import { CHROME_ATTR } from "./chrome-attr.js";
import { pageRoots } from "./dom.js";
import { currentRepos } from "./git-status-store.js";
import { renderMarkdownInto } from "./markdown.js";
import { openAtLine } from "./navigate.js";
import { workspaceRoot } from "./workspace.js";

const STATUS_WORDS: ReadonlyMap<string, string> = new Map([
  ["RUNNING", "Running"],
  ["NEEDS_CONTEXT", "Waiting for context"],
  ["COMPLETED", "Done"],
  ["PARTIAL", "Partly done"],
  ["FAILED", "Failed"],
]);

/** The status as words; a status from a newer kiro-cli shows as sent. */
export function reviewStatusWords(status: string): string {
  return STATUS_WORDS.get(status) ?? (status === "" ? "Unknown" : status.toLowerCase());
}

/** "2 blocking · 5 open · 1 suppressed · 3 resolved", leaving out the zeros past open. */
export function reviewCountsWords(c: CodeReviewCounts): string {
  const parts = [`${String(c.blocking)} blocking`, `${String(c.active)} open`];
  if (c.suppressed > 0) {
    parts.push(`${String(c.suppressed)} suppressed`);
  }
  if (c.resolved > 0) {
    parts.push(`${String(c.resolved)} resolved`);
  }
  return parts.join(" \u00b7 ");
}

/** KAS names a finding's file relative to the reviewed repository, which can be the workspace or a folder under it;
 *  null unless exactly one local repository has that name, so a common filename never opens another repo's file. */
function workspacePath(repo: string, file: string): string | null {
  const root = workspaceRoot();
  const owners = currentRepos().filter(
    (r) => r.is_repo && (r.repo === "." ? root.split("/").pop() : r.repo.split("/").pop()) === repo,
  );
  const owner = owners.length === 1 ? owners[0] : undefined;
  if (owner === undefined) {
    return null;
  }
  return owner.repo === "." ? file : `${owner.repo}/${file}`;
}

function lineLabel(f: CodeReviewFinding): string {
  return f.endLine > f.startLine
    ? `${f.file}:${String(f.startLine)}-${String(f.endLine)}`
    : `${f.file}:${String(f.startLine)}`;
}

/** The finding's file:line, a button opening it when its repository is checked out here, else text saying so. */
function locationNode(repo: string, f: CodeReviewFinding): HTMLElement {
  const path = workspacePath(repo, f.file);
  if (path === null) {
    return el(
      "span",
      {},
      el("span", { className: "code-review-loc" }, lineLabel(f)),
      " (not in this workspace)",
    );
  }
  const loc = el(
    "button",
    { type: "button", className: "code-review-loc", [CHROME_ATTR]: "" },
    lineLabel(f),
  );
  loc.addEventListener("click", (e: Event) => {
    e.stopPropagation();
    openAtLine(path, f.startLine > 0 ? f.startLine : undefined);
  });
  return loc;
}

/** One finding as a comment: location, badges, title, explanation and suggestion, all as text. */
export function findingNode(repo: string, f: CodeReviewFinding): HTMLElement {
  const loc = locationNode(repo, f);
  return el(
    "li",
    { className: "code-review-finding", "data-finding-id": f.id },
    el(
      "div",
      { className: "code-review-finding-head" },
      loc,
      f.severity === "" ? null : el("span", { className: "docs-badge" }, f.severity),
      f.blocking ? el("span", { className: "docs-badge code-review-blocking" }, "Blocking") : null,
    ),
    el("div", { className: "code-review-finding-title" }, f.title),
    f.explanation === "" ? null : el("p", { className: "code-review-text" }, f.explanation),
    f.suggestion === ""
      ? null
      : el(
          "p",
          { className: "code-review-text code-review-suggestion" },
          `Suggestion: ${f.suggestion}`,
        ),
  );
}

/** A loaded review's body. */
function codeReviewBody(r: CodeReview): HTMLElement {
  const s = r.summary;
  const head = [reviewStatusWords(s.status)];
  if (s.counts !== null) {
    head.push(reviewCountsWords(s.counts));
  }
  const open = r.findings.filter((f) => !f.closed);
  return el(
    "div",
    { className: "code-review-body" },
    el("div", { className: "code-review-status" }, head.join(" \u00b7 ")),
    open.length === 0
      ? null
      : el("ul", { className: "code-review-findings" }, ...open.map((f) => findingNode(s.repo, f))),
  );
}

let wired = false;

async function paintHost(host: HTMLElement, id: string): Promise<void> {
  const gen = String(Number(host.dataset["reviewGen"] ?? "0") + 1);
  host.dataset["reviewGen"] = gen;
  const res = await getCodeReview(id);
  if (host.dataset["reviewGen"] !== gen) {
    return;
  }
  switch (res.kind) {
    case "ready":
      host.replaceChildren(codeReviewBody(res.data));
      return;
    case "off":
      host.replaceChildren(
        el(
          "div",
          { className: "code-review-status" },
          "Kiro reviewer is off, so this review cannot be read.",
        ),
      );
      return;
    case "failed":
      host.replaceChildren(
        el("div", { className: "code-review-status" }, `Couldn't load review ${id}.`),
      );
      return;
    default: {
      const exhaustive: never = res;
      return exhaustive;
    }
  }
}

/** Read every review host under `roots` (the page and its parked surfaces by default) again, only review `id`'s when
 *  given. Hosts are found, never registered, so a card a re-render dropped holds no reference here. */
export function repaintReviewHosts(id?: string, roots: readonly ParentNode[] = pageRoots()): void {
  const sel = id === undefined ? "[data-review-id]" : `[data-review-id="${CSS.escape(id)}"]`;
  for (const root of roots) {
    for (const host of root.querySelectorAll<HTMLElement>(".code-review" + sel)) {
      void paintHost(host, host.dataset["reviewId"] ?? "");
    }
  }
}

/** A host that shows review `id` and follows its changes. */
export function codeReviewHost(id: string): HTMLElement {
  if (!wired) {
    wired = true;
    onSSE("code_review_changed", (_chat, p) => {
      repaintReviewHosts(p.review_id);
    });
  }
  const host = el(
    "div",
    { className: "code-review", "data-review-id": id, "aria-live": "polite" },
    el("div", { className: "code-review-status" }, "Loading the review\u2026"),
  );
  void paintHost(host, id);
  return host;
}

/** The change set summary each pending node shows, so an unchanged update repaints nothing. */
const pendingShown = new WeakMap<HTMLElement, string>();

/**
 * Seat the code_review tool card's review from KAS's `rawInput.codeReview`: the review once it has an id, else the
 * change set summary awaiting the approval. An input with neither leaves the card as it is.
 */
export function syncToolReview(
  card: HTMLElement,
  input: Record<string, unknown> | undefined,
): void {
  const review = input?.["codeReview"];
  if (typeof review !== "object" || review === null) {
    return;
  }
  const r = review as Record<string, unknown>;
  const id = typeof r["reviewId"] === "string" ? r["reviewId"] : "";
  const pending = typeof r["summaryMarkdown"] === "string" ? r["summaryMarkdown"] : "";
  const current = card.querySelector<HTMLElement>(":scope > .code-review");
  if (id !== "") {
    if (current?.dataset["reviewId"] !== id) {
      seat(card, current, codeReviewHost(id));
    }
    return;
  }
  if (pending === "" || (current !== null && pendingShown.get(current) === pending)) {
    return;
  }
  const body = el("div", { className: "code-review-text" });
  renderMarkdownInto(body, pending);
  const node = el(
    "div",
    { className: "code-review code-review-pending" },
    el("div", { className: "code-review-status" }, "Not sent yet"),
    body,
  );
  pendingShown.set(node, pending);
  seat(card, current, node);
}

function seat(card: HTMLElement, current: HTMLElement | null, next: HTMLElement): void {
  if (current !== null) {
    current.replaceWith(next);
    return;
  }
  const summary = card.querySelector(":scope > .tool-summary");
  if (summary === null) {
    card.prepend(next);
  } else {
    summary.after(next);
  }
}
