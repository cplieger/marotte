// The boundary rows twelve entry kinds draw inside a turn's body. `messages.ts` hands this to the dispatcher as
// `makeEvent`, so the block renderer declares no event vocabulary.

import type {
  ContextResetCause,
  EntryModelFallback,
  KindedEntry,
  ModelSwitchReason,
  TurnRevertCause,
} from "./types.js";
import { el } from "@cplieger/reactive";
import { CHROME_ATTR } from "./chrome-attr.js";
import { chevronEl } from "./chevron.js";
import { iconEl } from "./icon-el.js";
import {
  ICON_ALERT,
  ICON_COMPACT,
  ICON_REFRESH,
  ICON_REWIND,
  ICON_SHIELD,
  ICON_TOOL_SWITCH,
  ICON_TOOL_SEARCH,
  ICON_TOOL_TERMINAL,
} from "./icons.js";
import { JOB_OUTCOME_WORDS } from "./job-state.js";
import type { EntryCodeReviewNotice, EntryJobEnded } from "./wire/types.gen.js";
import { codeReviewHost } from "./code-review-card.js";
import { wireDetailsSlide } from "./disclosure-row.js";
import { effortLabel } from "./effort.js";
import { renderMarkdownInto } from "./markdown.js";
import { labelForMode } from "./roles.js";
import { profileIcon, profileLabel } from "./security-profiles.js";

type EventEntryKind =
  | "compaction"
  | "compaction_failed"
  | "safety_blocked"
  | "model_switched"
  | "model_routed"
  | "model_fallback"
  | "mode_switched"
  | "profile_switched"
  | "turn_revert"
  | "context_reset"
  | "job_ended"
  | "code_review_notice";

/**
 * The twelve entry kinds that render as a boundary row; `placeEntry` routes every other kind. Distributed over the
 * twelve: `KindedEntry` of a union kind is one object with a union payload, which no switch can narrow.
 */
export type EventEntry = { [K in EventEntryKind]: KindedEntry<K> }[EventEntryKind];

type BoundaryKind =
  "switched" | "compacted" | "failed" | "blocked" | "rewound" | "reset" | "job" | "review";

/** The boundary labels' separator; the no-break space keeps the dot from starting a wrapped line. */
const SEP = "\u00a0\u00b7 ";

/** Total over the cause by type, so a second `TurnRevertCause` cannot render another cause's sentence. */
const REVERT_LABELS: Record<TurnRevertCause, string> = { rewind: "Rewound to here" };

/** Total over the cause by type: each says why the agent no longer remembers the turns above the row. */
const CONTEXT_RESET_LABELS: Record<ContextResetCause, string> = {
  session_missing: `Context reset${SEP}the agent had lost this chat's earlier turns, so a new session started`,
  load_failed: `Context reset${SEP}the agent could not reopen this chat, so a new session started`,
  empty_retry: `Context reset${SEP}an empty reply was retried in a new session`,
  launching_session: `Context reset${SEP}the chat went back to the session its running workflows started from`,
};

/** The row one event entry draws, total over `EventEntry` by type: a new kind fails the type check. */
export function buildEvent(e: EventEntry): HTMLElement {
  switch (e.kind) {
    case "model_switched": {
      return boundary("switched", ICON_TOOL_SWITCH, switchedLabel(e.payload));
    }
    case "model_routed": {
      // KAS's own notice (the decode door words it in the past tense); the model pill keeps saying Auto.
      const message = e.payload.message;
      return boundary(
        "switched",
        ICON_TOOL_SWITCH,
        message === "" ? worded("Auto moved to a stronger model") : message,
      );
    }
    case "model_fallback": {
      return boundary("switched", ICON_TOOL_SWITCH, ...fallbackLabel(e.payload));
    }
    case "mode_switched": {
      // One boundary row for both switches, so a reader learns one shape whichever thing moved.
      return boundary("switched", ICON_TOOL_SWITCH, modeSwitchedLabel(e.payload));
    }
    case "profile_switched": {
      // The level's shield, as the composer's pill draws it, so the row says how strict the chat now is.
      const to = e.payload.to;
      return boundary("switched", profileIcon(to), `Security profile: ${profileLabel(to)}`);
    }
    case "turn_revert": {
      // The simple form, never `compactionBreak`: a revert has no summary to disclose.
      return boundary("rewound", ICON_REWIND, REVERT_LABELS[e.payload.cause]);
    }
    case "context_reset": {
      return boundary("reset", ICON_REFRESH, CONTEXT_RESET_LABELS[e.payload.cause]);
    }
    case "job_ended": {
      return jobEndedRow(e.payload);
    }
    case "code_review_notice": {
      return reviewNoticeRow(e.payload);
    }
    case "compaction": {
      const summary = e.payload.summary;
      const label = "Conversation compacted";
      // The one kind whose payload is a body rather than a reason.
      return summary === ""
        ? boundary("compacted", ICON_COMPACT, label)
        : compactionBreak(ICON_COMPACT, label, summary);
    }
    case "compaction_failed": {
      // The compaction's own reason, never the turn's: `turnFailureText` owns that account and this row never repeats it.
      const reason = e.payload.reason;
      return reason === ""
        ? boundary("failed", ICON_ALERT, worded("Compaction failed"))
        : boundary("failed", ICON_ALERT, worded("Compaction failed: "), reason);
    }
    case "safety_blocked": {
      // KAS blocked the write or shell call upstream in enforce mode, so nothing ran; this is the durable record of the
      // safety banner. Chat-scoped because KAS's toolId there is a tool name.
      const props = e.payload.properties.join(", ");
      return props === ""
        ? boundary("blocked", ICON_SHIELD, worded("Infrastructure Safety blocked a change"))
        : boundary("blocked", ICON_SHIELD, worded("Infrastructure Safety blocked: "), props);
    }
  }
}

