// SteerNote: a message to a running agent, delivered into its turn at the `seq` where it read it, or
// the words that opened a run step's next turn. A CARD on the tool-card vocabulary, since a leading
// rail is reserved for work this agent did not do.
// It holds the reader's words alone and no control: the agent's `steer_ack` renders at its own
// position, marked here by an attribute plus a label clause.

import { el } from "@cplieger/reactive";
import { CHROME_ATTR } from "../chrome-attr.js";
import { attachClamp } from "../clamp-text.js";
import { selectableButton } from "../disclosure-row.js";
import { iconEl } from "../icon-el.js";
import { ICON_STEER, ICON_TAB_CHAT, ICON_TAB_RUN, workflowIcon } from "../icons.js";
import { absoluteTime } from "../relative-time.js";
import { sentBy } from "../sent-by.js";
import type { Caller, SteerOrigin, SteerReason } from "../types.js";
import { formatClock } from "../locale-time.js";
import { leadQuote, readQuoted } from "../message-quote.js";
import { buildQuoteBand, drawParts } from "../quote-band.js";

export interface SteerNoteData {
  text: string;
  /** Whose words these are. Decides the label and the glyph. */
  origin: SteerOrigin;
  /** The program that sent a user-origin steer through the API, which the label names in place of the user's. */
  caller?: Caller;
  /** The agent never read it. */
  dropped: boolean;
  /** Why it was never read, verbatim from the entry. A wire ENUM, so the wording table
   *  below is total over it and a reason nobody worded cannot compile. */
  reason?: SteerReason;
  /** The agent acknowledged it. The acknowledgement's own words are elsewhere. */
  acknowledged?: boolean;
  /** The DELEGATE lane that read it, empty for the turn's own agent: a clause plus `data-lane`
   *  (the lane id is a uuid; the label is for a person). */
  lane?: string;
  /** A workflow message's far end in the launching chat's log: the step, by node id. */
  step?: string;
  /** A peer message's far end: the other chat's name, "" when this client holds none. */
  chatName?: string;
  /** This chat sent the peer message, so the label says where it went. */
  sent?: boolean;
  /** Opens the other chat. Without it the label is plain text. */
  onOpenChat?: () => void;
  /** The run the note came from, which groups a chat's workflow updates. */
  run?: string;
  /** What the run is called (the dock row's name), drawn before the step; set with `run`. */
  runLabel?: string;
  /** Opens the run's tab. Without it the run label is plain text. */
  onOpenRun?: () => void;
  /** When a workflow message was sent, epoch ms; set, the note states its send time. */
  sentAt?: number;
  /** The row has a take-up channel, so it states its delivery too. A row logged only when read (a KAS notice) has
   *  none: it states when it was sent and nothing about delivery. */
  tracked?: boolean;
  /** When the receiver took it up, epoch ms; absent while it waits. */
  deliveredAt?: number;
  /** The receiver's buffer was emptied of it before anything proved it read. */
  cleared?: boolean;
}

/** A cleared row's accessible wording: it says no more than marotte knows. */
const CLEARED_NAME = "Cleared: the agent's queue was emptied before this was confirmed read";

/** The labels, TOTAL over the origin so a new one needs wording. A dropped label states only what
 *  is known. */
const LABELS: Record<SteerOrigin, { read: string; dropped: string }> = {
  user: { read: "Mid-turn message", dropped: "Not read" },
  agent: { read: "Workflow result", dropped: "Workflow result not delivered" },
  parent: {
    read: "Message from the main agent",
    dropped: "Message from the main agent not delivered",
  },
  step: {
    read: "Message to the main agent",
    dropped: "Message to the main agent not delivered",
  },
  peer: {
    read: "Message from another chat",
    dropped: "Message from another chat not delivered",
  },
};

/** A peer message names the other chat and which way it went. */
function peerLabels(name: string, sent: boolean): { read: string; dropped: string } {
  const read = `${sent ? "To" : "From"} ${name}`;
  return { read, dropped: `${read}, not delivered` };
}

/** The launching chat's side of a workflow message, which names the step. */
const STEP_LABELS: Record<"parent" | "step", (step: string) => { read: string; dropped: string }> =
  {
    parent: (step) => ({ read: `To ${step}`, dropped: `To ${step}, not delivered` }),
    step: (step) => ({ read: step, dropped: `${step}, not delivered` }),
  };

/** Drop-reason wording, TOTAL over the registered wire enum. The `Object.hasOwn` guard stays: the
 *  value comes off the wire and totality is a claim about THIS build. */
const REASONS: Record<SteerReason, string> = {
  restart: "the session restarted",
  boundary: "the turn ended first",
  hook_blocked: "a UserPromptSubmit hook blocked it; its output is on the Hook fired card",
};

