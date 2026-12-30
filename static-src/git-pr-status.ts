// DOM-free on purpose: git-prs-tab.ts renders these descriptors, so every rule is testable without a document.

import type { ForgeKind } from "./forge-types.js";
import { inDoubt, ownSentence } from "./actions/server-sentence.js";
import { truncate } from "./strings.js";
import type { GitPR } from "./git-types.js";
import type { Affordance, RepoSuccessor } from "./wire/types.gen.js";

/** A rendered CI chip: text, a CSS state class, and its hover detail. */
interface CheckChip {
  text: string;
  className: string;
  tooltip: string;
}

/** Why the row holds the value it does for `field`, when its family's list
 *  lacks that field: "filled", "not_on_list", "unread" or "not_supplied". */
function fillReason(pr: GitPR, field: string): string | undefined {
  return pr.fill?.find((f) => f.field === field)?.reason;
}

const NOT_READ = "This forge's list does not carry checks. They are read while this list is shown.";
const UNREAD = "the last read of this pull request failed. The next cycle reads it again.";

/**
 * Describe the CI chip for a PR, or null when the forge has no verdict. A verdict the list does not carry gets a
 * "not read" chip, so failing CI cannot read as a quiet row.
 */
export function checkChip(pr: GitPR): CheckChip | null {
  const total = pr.action.checks_total;
  const failing = pr.action.checks_failing;
  switch (pr.action.checks) {
    case "passing":
      return {
        text: "checks passed",
        className: "git-pr-check-pass",
        tooltip:
          total > 0 ? countText(total, "check passed", "checks passed") : "The checks passed.",
      };
    case "failing":
      return {
        text: failing > 0 ? `${String(failing)} failing` : "checks failing",
        className: "git-pr-check-fail",
        tooltip:
          total > 0 && failing > 0
            ? `${String(failing)} of ${String(total)} checks failing`
            : "A required check is failing.",
      };
    case "pending":
      return {
        text: "checks running",
        className: "git-pr-check-pending",
        tooltip: total > 0 ? countText(total, "check running", "checks running") : "CI is running.",
      };
    case "neutral":
      return {
        text: "checks neutral",
        className: "git-pr-check-neutral",
        tooltip:
          total > 0
            ? countText(total, "check finished neutral", "checks finished neutral")
            : "The checks finished without a pass or a failure.",
      };
    default:
      return unreadChip(pr);
  }
}

function unreadChip(pr: GitPR): CheckChip | null {
  switch (fillReason(pr, "checks")) {
    case "not_on_list":
      return { text: "checks not read", className: "git-pr-check-unknown", tooltip: NOT_READ };
    case "unread":
      return {
        text: "checks unread",
        className: "git-pr-check-unknown",
        tooltip: capitalise(UNREAD),
      };
    default:
      return null;
  }
}

function countText(n: number, one: string, many: string): string {
  return `${String(n)} ${n === 1 ? one : many}`;
}