// ---------------------------------------------------------------------------
// Internal
// ---------------------------------------------------------------------------

/**
 * `model_switched` has three triggers: a user's model switch (`from !== to`), an effort-only change (`from === to`)
 * and a switch KAS made (`reason` set).
 */
function switchedLabel(p: {
  readonly to: string;
  readonly from: string;
  readonly effort?: string;
  readonly reason?: ModelSwitchReason;
}): string {
  return p.reason === undefined ? switchedBase(p) : SWITCH_REASONS[p.reason](p);
}

/** The row of a switch KAS made, TOTAL over the reason by type; each formatter reads both endpoints. */
const SWITCH_REASONS: Record<
  ModelSwitchReason,
  (p: { readonly from: string; readonly to: string }) => string
> = {
  unavailable: (p) => `Switched from ${p.from} to ${p.to}${SEP}not available for this account`,
  repinned: (p) => `Switched to ${p.to}${SEP}Kiro moved this chat off ${p.from}`,
  default_unavailable: (p) =>
    `Your default model ${p.from} is not available, so this chat uses ${p.to}. Change it in Settings.`,
};

/**
 * KAS's fallback notice. A move to another model reads as a model switch, with the cause from `trigger` and how long
 * the new model stays (`scope`); a decline (a non-empty `reason`, whatever `to` holds) names the cause and why
 * nothing moved; a retry on the same model (KAS re-asking Auto) names no target. Model ids stay raw, as
 * `switchedLabel` shows them.
 */
function fallbackLabel(p: EntryModelFallback): LabelPart[] {
  const cause = worded(` ${fallbackCause(p.trigger)}`);
  const reason = p.reason ?? "";
  if (reason !== "") {
    const why = DECLINE_REASONS.get(reason) ?? reason;
    return [p.from, cause, worded(`, no fallback model available${SEP}${why}`)];
  }
  const to = p.to ?? "";
  if (to === "") {
    return [p.from, cause];
  }
  if (to === p.from) {
    return [p.from, cause, worded(", retried")];
  }
  const moved: LabelPart[] = [worded("Switched to "), to, worded(": "), p.from, cause];
  switch (p.scope) {
    case "session":
      return [...moved, worded(`${SEP}this chat stays on it from now on`)];
    case "turn":
      return [...moved, worded(`${SEP}for this turn only`)];
    default:
      return moved;
  }
}

/** KAS's `trigger` is open: a value it adds later reads as an unknown cause. */
function fallbackCause(trigger: string): string {
  switch (trigger) {
    case "refusal":
      return "declined the request";
    case "availability":
      return "was unavailable";
    default:
      return "stopped for an unknown reason";
  }
}

/** KAS's decline codes the row words; any other code shows as sent. A Map, since the key is KAS's
 *  text and an object would answer an inherited name. */
const DECLINE_REASONS: ReadonlyMap<string, string> = new Map([
  ["noServedTarget", "none of its fallback models is offered to this account"],
  ["chainExhausted", "every fallback model was already tried"],
  ["unsafeToReissue", "the turn had already run tools, so a retry could repeat them"],
  ["raceLost", "the model changed while Kiro was switching"],
]);

function switchedBase(p: {
  readonly to: string;
  readonly from: string;
  readonly effort?: string;
  readonly unoffered?: string;
}): string {
  // `effortLabel`, never the live catalog: the row records the tier picked then.
  const ran = p.effort === undefined || p.effort === "" ? "" : effortLabel({ id: p.effort });
  const unoffered =
    p.unoffered === undefined || p.unoffered === ""
      ? ""
      : `${effortLabel({ id: p.unoffered })} is not offered`;
  const tier = [ran, unoffered].filter((part) => part !== "").join("; ");
  if (tier === "") {
    return `Switched to ${p.to}`;
  }
  // "Switched to <model>" beside an unchanged model would read as a model switch.
  return p.from === p.to ? `Reasoning effort: ${tier}` : `Switched to ${p.to} (${tier})`;
}