/** The second channel, never a hue (WCAG 1.4.1). A workflow message draws one badge in both directions; its label says which way it went. */
const GLYPHS: Record<SteerOrigin, string> = {
  user: ICON_STEER,
  agent: ICON_TAB_RUN,
  parent: workflowIcon("message"),
  step: workflowIcon("message"),
  peer: ICON_TAB_CHAT,
};

/** Lines the reader's own message shows before the opener appears. */
const CLAMP_LINES = 4;

/** Each note's accessible name without the run, so a run label that arrives later can be prefixed. */
const ariaBases = new WeakMap<HTMLElement, string>();

function ariaNameFor(base: string, runLabel: string | undefined): string {
  return runLabel === undefined || runLabel === "" ? base : `${runLabel}, ${base}`;
}

export function buildSteerNote(d: SteerNoteData): HTMLElement {
  const label = labelFor(d);
  const base = `${cleared(d) ? `${label} \u00b7 ${CLEARED_NAME}` : label}: ${oneLine(readQuoted(d.text))}`;
  const named = d.run !== undefined && d.run !== "" ? d.runLabel : undefined;

  const root = el("div", {
    className: "steer-note",
    "data-state": d.dropped ? "dropped" : cleared(d) ? "cleared" : "read",
    "data-origin": d.origin,
    // The full text: an accessible name has no width, and neither the glyph nor
    // the clamp carries the state on its own.
    "aria-label": ariaNameFor(base, named),
  });
  ariaBases.set(root, base);
  if (d.acknowledged === true) {
    root.setAttribute("data-acknowledged", "true");
  }
  // A program sent this message, not the reader.
  if (d.origin === "user" && d.caller !== undefined) {
    root.setAttribute("data-caller", "");
  }
  if (readByDelegate(d)) {
    root.setAttribute("data-lane", d.lane);
  }
  if (d.step !== undefined && d.step !== "") {
    root.dataset["step"] = d.step;
  }
  if (d.run !== undefined && d.run !== "") {
    root.dataset["run"] = d.run;
  }
  // Chrome: find searches the reader's words, the server's steer segment, never the note's wording.
  const head = el(
    "div",
    { className: "steer-note-head", [CHROME_ATTR]: "" },
    el("span", { className: "tool-icon", "aria-hidden": "true" }, iconEl(GLYPHS[d.origin])),
  );
  if (d.run !== undefined && d.run !== "" && d.runLabel !== undefined && d.runLabel !== "") {
    root.dataset["runLabel"] = d.runLabel;
    head.append(
      runLabelEl(d.runLabel, d.onOpenRun),
      el("span", { className: "steer-note-run-sep", "aria-hidden": "true" }, "\u00b7"),
    );
  }
  // The step and the times share one box the phone layout flows as text; the space is its break
  // point, and a flex or grid head renders none.
  const meta = el("span", { className: "steer-note-meta" });
  meta.appendChild(labelEl(label, d.origin === "peer" ? d.onOpenChat : undefined));
  head.appendChild(meta);
  root.appendChild(head);
  if (d.sentAt !== undefined && d.sentAt > 0) {
    meta.append(" ", el("span", { className: "steer-note-times" }, ...timesFor(d, d.sentAt)));
    if (d.tracked === true || d.dropped) {
      root.dataset["delivered"] = String(delivered(d));
    }
  }

  const body = el("div", { className: "steer-note-body" });
  const { lead, rest } = leadQuote(d.text);
  if (lead !== null) {
    body.appendChild(buildQuoteBand(lead));
  }
  root.appendChild(body);
  if (lead !== null && rest.length === 0) {
    return root;
  }
  // NOT collapsed to one line: the message keeps the shape it was typed in (`white-space: pre-wrap`).
  const text = el(
    "div",
    { className: "steer-note-text" },
    ...(lead === null && rest.every((p) => p.kind === "text")
      ? [d.text]
      : drawParts(rest, (words) => el("span", {}, words))),
  );
  body.appendChild(text);
  // A workflow's message is the news itself and shows in full; only user-origin words clamp, the reader's or an API
  // caller's.
  if (d.origin !== "user") {
    return root;
  }
  const more = el("button", {
    className: "steer-note-more",
    type: "button",
    [CHROME_ATTR]: "",
  }) as HTMLButtonElement;
  // OUTSIDE the clamped element, or the clamp hides its own opener.
  body.appendChild(more);
  attachClamp(text, more, { lines: CLAMP_LINES });
  return root;
}

/** The note's label, a button that opens the other chat on a peer message the caller can open. */
function labelEl(label: string, open: (() => void) | undefined): HTMLElement {
  if (open === undefined) {
    return el("span", { className: "steer-note-label" }, label);
  }
  const btn = el("button", {
    type: "button",
    className: "steer-note-label steer-note-chat",
    "data-tooltip": "Open the chat",
  });
  btn.textContent = label;
  btn.addEventListener("click", open);
  return btn;
}