/** `s` with its first character upper-cased, for a clause that starts a sentence. */
export function capitalise(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** Whether a row can merge: `ready`, `blocked` (the forge refuses, or names a
 *  cause), or `unknown` (a value the merge needs has not been given). */
type MergeState = "ready" | "blocked" | "unknown";

/** A row's merge verdict and, unless it is ready, the cause in words. */
export interface MergeVerdict {
  state: MergeState;
  reason: string;
}

/**
 * The row's merge verdict; every refusal names its cause. Only `none` is ready on its own: an unknown cause reports
 * the server's word, and a row without `head_sha` cannot merge.
 */
export function mergeVerdict(pr: GitPR): MergeVerdict {
  const cause = pr.action.merge_blocked;
  switch (cause) {
    case "none":
      return headVerdict(pr);
    case "draft":
      return blocked(DRAFT_REASON);
    case "conflicts":
      return blocked("this PR conflicts with its target branch. Rebase or merge the target in.");
    case "checks_failing":
      return blocked("a required check is failing.");
    case "checks_running":
      return blocked("required checks are still running.");
    case "behind":
      return blocked("the source branch is behind its target and must be updated first.");
    case "blocked":
      return blocked(
        "the forge's merge policy refuses this merge. Check its review, approval and protected-branch rules.",
      );
    case "unknown":
      return unnamedCauseVerdict(pr);
    default:
      return blocked(
        `the forge refuses this merge and reports a cause this build does not recognise (${oneLine(cause)}).`,
      );
  }
}

const DRAFT_REASON = "this PR is a draft. Mark it ready for review first.";
const READY: MergeVerdict = { state: "ready", reason: "" };

function blocked(reason: string): MergeVerdict {
  return { state: "blocked", reason };
}

/**
 * The Gitea family never names a cause and GitLab does not while computing, so the draft flag and `mergeable`
 * decide: `unknown` alone as blocked would disable Merge on every Gitea and Codeberg row.
 */
function unnamedCauseVerdict(pr: GitPR): MergeVerdict {
  if (pr.draft === true) {
    return blocked(DRAFT_REASON);
  }
  switch (pr.action.mergeable) {
    case "yes":
      return headVerdict(pr);
    case "no":
      return blocked("the forge reports this PR is not mergeable and does not say why.");
    default:
      return { state: "unknown", reason: unreadVerdictReason(pr) };
  }
}

/** Why a verdict is missing: GitHub's and GitLab's lists lack the block reason,
 *  every family's the `mergeable` verdict, and a viewed cycle reads them. */
function unreadVerdictReason(pr: GitPR): string {
  const reasons = [fillReason(pr, "merge_blocked"), fillReason(pr, "mergeable")];
  if (reasons.includes("not_on_list")) {
    return "this forge's list does not say whether it can merge. It is read while this list is shown.";
  }
  if (reasons.includes("unread")) {
    return UNREAD;
  }
  return "the forge has not said whether this can merge yet.";
}

function hasHead(pr: GitPR): boolean {
  return pr.head_sha !== undefined && pr.head_sha !== "";
}

function headVerdict(pr: GitPR): MergeVerdict {
  if (pr.action.stack?.readable === false) {
    return blocked(
      "it is part of a stack that the forge did not name in full. Merge it on the forge's own page.",
    );
  }
  if (hasHead(pr)) {
    return READY;
  }
  switch (fillReason(pr, "head_sha")) {
    case "not_on_list":
      return {
        state: "unknown",
        reason: "the head commit has not been read yet. It is read while this list is shown.",
      };
    case "unread":
      return { state: "unknown", reason: UNREAD };
    default:
      return { state: "unknown", reason: "the forge did not report the head commit." };
  }
}

/** One bounded line: a future server value could be long or carry newlines. */
function oneLine(word: string): string {
  return truncate(word.replace(/\s+/g, " ").trim(), 40);
}

/** What the merge queue says of a row, or "" for a row in none. */
export function queueText(pr: GitPR): string {
  return queuePlaceText(pr.action.queue_state, pr.action.queue_position);
}

/** The same for a place that was read on its own. */
export function queuePlaceText(state: string, position: number): string {
  if (state === "none" || state === "unknown") {
    return "";
  }
  const parts = ["in merge queue"];
  const words = QUEUE_WORDS.get(state);
  if (words === undefined) {
    parts[0] = `in merge queue (${oneLine(state)})`;
  } else if (words !== "") {
    parts.push(words);
  }
  if (position > 0) {
    parts.push(`position ${String(position)}`);
  }
  return parts.join(", ");
}

const QUEUE_WORDS: ReadonlyMap<string, string> = new Map([
  ["waiting", ""],
  ["checking", "awaiting checks"],
  ["mergeable", "ready to merge"],
  ["merging", "merging now"],
  ["unmergeable", "cannot merge"],
  ["locked", "locked"],
]);

/** What the merge dialog says of the way this row merges, "" for the usual one: who decides the method, and what goes
 *  with it. */
export function mergePathText(pr: GitPR): string {
  const parts: string[] = [];
  if (pr.action.merge_path === "queue") {
    parts.push(
      "It joins the merge queue, which merges it when its turn comes, by the queue's own method.",
    );
  }
  const below = pr.action.stack?.merges_with ?? [];
  if (below.length > 0) {
    const named = new Intl.ListFormat("en").format(below.map((n) => `#${String(n)}`));
    parts.push(
      `It builds on ${named}, so ${below.length === 1 ? "that one is" : "these are"} merged with it.`,
    );
  }
  return parts.join(" ");
}

/** Whether a row offers Re-run, and if so whether it is enabled (`reason` "")
 *  or why not, and whether a press starts the whole run rather than its failed jobs
 *  (undefined: no capabilities answer has said). */
export type RerunControl =
  { offer: false } | { offer: true; reason: string; whole: boolean | undefined };

/**
 * The Re-run control of a failing row, from the connection's `rerun_checks` capability (undefined: not answered;
 * null: the read failed), its `rerun_whole_run` (undefined without a usable answer) and any coded refusal on its
 * repository. GitHub decides per repository, so its control stays enabled until a refusal; elsewhere anything but
 * `yes` is disabled with the evidence.
 */
export function rerunControl(
  kind: ForgeKind,
  cap: Affordance | null | undefined,
  refusal: string | undefined,
  answered: boolean | undefined,
): RerunControl {
  // Only a Gitea-family connection can be Forgejo.
  const whole = kind === "github" || kind === "gitlab" ? false : answered;
  if (refusal !== undefined) {
    return { offer: true, reason: refusal, whole };
  }
  if (cap?.support === "no") {
    return { offer: false };
  }
  if (kind === "github" || cap === null || cap?.support === "yes") {
    return { offer: true, reason: "", whole };
  }
  if (cap === undefined) {
    return { offer: false };
  }
  const detail = cap.detail === "" ? "" : ` (${cap.detail})`;
  return {
    offer: true,
    reason: `the forge could not establish that it can re-run checks${detail}.`,
    whole,
  };
}

/** A refused PR action, as the action layer hands it over: a scope refusal keeps
 *  the server's body as its cause, which names what the token lacks. */
interface Refusal {
  readonly code?: string | undefined;
  readonly message: string;
  readonly cause?: unknown;
  readonly mayHaveRun?: boolean;
}

/** The server's words for a refusal, led by what to do when the token lacks a
 *  permission, naming the permission when the forge did. */
export function refusalWords(err: Refusal): string {
  if (err.code !== "scope_insufficient") {
    return ownSentence(err);
  }
  const needs =
    typeof err.cause === "object" && err.cause !== null
      ? (err.cause as Record<string, unknown>)["needs"]
      : undefined;
  const named = typeof needs === "string" && needs !== "" ? `: ${needs}` : "";
  return `the token is missing a permission this needs${named}. Add it to the token on the forge. ${ownSentence(err)}`;
}

/** The reason a re-run refusal leaves on its repository's Re-run, or undefined
 *  for a refusal of the one press: only these two codes say every later press
 *  is refused too. */
export function rerunRefusal(err: Refusal): string | undefined {
  switch (err.code) {
    case "capability_unsupported":
      if (err.mayHaveRun === true) {
        return inDoubt(err, "this forge cannot re-run checks for this repository.");
      }
      return err.message === ""
        ? "this forge cannot re-run checks for this repository."
        : `this forge cannot re-run checks for this repository (${err.message}).`;
    case "scope_insufficient":
      return refusalWords(err);
    default:
      return undefined;
  }
}

/** Whether a refusal says the row's repository moved, and where to: `to` is null
 *  when the forge could not name the successor. */
export type Moved =
  { readonly moved: false } | { readonly moved: true; readonly to: RepoSuccessor | null };

/** Read a refusal for a moved repository: its code, and the successor its body
 *  carries (the action keeps the body as the error's cause). */
export function movedRepository(err: { readonly code?: string; readonly cause?: unknown }): Moved {
  if (err.code !== "repo_ref_stale") {
    return { moved: false };
  }
  const body = err.cause;
  const succ =
    typeof body === "object" && body !== null
      ? (body as Record<string, unknown>)["successor"]
      : undefined;
  if (typeof succ !== "object" || succ === null) {
    return { moved: true, to: null };
  }
  const { repo_id: id, display_path: path } = succ as Record<string, unknown>;
  if (typeof id !== "string" || id === "" || typeof path !== "string") {
    return { moved: true, to: null };
  }
  return { moved: true, to: { repo_id: id, display_path: path } };
}

/**
 * Whether a row should offer to arm auto-merge: checks unsettled, nothing else blocking, the forge not already holding
 * it, and a head pin. A bare pending verdict says nothing about a draft, conflict or policy block, which the forge
 * would not honour. An unnamed cause with a `yes` verdict on a non-draft row counts as nothing blocking.
 */
export function canArmAutoMerge(pr: GitPR): boolean {
  if (pr.action.auto_merge_armed === "yes" || pr.state !== "open" || !hasHead(pr)) {
    return false;
  }
  const cause = pr.action.merge_blocked;
  if (cause === "checks_running") {
    return true;
  }
  const clear =
    cause === "none" || (cause === "unknown" && pr.action.mergeable === "yes" && pr.draft !== true);
  return clear && pr.action.checks === "pending";
}