/**
 * Names both endpoints, since a mode id names a workflow; an empty `from` names the destination alone. Through
 * the live catalog, because a workspace agent is named by front matter no payload carries.
 */
function modeSwitchedLabel(p: {
  readonly from: string;
  readonly to: string;
  readonly source: string;
}): string {
  const to = labelForMode(p.to);
  const row = p.from === "" ? `Mode: ${to}` : `Mode: ${labelForMode(p.from)} \u2192 ${to}`;
  // KAS flips the mode itself at a turn's end (Plan to Execute), and a reader who did not touch the pill is owed that.
  return p.source === "agent" ? `${row}, switched by the agent` : row;
}

/** One piece of a row's label: the entry's own text, or wording the row composes (`worded`). */
type LabelPart = string | HTMLElement;

/** Wording the row composes around the entry's text: chrome, so find matches what the server searches, the entry's
 *  text alone (internal/chat entrySegments). */
function worded(text: string): HTMLElement {
  return el("span", { [CHROME_ATTR]: "" }, text);
}

/** KAS's own words on the review's move, with the review it names under them. */
function reviewNoticeRow(p: EntryCodeReviewNotice): HTMLElement {
  const row = boundary(
    p.severity === "error" ? "failed" : "review",
    ICON_TOOL_SEARCH,
    p.text === "" ? worded(`Kiro reviewer review ${p.review_id} changed`) : p.text,
  );
  return el("div", { className: "code-review-notice" }, row, codeReviewHost(p.review_id));
}

/** "Job <description> ended: <outcome>" ("left running" for a fork's copy of a job), the outcome in the failed tone
 *  when the job failed or timed out, with Show the job while the job's card is in the transcript. */
function jobEndedRow(p: EntryJobEnded): HTMLElement {
  const status = p.end.status;
  const failed = status === "failed" || status === "timed_out";
  const what = p.description ?? "";
  const row = boundary(
    failed ? "failed" : "job",
    ICON_TOOL_TERMINAL,
    worded("Job "),
    what === "" ? p.job_id : what,
    worded(
      status === "detached"
        ? " left running"
        : ` ended: ${JOB_OUTCOME_WORDS[status].toLowerCase()}`,
    ),
  );
  const show = el(
    "button",
    { type: "button", className: "boundary-action btn-small", [CHROME_ATTR]: "" },
    "Show the job",
  );
  show.addEventListener("click", () => {
    const card = jobCardOf(row, p.job_id);
    if (card === null) {
      show.remove();
      return;
    }
    card.scrollIntoView({ block: "center" });
    const heading = card.querySelector<HTMLElement>(".tool-header");
    if (heading !== null) {
      heading.tabIndex = -1;
      heading.focus({ preventScroll: true });
    }
  });
  row.querySelector(".boundary-label")?.after(show);
  // A card outside the loaded window cannot be shown, so the control goes rather than doing nothing.
  queueMicrotask(() => {
    if (row.isConnected && jobCardOf(row, p.job_id) === null) {
      show.remove();
    }
  });
  return row;
}

/** The job's tool card in the transcript holding `row`. */
function jobCardOf(row: HTMLElement, jobID: string): HTMLElement | null {
  const root = row.closest("#messages") ?? row.ownerDocument;
  return root.querySelector<HTMLElement>(`.tool-call[data-job-id="${CSS.escape(jobID)}"]`);
}

/** `icon` is a registry glyph, hidden from assistive tech: the label carries the row's meaning. */
function boundary(kind: BoundaryKind, icon: string, ...label: LabelPart[]): HTMLElement {
  const node = el("div", { className: `boundary boundary-${kind}` });
  node.appendChild(el("span", { className: "boundary-icon", "aria-hidden": "true" }, iconEl(icon)));
  node.appendChild(el("span", { className: "boundary-label" }, ...label));
  return node;
}

/** The body renders on first open: a summary runs to 16 KB and `::details-content` skips layout and
 *  paint but not construction. */
function compactionBreak(icon: string, label: string, summary: string): HTMLElement {
  const root = el("details", { className: "compaction" }) as HTMLDetailsElement;
  // `.message assistant` is the app's markdown-prose skin.
  const body = el("div", { className: "compaction-body message assistant" });
  const head = el(
    "summary",
    { className: "compaction-head" },
    // Leads the row because it discloses: a disclosing chevron comes first and rotates, a navigating one trails.
    chevronEl(),
    el("span", { className: "compaction-icon", "aria-hidden": "true" }, iconEl(icon)),
    el("span", { className: "compaction-label" }, label),
  );
  root.append(head, body);
  let rendered = false;
  const render = (): void => {
    if (rendered) {
      return;
    }
    rendered = true;
    renderMarkdownInto(body, summary);
  };
  // Ahead of the slide's listener, which measures the open height: `toggle` fires a task too late for it.
  head.addEventListener("click", render);
  wireDetailsSlide(root);
  root.addEventListener("toggle", () => {
    if (root.open) {
      render();
    }
  });
  return root;
}