/** The run's name in front of the step. A button when the caller can open the run, text otherwise. */
function runLabelEl(runLabel: string, open: (() => void) | undefined): HTMLElement {
  if (open === undefined) {
    return el("span", { className: "steer-note-run" }, runLabel);
  }
  const btn = selectableButton("span", "steer-note-run", open);
  btn.dataset["tooltip"] = "Open the workflow run";
  btn.textContent = runLabel;
  return btn;
}

/** Rewrite a drawn note's run label in place, so a label that arrives after the first paint needs no redraw. */
export function setSteerNoteRunLabel(note: HTMLElement, runLabel: string): void {
  const name = note.querySelector(".steer-note-run");
  if (name !== null && name.textContent !== runLabel) {
    name.textContent = runLabel;
  }
  note.dataset["runLabel"] = runLabel;
  const base = ariaBases.get(note);
  if (base !== undefined) {
    note.setAttribute("aria-label", ariaNameFor(base, runLabel));
  }
}

/** A workflow message's two times: when it was sent, and when the receiver took it up, that its
 *  buffer was cleared first, or that it waits. A dropped message's label already says it was not
 *  delivered. Each clause is a
 *  `.steer-note-clause` the stylesheet keeps unbroken, so a wrap falls only after the dot. */
function timesFor(d: SteerNoteData, sentAt: number): (string | HTMLElement)[] {
  const clause = (...parts: (string | HTMLElement)[]): HTMLElement =>
    el("span", { className: "steer-note-clause" }, ...parts);
  if (d.dropped || d.tracked !== true) {
    return [clause("Sent ", stamp(sentAt))];
  }
  return [clause("Sent ", stamp(sentAt), " \u00b7"), " ", deliveryClause(d, clause)];
}

function deliveryClause(
  d: SteerNoteData,
  clause: (...parts: (string | HTMLElement)[]) => HTMLElement,
): HTMLElement {
  if (delivered(d)) {
    return clause("delivered ", stamp(d.deliveredAt ?? 0));
  }
  if (cleared(d)) {
    const c = clause("Cleared");
    c.dataset["tooltip"] = CLEARED_NAME;
    return c;
  }
  return clause("not delivered yet");
}

function delivered(d: SteerNoteData): boolean {
  return !d.dropped && d.deliveredAt !== undefined && d.deliveredAt > 0;
}

function cleared(d: SteerNoteData): boolean {
  return d.cleared === true && d.tracked === true;
}

/** Seconds shown, because a take-up usually lands within the minute it was sent. */
function stamp(ms: number): HTMLElement {
  return el(
    "time",
    {
      datetime: new Date(ms).toISOString(),
      "data-tooltip": absoluteTime(ms),
      "data-clock": "seconds",
      "data-clock-tip": "full",
    },
    formatClock(ms, { seconds: true }),
  );
}

function baseLabels(d: SteerNoteData): { read: string; dropped: string } {
  if ((d.origin === "parent" || d.origin === "step") && d.step !== undefined && d.step !== "") {
    return STEP_LABELS[d.origin](d.step);
  }
  if (d.origin === "peer" && d.chatName !== undefined && d.chatName !== "") {
    return peerLabels(d.chatName, d.sent === true);
  }
  if (d.origin === "peer" && d.sent === true) {
    return { read: "Message to another chat", dropped: "Message to another chat not delivered" };
  }
  if (d.origin === "user" && d.caller !== undefined) {
    const by = sentBy(d.caller);
    return { read: by, dropped: `${by} \u00b7 ${LABELS.user.dropped}` };
  }
  return LABELS[d.origin];
}

/** The base label plus one clause per recorded fact, in the order a reader needs them:
 *  what the state is, why, and who read it. */
function labelFor(d: SteerNoteData): string {
  const base = baseLabels(d);
  const parts = [d.dropped ? base.dropped : base.read];
  const why = d.dropped ? reasonWording(d.reason) : undefined;
  if (why !== undefined) {
    parts.push(why);
  }
  if (readByDelegate(d)) {
    parts.push(d.acknowledged === true ? "acknowledged by a delegate" : "read by a delegate");
  } else if (d.acknowledged === true) {
    parts.push("acknowledged");
  }
  return parts.join(" · ");
}

/** Whether a DELEGATE read it, which is what the lane says when it is not the turn's own.
 *  One predicate, because the attribute and the clause must agree about it. */
function readByDelegate(d: SteerNoteData): d is SteerNoteData & { lane: string } {
  return d.lane !== undefined && d.lane !== "";
}

/** `Object.hasOwn` because the value comes off the wire, and a bare index into a record answers
 *  `Object.prototype`'s members. */
function reasonWording(reason: SteerReason | undefined): string | undefined {
  return reason !== undefined && Object.hasOwn(REASONS, reason) ? REASONS[reason] : undefined;
}

/** Collapse whitespace without shortening, for the single-string surfaces only.
 *  The VISIBLE text keeps its newlines — see buildSteerNote. */
function oneLine(text: string): string {
  return text.replace(/\s+/g, " ").trim();
}
